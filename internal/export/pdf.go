// Package export 提供隔离工人进程内的 HTML/Markdown 到 PDF 打印导出能力。
//
// 默认使用系统 WebView2 分段打印，保留本机 Edge/Chrome 兼容路线；
// 通过携带单次访问令牌的本地回环路由提供文档（/__doc/）与内置资源。
package export

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"literature-translation/internal/render"
)

// browserOutputBuf 收集无头浏览器的 stdout/stderr。chromedp 的 CombinedOutput
// 会在独立 goroutine 里持续写入（浏览器存活期间不停止），必须加锁才能在
// 错误处理路径安全读取。
type browserOutputBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *browserOutputBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	const limit = 256 << 10
	if n >= limit {
		b.buf.Reset()
		_, _ = b.buf.Write(p[n-limit:])
		return n, nil
	}
	if b.buf.Len()+n > limit {
		b.buf.Next(b.buf.Len() + n - limit)
	}
	_, err := b.buf.Write(p)
	return n, err
}

// Tail 取末尾至多 n 个 rune 的累积输出。
func (b *browserOutputBuf) Tail(n int) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := []rune(strings.TrimSpace(b.buf.String()))
	if len(r) > n {
		return "…" + string(r[len(r)-n:])
	}
	return string(r)
}

// FindBrowser 按顺序探测可用于导出的浏览器路径：Edge 优先，Chrome 兜底
// （chromedp 对二者同等驱动；精简系统常见"无 Edge 有 Chrome"）。
// App Paths 注册表覆盖 HKLM 机器级与 HKCU 用户级安装。
func FindBrowser() (string, error) {
	for _, p := range []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	for _, exe := range []string{`msedge.exe`, `chrome.exe`} {
		for _, root := range []string{`HKLM\SOFTWARE`, `HKCU\SOFTWARE`} {
			out, err := exec.Command("reg", "query",
				root+`\Microsoft\Windows\CurrentVersion\App Paths\`+exe, "/ve").Output()
			if err != nil {
				continue
			}
			if i := strings.Index(string(out), "REG_SZ"); i >= 0 {
				p := strings.TrimSpace(string(out[i+len("REG_SZ"):]))
				p = strings.Trim(p, "\" \r\n")
				if p != "" && strings.Contains(strings.ToLower(p), exe) {
					if _, err := os.Stat(p); err == nil {
						return p, nil
					}
				}
			}
		}
	}
	return "", errors.New("未找到 Microsoft Edge 或 Chrome，无法导出 PDF（任装其一即可）")
}

// 文档相对路径与应用内置资源使用不同的 URL 空间。
const documentPrefix = "/__doc/"

func printHandler(workDir, htmlContent, userFontsDir, token string) (string, http.Handler) {
	mux := http.NewServeMux()
	files := http.StripPrefix(documentPrefix, http.FileServer(http.Dir(workDir)))
	mux.HandleFunc(documentPrefix, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != documentPrefix {
			files.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(htmlContent))
	})
	mux.Handle("/assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(render.AssetsSub()))))
	if userFontsDir != "" {
		if _, err := os.Stat(userFontsDir); err == nil {
			mux.Handle("/userfonts/", http.StripPrefix("/userfonts/", http.FileServer(http.Dir(userFontsDir))))
		}
	}
	return documentPrefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Lit-Token") != token {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// PrintPDF 使用默认 WebView2 路线将 HTML 打印到新的暂存文件，不覆盖既有文件。
// 正式发布、输入复检与占用时另存由管线处理。
func PrintPDF(ctx context.Context, workDir, htmlContent, outPDF, userFontsDir string, logf func(string)) (string, error) {
	_, err := PrintHTML(ctx, workDir, htmlContent, outPDF, userFontsDir, "", true, logf)
	if err != nil {
		return "", err
	}
	return outPDF, nil
}

func printPDFLegacy(ctx context.Context, workDir, htmlContent, outPDF, userFontsDir string, footer bool, jobRoot string, logf func(string)) (htmlPrintStats, error) {
	browser, err := FindBrowser()
	if err != nil {
		return htmlPrintStats{}, err
	}

	// 临时服务只接受携带当前打印任务令牌的请求。
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return htmlPrintStats{}, fmt.Errorf("生成访问令牌失败: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	pagePath, handler := printHandler(workDir, htmlContent, userFontsDir, token)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return htmlPrintStats{}, err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)
	defer srv.Close()
	url := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, pagePath)

	profileDir := filepath.Join(jobRoot, "legacy-profile")
	err = os.Mkdir(profileDir, 0700)
	if err != nil {
		return htmlPrintStats{}, err
	}
	// The supervisor removes the profile only after the complete Job is empty.

	var browserOutput browserOutputBuf
	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(browser),
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		// 部分 Chromium/Edge 版本在 stderr 走管道时会全缓冲，导致 DevTools 端点通告
		//（chromedp 靠扫描它启动）延迟不刷出，引发 "chrome failed to start"；
		// 启用 stderr 直写日志以保证端点通告及时可见。
		chromedp.Flag("enable-logging", "stderr"),
		chromedp.UserDataDir(profileDir),
		chromedp.CombinedOutput(&browserOutput),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, allocOpts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx, chromedp.WithErrorf(func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		// 忽略 Chromium/Edge 新增 IPAddressSpace 枚举值导致的无害 cdproto 反序列化日志
		if strings.Contains(msg, "unknown IPAddressSpace value") {
			return
		}
		log.Printf("%s", msg)
	}))
	defer cancelBrowser()
	// 每段的预算由工人监督器统一控制，取消沿调用上下文传递。
	runCtx := browserCtx

	// 公式渲染等待预算随公式规模自适应（30s..90s），防万级公式文档在慢机上误超时
	ktxPollTimeout := 30*time.Second + time.Duration(strings.Count(htmlContent, `class="ktx`)/250)*time.Second
	if ktxPollTimeout > 90*time.Second {
		ktxPollTimeout = 90 * time.Second
	}

	var printStats htmlPrintStats
	var ktxStatsJSON string
	var missingImages []string
	const legacyPrepareJS = `typeof prepareForPrint==='function'?prepareForPrint():(window.__printFrozen=true,fitWideFormulas(),fitWideOverflow(),fitPrintFormulas(),true)`
	const legacyReportJS = `(()=>{if(typeof collectRenderReport==='function'){return JSON.stringify(collectRenderReport());}if(!window.__renderStats||!Array.isArray(window.__renderStats.errors))return '';var ov=typeof formulaOverflowPx==='function'?Array.from(document.querySelectorAll('.ktx-disp:not(.formula-error)')).filter(e=>formulaOverflowPx(e)>2).map((e,i)=>'#'+(i+1)+' over='+formulaOverflowPx(e).toFixed(1)+'px '+(e.getAttribute('data-tex')||'').slice(0,80)):[];return JSON.stringify({rendered:window.__renderStats.rendered||0,errors:window.__renderStats.errors,copyErrors:window.__renderStats.copyErrors||0,total:document.querySelectorAll('.ktx,.ktx-disp').length,htmlEqnCount:document.querySelectorAll('.doc-title .eqn-num,.content .eqn-num').length,mmlEqnCount:document.querySelectorAll('.doc-title .mml-eqn-num,.content .mml-eqn-num').length,overflowCount:ov.length,overflow:ov.slice(0,8),inlineOverflowCount:0,inlineOverflow:[]})})()`
	err = chromedp.Run(runCtx,
		// 本会话所有请求带上访问令牌（对应上方 HTTP 服务的校验）
		network.Enable(),
		network.SetExtraHTTPHeaders(network.Headers{"X-Lit-Token": token}),
		chromedp.Navigate(url),
		chromedp.Poll(`window.__ktxDone === true`, nil,
			chromedp.WithPollingTimeout(ktxPollTimeout)),
		// 打印前由 Go 侧再驱动两轮冻结适配（保留全局 fitPrintFormulas 调用链）
		chromedp.Sleep(300*time.Millisecond),
		chromedp.Evaluate(legacyPrepareJS, nil),
		chromedp.Sleep(400*time.Millisecond),
		chromedp.Evaluate(legacyPrepareJS, nil),
		chromedp.Sleep(300*time.Millisecond),
		// 只检查文档本地图；不改变远程资源的安全策略。
		chromedp.Evaluate(fmt.Sprintf(`Array.from(document.images).filter(img => {
			const url = img.currentSrc || img.src;
			return url.startsWith(location.origin + %q) && (!img.complete || img.naturalWidth === 0);
		}).slice(0, 5).map(img => img.getAttribute("src"))`, documentPrefix), &missingImages),
		chromedp.ActionFunc(func(context.Context) error {
			if len(missingImages) > 0 {
				return fmt.Errorf("排版未能加载本地图片：%s", strings.Join(missingImages, "、"))
			}
			return nil
		}),
		// 公式渲染与溢出报告整体取回（兼容路线保留产物，但明确告警溢出与不完整验收，不再静默放行）
		chromedp.Evaluate(legacyReportJS, &ktxStatsJSON),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if ktxStatsJSON == "" {
				return fmt.Errorf("缺少公式渲染结果")
			}
			var ktxStats struct {
				Rendered            int      `json:"rendered"`
				Errors              []string `json:"errors"`
				CopyErrors          int      `json:"copyErrors"`
				Total               int      `json:"total"`
				HTMLEqnCount        int      `json:"htmlEqnCount"`
				MMLEqnCount         int      `json:"mmlEqnCount"`
				OverflowCount       int      `json:"overflowCount"`
				Overflow            []string `json:"overflow"`
				InlineOverflowCount int      `json:"inlineOverflowCount"`
				InlineOverflow      []string `json:"inlineOverflow"`
			}
			if err := json.Unmarshal([]byte(ktxStatsJSON), &ktxStats); err != nil {
				return fmt.Errorf("解析公式渲染结果失败: %w", err)
			}
			// 降级放行：兼容路线照常产出 PDF，但记录完整错误/溢出/计数差异告警（不计为完整验收通过）
			printStats = htmlPrintStats{
				FormulaErrors: len(ktxStats.Errors),
				HTMLEqnCount:  ktxStats.HTMLEqnCount,
				MMLEqnCount:   ktxStats.MMLEqnCount,
			}
			if ktxStats.Rendered+len(ktxStats.Errors)+ktxStats.CopyErrors != ktxStats.Total && logf != nil {
				logf(fmt.Sprintf("警告：legacy 路线公式渲染统计数量不符（rendered=%d, errors=%d, copyErrors=%d, total=%d）；不计为完整验收通过",
					ktxStats.Rendered, len(ktxStats.Errors), ktxStats.CopyErrors, ktxStats.Total))
			}
			if ktxStats.OverflowCount > 0 && logf != nil {
				logf(fmt.Sprintf("警告：legacy 路线有 %d 处行间公式适配后仍溢出，PDF 可能存在裁切，不计为完整验收通过，样本: %v",
					ktxStats.OverflowCount, ktxStats.Overflow))
			}
			if ktxStats.InlineOverflowCount > 0 && logf != nil {
				logf(fmt.Sprintf("警告：legacy 路线有 %d 处行内公式越出所在栏/单元格边界，样本: %v",
					ktxStats.InlineOverflowCount, ktxStats.InlineOverflow))
			}
			if len(ktxStats.Errors) > 0 && logf != nil {
				seen := map[string]bool{}
				uniq := 0
				for _, m := range ktxStats.Errors {
					if !seen[m] {
						seen[m] = true
						uniq++
						if uniq <= 8 {
							logf(fmt.Sprintf("降级样例 %d: %s", uniq, m))
						}
					}
				}
				logf(fmt.Sprintf("公式渲染降级 %d 处（样例去重 %d 条），坏公式以红字源码保留在 PDF 中", len(ktxStats.Errors), uniq))
			}
			params := page.PrintToPDFParams{
				PaperWidth:          8.27, // A4 竖版
				PaperHeight:         11.69,
				MarginTop:           0.78,
				MarginBottom:        0.78,
				MarginLeft:          0.70,
				MarginRight:         0.70,
				PrintBackground:     true,
				DisplayHeaderFooter: footer,
				HeaderTemplate:      "<div></div>",
				FooterTemplate: `<div style="width:100%;text-align:center;` +
					`font-size:8px;color:#666;">— <span class="pageNumber"></span>` +
					` / <span class="totalPages"></span> —</div>`,
			}
			buf, _, err := params.Do(ctx)
			if err != nil {
				return fmt.Errorf("打印 PDF 失败: %w", err)
			}
			return writeStagedPDF(outPDF, bytes.NewReader(buf))
		}),
	)
	if err != nil {
		// 打印超时单独说明（避免漏出英文的 context deadline exceeded）；
		// 保留取消原因；超时不作为启动类瞬时错误重试。
		if errors.Is(err, context.DeadlineExceeded) {
			return htmlPrintStats{}, fmt.Errorf("PDF 打印超时：文档较大或公式较多（%w）", err)
		}
		// 启动类错误（chrome failed to start）已由 chromedp 自带浏览器输出；
		// 其余错误（轮询超时、打印失败等）的浏览器输出本会被丢弃，这里补上，
		// 否则 Edge 静默失败时无任何诊断线索
		if out := browserOutput.Tail(400); out != "" && !strings.Contains(err.Error(), out) {
			err = fmt.Errorf("%w\n浏览器输出: %s", err, out)
		}
	}
	if err != nil {
		if strings.Contains(err.Error(), "chrome failed to start") || strings.Contains(err.Error(), "websocket url timeout reached") {
			return htmlPrintStats{}, &browserStartupError{err}
		}
		return htmlPrintStats{}, err
	}
	return printStats, nil
}

func writeStagedPDF(path string, data io.Reader) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if _, err := io.Copy(f, data); err != nil {
		return err
	}
	return f.Sync()
}
