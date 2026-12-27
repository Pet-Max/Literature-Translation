//go:build windows && amd64

package export

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// 回调根引用随原生引用计数保留，不能在 Invoke 返回时提前移除。
// 取消后原生侧可能延迟释放；若未释放，根引用只存在于本次有界生命周期工人。
var callbackRoots sync.Map

var (
	iidIUnknown        = windows.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPrintCompleted  = windows.GUID{Data1: 0x97f1f71c, Data2: 0xd224, Data3: 0x4f31, Data4: [8]byte{0xa9, 0xd1, 0x5c, 0x20, 0x85, 0xe8, 0xc9, 0x2f}}
	iidScriptCompleted = windows.GUID{Data1: 0x49511172, Data2: 0xcc67, Data3: 0x4bca, Data4: [8]byte{0x99, 0x23, 0x13, 0x71, 0x12, 0xf4, 0xc4, 0xcc}}
)

type callbackRoot struct {
	owner any
	iid   windows.GUID
	refs  atomic.Int32
}

func registerCallback(owner any, ptr uintptr, iid windows.GUID) {
	root := &callbackRoot{owner: owner, iid: iid}
	root.refs.Store(1) // 当前调用者持有一份；API调用结束后释放。
	callbackRoots.Store(ptr, root)
}
func callbackAddRef(this uintptr) uintptr {
	if value, ok := callbackRoots.Load(this); ok {
		return uintptr(value.(*callbackRoot).refs.Add(1))
	}
	return 0
}
func callbackRelease(this uintptr) uintptr {
	if value, ok := callbackRoots.Load(this); ok {
		root := value.(*callbackRoot)
		n := root.refs.Add(-1)
		if n == 0 {
			callbackRoots.Delete(this)
		}
		return uintptr(n)
	}
	return 0
}

// 原生指针直接以指针类型接收，避免经 uintptr 中转后丢失指针语义。
func callbackQueryInterface(this uintptr, refiid *windows.GUID, object *uintptr) uintptr {
	if object == nil {
		return 0x80004003
	}
	*object = 0
	value, ok := callbackRoots.Load(this)
	if !ok || refiid == nil {
		return 0x80004002
	}
	iid := *refiid
	if iid != iidIUnknown && iid != value.(*callbackRoot).iid {
		return 0x80004002
	}
	callbackAddRef(this)
	*object = this
	return 0
}
func WebView2Version() (string, error) {
	return webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
}

type scriptResult struct {
	value string
	err   error
}

func (h *wv2Host) evalSTA(ctx context.Context, js string) (string, error) {
	ch := make(chan scriptResult, 1)
	h.sta.post(func() {
		if ctx.Err() != nil {
			return
		}
		u, err := windows.UTF16PtrFromString(js)
		if err != nil {
			ch <- scriptResult{err: err}
			return
		}
		handler := &execScriptCompletedHandler{vtbl: &execScriptVtbl, fn: func(hr uintptr, value string) {
			var err error
			if int32(hr) < 0 {
				err = fmt.Errorf("ExecuteScript完成失败 0x%x", hr)
			}
			select {
			case ch <- scriptResult{value, err}:
			default:
			}
		}}
		registerCallback(handler, uintptr(unsafe.Pointer(handler)), iidScriptCompleted)
		hr, _, _ := h.rawWV2.vtbl.ExecuteScript.Call(uintptr(unsafe.Pointer(h.rawWV2)), uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(handler)))
		callbackRelease(uintptr(unsafe.Pointer(handler)))
		if int32(hr) < 0 {
			select {
			case ch <- scriptResult{err: fmt.Errorf("ExecuteScript调用失败 0x%x", hr)}:
			default:
			}
		}
	})
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ExecuteScript may report JS exceptions as JSON null. Require an explicit
// envelope so a missing script or thrown exception cannot silently pass.
func (h *wv2Host) evalValue(ctx context.Context, expression string, out any) error {
	raw, err := h.evalSTA(ctx, `(()=>{try{return {ok:true,value:(`+expression+`)}}catch(e){return {ok:false,error:String(e)}}})()`)
	if err != nil {
		return err
	}
	var envelope struct {
		OK    bool            `json:"ok"`
		Value json.RawMessage `json:"value"`
		Error string          `json:"error"`
	}
	if err = json.Unmarshal([]byte(raw), &envelope); err != nil {
		return fmt.Errorf("脚本结果无效: %w", err)
	}
	if !envelope.OK {
		return fmt.Errorf("排版脚本失败: %s", envelope.Error)
	}
	return json.Unmarshal(envelope.Value, out)
}

