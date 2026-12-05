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
	"strings"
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
				err = fmt.Errorf("Navigate 0x%x", hr)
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

func indexHeadClose(htmlDoc string) int {
	const needle = "</head>"
	for i := 0; i+len(needle) <= len(htmlDoc); i++ {
		if strings.EqualFold(htmlDoc[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

func injectPrintPageCSS(htmlDoc string, footer bool) (string, error) {
	idx := indexHeadClose(htmlDoc)
	if idx < 0 {
		return "", errors.New("打印HTML缺少</head>标签，无法注入页面与页脚样式")
	}
	pageFooter := "none"
	if footer {
		pageFooter = `counter(page) " / " counter(pages)`
	}
	pageCSS := `<style>@page{size:8.27in 11.69in;margin:.78in .70in;@bottom-center{content:` + pageFooter + `;font:8pt Arial;color:#666}} @media print{img{max-height:8.8in;object-fit:contain;break-inside:avoid}}</style>`
	return htmlDoc[:idx] + pageCSS + htmlDoc[idx:], nil
}

func printWebView2(ctx context.Context, req workerRequest, htmlDoc string, logf func(string)) (int, error) {
	ctx, cancelFailure := context.WithCancelCause(ctx)
	defer cancelFailure(nil)
	if _, err := WebView2Version(); err != nil {
		return 0, fmt.Errorf("缺少可用WebView2 Runtime（不会自动下载安装）: %w", err)
	}
	// 浏览器附加参数通过 webviewloader.WithAdditionalBrowserArguments 显式传入，
	// 同时清理进程环境变量以避免外部环境干扰当前隔离工人。
	_ = os.Unsetenv("WEBVIEW2_USER_DATA_FOLDER")
	_ = os.Unsetenv("WEBVIEW2_BROWSER_EXECUTABLE_FOLDER")
	_ = os.Unsetenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")
	var err error
	htmlDoc, err = injectPrintPageCSS(htmlDoc, req.Footer)
	if err != nil {
		return 0, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, err
	}
	token := hex.EncodeToString(nonce[:])
	pagePath, handler := printHandler(req.WorkDir, htmlDoc, req.Options.UserFontsDir, token)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	origin := fmt.Sprintf("http://127.0.0.1:%d", ln.Addr().(*net.TCPAddr).Port)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	needUninit, err := ensureSTA()
	if err != nil {
		return 0, err
	}
	if needUninit {
		defer windows.CoUninitialize()
	}
	host, err := newWV2Host(ctx, filepath.Join(req.Root, "webview-profile"), origin, token, cancelFailure)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			if cause := context.Cause(ctx); cause != nil {
				return 0, cause
			}
		}
		return 0, err
	}
	emitWorkerEvent(workerEvent{Type: "browser-ready", PID: host.browserID})
	type result struct {
		errors int
		err    error
	}
	done := make(chan result, 1)
	go func() {
		n, err := host.renderHTML(ctx, origin+pagePath, req.OutPDF, logf)
		done <- result{n, err}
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
	select {
	case r := <-done:
		if context.Cause(ctx) != nil {
			return r.errors, context.Cause(ctx)
		}
		return r.errors, r.err
	case <-ctx.Done():
		return 0, context.Cause(ctx)
	}
}

func (h *wv2Host) renderHTML(ctx context.Context, url, out string, logf func(string)) (int, error) {
	navCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := h.navigateSTA(navCtx, url)
	cancel()
	if err != nil {
		return 0, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for {
		var ready bool
		if err = h.evalValue(waitCtx, `window.__ktxDone===true && (!document.fonts || document.fonts.status==='loaded') && Array.from(document.images).every(i=>i.complete)`, &ready); err != nil {
			return 0, err
		}
		if ready {
			break
		}
		select {
		case <-waitCtx.Done():
			return 0, fmt.Errorf("公式／字体／图片就绪超时: %w", waitCtx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	for i := 0; i < 2; i++ {
		var ok bool
		if err = h.evalValue(ctx, `(()=>{fitWideFormulas();fitWideOverflow();fitPrintFormulas();return true})()`, &ok); err != nil || !ok {
			return 0, fmt.Errorf("打印适配失败: %v", err)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	var stats struct {
		Rendered   *int      `json:"rendered"`
		Errors     *[]string `json:"errors"`
		Total      int       `json:"total"`
		Missing    []string  `json:"missing"`
		FontErrors []string  `json:"fontErrors"`
		Overflow   []string  `json:"overflow"`
	}
	err = h.evalValue(ctx, `(()=>{if(!window.__renderStats)throw Error('缺少公式渲染统计');return {rendered:__renderStats.rendered,errors:__renderStats.errors,total:document.querySelectorAll('.ktx,.ktx-disp').length,missing:Array.from(document.images).filter(i=>!i.complete||i.naturalWidth===0).map(i=>i.getAttribute('src')).slice(0,10),fontErrors:document.fonts?Array.from(document.fonts).filter(f=>f.status==='error').map(f=>f.family).slice(0,10):[],overflow:Array.from(document.querySelectorAll('.ktx-disp:not(.formula-error)')).filter(e=>formulaOverflowPx(e)>2).map(e=>(e.getAttribute('data-tex')||'').slice(0,100)).slice(0,5)}})()`, &stats)
	if err != nil {
		return 0, err
	}
	if stats.Rendered == nil || stats.Errors == nil || *stats.Rendered+len(*stats.Errors) != stats.Total {
		return 0, fmt.Errorf("公式渲染统计缺失或数量不符")
	}
	if len(stats.Missing) > 0 {
		return 0, fmt.Errorf("图片缺失，拒绝交付残缺PDF: %v", stats.Missing)
	}
	if len(stats.FontErrors) > 0 {
		return 0, fmt.Errorf("本地字体加载失败: %v", stats.FontErrors)
	}
	if len(stats.Overflow) > 0 {
		return 0, fmt.Errorf("公式适配后仍存在溢出或编号重叠，拒绝交付裁剪成品: %v", stats.Overflow)
	}
	n := len(*stats.Errors)
	if n > 0 {
		logf(fmt.Sprintf("警告：%d条源公式无法渲染，PDF保留明确错误提示；不计为内容验收通过", n))
	}
	return n, h.printToPDFSTA(ctx, out)
}