func (h *wv2Host) navigateSTA(ctx context.Context, url string) error {
	ch := make(chan error, 1)
	h.navMu.Lock()
	h.navCh = ch
	h.navMu.Unlock()
	h.sta.post(func() {
		if ctx.Err() != nil {
			return
		}
		u, err := windows.UTF16PtrFromString(url)
		if err == nil {
			hr, _, _ := h.rawWV2.vtbl.Navigate.Call(uintptr(unsafe.Pointer(h.rawWV2)), uintptr(unsafe.Pointer(u)))
			if int32(hr) < 0 {
				err = fmt.Errorf("navigate 0x%x", hr)
			}
		}
		if err != nil {
			select {
			case ch <- err:
			default:
			}
		}
	})
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *wv2Host) printToPDFSTA(ctx context.Context, path string) error {
	ch := make(chan error, 1)
	h.sta.post(func() {
		if ctx.Err() != nil {
			return
		}
		var ps *iCoreWebView2PrintSettings
		hr, _, _ := h.env6.vtbl.CreatePrintSettings.Call(uintptr(unsafe.Pointer(h.env6)), uintptr(unsafe.Pointer(&ps)))
		if int32(hr) < 0 || ps == nil {
			ch <- fmt.Errorf("CreatePrintSettings 0x%x", hr)
			return
		}
		defer ps.vtbl.Release.Call(uintptr(unsafe.Pointer(ps)))
		settings := []struct {
			proc  edge.ComProc
			value uintptr
		}{
			{ps.vtbl.PutOrientation, 0}, {ps.vtbl.PutScaleFactor, uintptr(math.Float64bits(1))},
			{ps.vtbl.PutPageWidth, uintptr(math.Float64bits(8.27))}, {ps.vtbl.PutPageHeight, uintptr(math.Float64bits(11.69))},
			{ps.vtbl.PutMarginTop, uintptr(math.Float64bits(.78))}, {ps.vtbl.PutMarginBottom, uintptr(math.Float64bits(.78))},
			{ps.vtbl.PutMarginLeft, uintptr(math.Float64bits(.70))}, {ps.vtbl.PutMarginRight, uintptr(math.Float64bits(.70))},
			{ps.vtbl.PutShouldPrintBackgrounds, 1}, {ps.vtbl.PutShouldPrintHeaderAndFooter, 0},
		}
		for _, s := range settings {
			hr, _, _ := s.proc.Call(uintptr(unsafe.Pointer(ps)), s.value)
			if int32(hr) < 0 {
				ch <- fmt.Errorf("设置打印参数失败 0x%x", hr)
				return
			}
		}
		var width, margin float64
		hr, _, _ = ps.vtbl.GetPageWidth.Call(uintptr(unsafe.Pointer(ps)), uintptr(unsafe.Pointer(&width)))
		hr2, _, _ := ps.vtbl.GetMarginTop.Call(uintptr(unsafe.Pointer(ps)), uintptr(unsafe.Pointer(&margin)))
		if int32(hr) < 0 || int32(hr2) < 0 || math.Abs(width-8.27) > .001 || math.Abs(margin-.78) > .001 {
			ch <- fmt.Errorf("打印参数回读不符: width=%v margin=%v", width, margin)
			return
		}
		u, err := windows.UTF16PtrFromString(path)
		if err != nil {
			ch <- err
			return
		}
		handler := &printToPdfCompletedHandler{vtbl: &printToPdfVtbl, fn: func(hr uintptr, ok bool) {
			var err error
			if int32(hr) < 0 || !ok {
				err = fmt.Errorf("PrintToPdf完成失败 0x%x success=%v", hr, ok)
			}
			select {
			case ch <- err:
			default:
			}
		}}
		registerCallback(handler, uintptr(unsafe.Pointer(handler)), iidPrintCompleted)
		hr, _, _ = h.wv2_7.vtbl.PrintToPdf.Call(uintptr(unsafe.Pointer(h.wv2_7)), uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(ps)), uintptr(unsafe.Pointer(handler)))
		callbackRelease(uintptr(unsafe.Pointer(handler)))
		if int32(hr) < 0 {
			select {
			case ch <- fmt.Errorf("PrintToPdf调用失败 0x%x", hr):
			default:
			}
		}
	})
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *wv2Host) closeSTA() {
	h.sta.post(func() {
		h.closing = true
		releaseWV2Resources(&h.res)
	})
}

func printWebView2(ctx context.Context, req workerRequest, htmlDoc string, logf func(string)) (htmlPrintStats, error) {
	ctx, cancelFailure := context.WithCancelCause(ctx)
	defer cancelFailure(nil)
	if _, err := WebView2Version(); err != nil {
		return htmlPrintStats{}, fmt.Errorf("缺少可用WebView2 Runtime（不会自动下载安装）: %w", err)
	}
	// 浏览器附加参数通过 webviewloader.WithAdditionalBrowserArguments 显式传入，
	// 同时清理进程环境变量以避免外部环境干扰当前隔离工人。
	_ = os.Unsetenv("WEBVIEW2_USER_DATA_FOLDER")
	_ = os.Unsetenv("WEBVIEW2_BROWSER_EXECUTABLE_FOLDER")
	_ = os.Unsetenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
	var err error
	htmlDoc, err = injectPrintPageCSS(htmlDoc, req.Footer)
	if err != nil {
		return htmlPrintStats{}, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return htmlPrintStats{}, err
	}
	token := hex.EncodeToString(nonce[:])
	pagePath, handler := printHandler(req.WorkDir, htmlDoc, req.Options.UserFontsDir, token)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return htmlPrintStats{}, err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	origin := fmt.Sprintf("http://127.0.0.1:%d", ln.Addr().(*net.TCPAddr).Port)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	needUninit, err := ensureSTA()
	if err != nil {
		return htmlPrintStats{}, err
	}
	if needUninit {
		defer windows.CoUninitialize()
	}
	host, err := newWV2Host(ctx, filepath.Join(req.Root, "webview-profile"), origin, token, cancelFailure)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			if cause := context.Cause(ctx); cause != nil {
				return htmlPrintStats{}, cause
			}
		}
		return htmlPrintStats{}, err
	}
	emitWorkerEvent(workerEvent{Type: "browser-ready", PID: host.browserID})
	type result struct {
		stats htmlPrintStats
		err   error
	}
	done := make(chan result, 1)
	go func() {
		st, err := host.renderHTML(ctx, origin+pagePath, req.OutPDF, logf)
		done <- result{st, err}
		host.closeSTA()
	}()
	var msg msgW
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		// 引擎故障会取消 ctx，而打印协程要到 ctx 取消之后才返回。这里再等它一下（有上限）：
		// 进程退出的诊断记录产生于协程运行期间，先返回会把首个真实原因丢成一句“已取消”。
		select {
		case r = <-done:
		case <-time.After(5 * time.Second):
			r.err = context.Cause(ctx)
		}
	}
	return finishWebView2Print(ctx, r.stats, r.err, host)
}

func finishWebView2Print(ctx context.Context, stats htmlPrintStats, printErr error, host *wv2Host) (htmlPrintStats, error) {
	// 先落诊断再定结果：中止了导出的进程退出每条记一行结构化日志；GPU 进程退出的次数
	// 交给报告按级别处理（info / warning），不混进告警文本。这些行随统计交给 executeWorker
	// 按 info 写出：这里的 logf 是“警告”闭包，从它写出会升成警告。
	if host != nil {
		stats.GPUExits = host.gpuExitCount()
		stats.DiagLines = host.processFailedLines()
		// 页面导航失败的这一条同样留结构化日志（状态码原样记录，不解释）。
		var nf *navigationFailedError
		if errors.As(printErr, &nf) {
			stats.DiagLines = append(stats.DiagLines, fmt.Sprintf("webview2_navigation_failed status=%d stage=navigate browser_pid=%d", nf.status, host.browserID))
		}
	}
	if cause := context.Cause(ctx); cause != nil {
		return stats, describeEngineFailure(cause)
	}
	return stats, describeEngineFailure(printErr)
}

func (h *wv2Host) renderHTML(ctx context.Context, url, out string, logf func(string)) (htmlPrintStats, error) {
	h.setStage("navigate")
	navCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := h.navigateSTA(navCtx, url)
	cancel()
	if err != nil {
		return htmlPrintStats{}, err
	}
	h.setStage("viewport")
	var vp struct {
		InnerWidth float64 `json:"w"`
		DPR        float64 `json:"dpr"`
	}
	if err = h.evalValue(ctx, `({w:window.innerWidth,dpr:window.devicePixelRatio||1})`, &vp); err != nil {
		return htmlPrintStats{}, fmt.Errorf("读取打印视口失败: %w", err)
	}
	if vp.InnerWidth < 800 || math.Abs(vp.DPR-1.0) > 0.05 {
		return htmlPrintStats{}, fmt.Errorf("打印视口缩放异常: innerWidth=%.1f devicePixelRatio=%.3f（期望 >=800 且 DPR=1.0）", vp.InnerWidth, vp.DPR)
	}
	h.setStage("ready-wait")
	waitCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for {
		var ready bool
		if err = h.evalValue(waitCtx, `window.__ktxDone===true && (!document.fonts || document.fonts.status==='loaded') && Array.from(document.images).every(i=>i.complete)`, &ready); err != nil {
			return htmlPrintStats{}, err
		}
		if ready {
			break
		}
		select {
		case <-waitCtx.Done():
			return htmlPrintStats{}, fmt.Errorf("公式／字体／图片就绪超时: %w", waitCtx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	h.setStage("prepare")
	for i := 0; i < 2; i++ {
		var ok bool
		if err = h.evalValue(ctx, `(()=>{if(typeof prepareForPrint==='function'){return prepareForPrint();}window.__printFrozen=true;fitWideFormulas();fitWideOverflow();fitPrintFormulas();return true})()`, &ok); err != nil || !ok {
			return htmlPrintStats{}, fmt.Errorf("打印适配失败: %v", err)
		}
		select {
		case <-ctx.Done():
			return htmlPrintStats{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	var stats struct {
		Rendered                *int             `json:"rendered"`
		Errors                  *[]string        `json:"errors"`
		CopyErrors              int              `json:"copyErrors"`
		StrictWarnings          []string         `json:"strictWarnings"`
		Total                   int              `json:"total"`
		Missing                 []string         `json:"missing"`
		FontErrors              []string         `json:"fontErrors"`
		HTMLEqnCount            int              `json:"htmlEqnCount"`
		MMLEqnCount             int              `json:"mmlEqnCount"`
		OverflowCount           int              `json:"overflowCount"`
		Overflow                []string         `json:"overflow"`
		TableMath               tableMathQuality `json:"tableMath"`
		TableLandscape          int              `json:"tableLandscape"`
		InlineOverflowCount     int              `json:"inlineOverflowCount"`
		InlineOverflow          []string         `json:"inlineOverflow"`
		InlinePageOverflowCount int              `json:"inlinePageOverflowCount"`
		InlinePageOverflow      []string         `json:"inlinePageOverflow"`
	}
	const reportJS = `(()=>{if(typeof collectRenderReport==='function'){return collectRenderReport();}if(!window.__renderStats)throw Error('缺少公式渲染统计');var ov=Array.from(document.querySelectorAll('.ktx-disp:not(.formula-error)')).filter(e=>formulaOverflowPx(e)>2).map((e,idx)=>'#'+(idx+1)+' cw='+Math.round(e.clientWidth)+'px over='+formulaOverflowPx(e).toFixed(1)+'px '+(e.getAttribute('data-tex')||'').slice(0,80));return {rendered:__renderStats.rendered,errors:__renderStats.errors,copyErrors:__renderStats.copyErrors||0,strictWarnings:__renderStats.strictWarnings||[],total:document.querySelectorAll('.ktx,.ktx-disp').length,missing:Array.from(document.images).filter(i=>!i.complete||i.naturalWidth===0).map(i=>i.getAttribute('src')).slice(0,10),fontErrors:document.fonts?Array.from(document.fonts).filter(f=>f.status==='error').map(f=>f.family).slice(0,10):[],htmlEqnCount:document.querySelectorAll('.doc-title .eqn-num,.content .eqn-num').length,mmlEqnCount:document.querySelectorAll('.doc-title .mml-eqn-num,.content .mml-eqn-num').length,overflowCount:ov.length,overflow:ov.slice(0,8),inlineOverflowCount:0,inlineOverflow:[],inlinePageOverflowCount:0,inlinePageOverflow:[]}})()`
	h.setStage("report")
	err = h.evalValue(ctx, reportJS, &stats)
	if err != nil {
		return htmlPrintStats{}, err
	}
	if stats.Rendered == nil || stats.Errors == nil {
		return htmlPrintStats{}, fmt.Errorf("公式渲染统计缺失或数量不符（total=%d）", stats.Total)
	}
	if *stats.Rendered+len(*stats.Errors)+stats.CopyErrors != stats.Total {
		return htmlPrintStats{}, fmt.Errorf("公式渲染统计缺失或数量不符（rendered=%d, errors=%d, copyErrors=%d, total=%d）",
			*stats.Rendered, len(*stats.Errors), stats.CopyErrors, stats.Total)
	}
	if len(stats.Missing) > 0 {
		return htmlPrintStats{}, printBlocked("missing_asset", "图片缺失，拒绝交付残缺PDF", len(stats.Missing))
	}
	if len(stats.FontErrors) > 0 {
		return htmlPrintStats{}, printBlocked("missing_asset", "本地字体加载失败", len(stats.FontErrors))
	}
	if len(stats.Overflow) > 0 || stats.OverflowCount > 0 ||
		len(stats.InlinePageOverflow) > 0 || stats.InlinePageOverflowCount > 0 ||
		len(stats.InlineOverflow) > 0 || stats.InlineOverflowCount > 0 {
		ovTotal := max(stats.OverflowCount, len(stats.Overflow))
		inlTotal := max(stats.InlinePageOverflowCount, len(stats.InlinePageOverflow))
		cellTotal := max(stats.InlineOverflowCount, len(stats.InlineOverflow))
		return htmlPrintStats{}, printBlocked("layout_overflow", "公式适配后仍存在越界或单元格重叠，拒绝交付裁剪成品", ovTotal+max(inlTotal, cellTotal))
	}
	n := len(*stats.Errors)
	if n > 0 && logf != nil {
		seen := map[string]bool{}
		uniq := 0
		for _, m := range *stats.Errors {
			if !seen[m] {
				seen[m] = true
				uniq++
				if uniq <= 8 {
					logf(fmt.Sprintf("公式降级样例 %d: %s", uniq, formulaErrorKind(m)))
				}
			}
		}
		if stats.CopyErrors > 0 {
			logf(fmt.Sprintf("警告：%d条源公式无法渲染（去重 %d 条，另含目录副本 %d 处），PDF保留明确错误提示；不计为内容验收通过", n, uniq, stats.CopyErrors))
		} else {
			logf(fmt.Sprintf("警告：%d条源公式无法渲染（去重 %d 条），PDF保留明确错误提示；不计为内容验收通过", n, uniq))
		}
	}
	if len(stats.StrictWarnings) > 0 && logf != nil {
		logf(fmt.Sprintf("提示：KaTeX 收集到 %d 条去重非致命严格模式告警", len(stats.StrictWarnings)))
	}
	ps := htmlPrintStats{
		TableMath:      stats.TableMath,
		TableLandscape: stats.TableLandscape,
		FormulaErrors:  n,
		HTMLEqnCount:   stats.HTMLEqnCount,
		MMLEqnCount:    stats.MMLEqnCount,
	}
	h.setStage("print")
	return ps, h.printToPDFSTA(ctx, out)
}
