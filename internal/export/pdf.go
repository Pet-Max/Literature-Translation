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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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

// RedactedTail 先对整段输出按 UTF-8 规范化并清洗所有 http(s):// 与 ws(s):// 路径，
// 再按 UTF-8 字节安全截断尾部（含 3 字节省略号在内不超过 maxBytes）。
func (b *browserOutputBuf) RedactedTail(maxBytes int) string {
	b.mu.Lock()
	raw := b.buf.String()
	b.mu.Unlock()
	return redactBrowserTail(raw, maxBytes)
}

func redactBrowserTail(raw string, maxBytes int) string {
	cleaned := strings.TrimSpace(redactBrowserURLs(strings.ToValidUTF8(raw, "\uFFFD")))
	return truncateUTF8TailBytes(cleaned, maxBytes)
}

// browserCrashWindow 是浏览器输出里与进程退出有关的三个有上限的窗口。
// 任何一段都不等于根因；它们的作用是让最早的真实线索不被尾部的 context canceled 盖掉。
type browserCrashWindow struct {
	FirstImportant     string   // 最早的一条含 ERROR: 或 FATAL: 的行
	LastFatal          string   // 最后一条含 FATAL: 的行
	Tail               string   // 退出前的尾部（已与前两段走同一脱敏规则）
	ExitCount          int      // 含 "exited unexpectedly" 的行数
	ExitCodes          []string // 这些行里出现过的退出码（去重，按首次出现排序，受 browserExitCodesMax 限制），附十六进制
	ExitCodesTruncated int      // 超出 browserExitCodesMax 未列出的去重退出码个数
}

// 三个输出窗口按 UTF-8 字节设硬上限（均包含 3 字节省略号）：
// 512 + 512 + 768 = 1792 字节，加上中文窗口标题和换行分隔符后仍严格 <= 2048 字节（2 KiB）。
// 整条 browserExitedError.Error() 另受 4096 字节上限约束（远低于工人协议 64 KiB 单行上限）。
const (
	browserFirstMaxBytes        = 512
	browserFatalMaxBytes        = 512
	browserTailMaxBytes         = 768
	browserWindowsTotalMaxBytes = 2048
	browserExitCodesMax         = 16
	browserExitedErrorMaxBytes  = 4096
)

var (
	// 访问令牌通过 X-Lit-Token 请求头传递，不放在 URL 中；
	// 清洗 http(s):// 与 ws(s):// 路径是为了避免暴露相对资源路径、外链或本机 DevTools 调试端点。
	browserURLRe      = regexp.MustCompile(`(?:https?|wss?)://[^\s"'<>]+`)
	browserExitCodeRe = regexp.MustCompile(`exit_code=(-?\w+)`)
)

// CrashWindow 从已累积的浏览器输出里取三个窗口和进程退出计数。
func (b *browserOutputBuf) CrashWindow() browserCrashWindow {
	b.mu.Lock()
	raw := b.buf.String()
	b.mu.Unlock()
	w := browserCrashWindow{Tail: redactBrowserTail(raw, browserTailMaxBytes)}
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		cleaned := strings.TrimSpace(redactBrowserURLs(strings.ToValidUTF8(line, "\uFFFD")))
		switch {
		case strings.Contains(cleaned, "FATAL:"):
			if w.FirstImportant == "" {
				w.FirstImportant = truncateUTF8HeadBytes(cleaned, browserFirstMaxBytes)
			}
			w.LastFatal = truncateUTF8HeadBytes(cleaned, browserFatalMaxBytes)
		case strings.Contains(cleaned, "ERROR:"):
			if w.FirstImportant == "" {
				w.FirstImportant = truncateUTF8HeadBytes(cleaned, browserFirstMaxBytes)
			}
		}
		if strings.Contains(cleaned, "exited unexpectedly") {
			w.ExitCount++
			if m := browserExitCodeRe.FindStringSubmatch(cleaned); m != nil && !seen[m[1]] {
				seen[m[1]] = true
				if len(w.ExitCodes) < browserExitCodesMax {
					w.ExitCodes = append(w.ExitCodes, formatExitCode(m[1]))
				} else {
					w.ExitCodesTruncated++
				}
			}
		}
	}
	return w
}

// redactBrowserURLs 统一清洗 http(s):// 与 ws(s):// 的路径、查询串与片段，只保留协议和主机。
func redactBrowserURLs(s string) string {
	return browserURLRe.ReplaceAllStringFunc(s, func(u string) string {
		i := strings.Index(u, "://")
		if i < 0 {
			return u
		}
		if j := strings.IndexAny(u[i+3:], "/?#"); j >= 0 {
			return u[:i+3+j] + "/…"
		}
		return u
	})
}

// truncateUTF8HeadBytes 按 UTF-8 字节上限截断头部（绝不切碎多字节字符，返回值含省略号 <= maxBytes）。
func truncateUTF8HeadBytes(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	if maxBytes <= len(ellipsis) {
		return ""
	}
	limit := maxBytes - len(ellipsis)
	cut := 0
	for idx, r := range s {
		w := utf8.RuneLen(r)
		if idx+w > limit {
			break
		}
		cut = idx + w
	}
	return s[:cut] + ellipsis
}

// truncateUTF8TailBytes 按 UTF-8 字节上限截断尾部（绝不切碎多字节字符，返回值含省略号 <= maxBytes）。
func truncateUTF8TailBytes(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	if maxBytes <= len(ellipsis) {
		return ""
	}
	limit := maxBytes - len(ellipsis)
	start := len(s)
	for idx := range s {
		if len(s)-idx <= limit {
			start = idx
			break
		}
	}
	return ellipsis + s[start:]
}

// formatExitCode 把 Chromium 日志里的十进制退出码并排换成十六进制，便于对照 NTSTATUS。
// 例：-1073741790 → "-1073741790 (0xC0000022)"。认不出的按 64 字节上限安全截断返回。
func formatExitCode(tok string) string {
	if v, err := strconv.ParseInt(tok, 10, 32); err == nil {
		return fmt.Sprintf("%s (0x%08X)", tok, uint32(v))
	}
	if v, err := strconv.ParseUint(tok, 10, 32); err == nil {
		return fmt.Sprintf("%s (0x%08X)", tok, uint32(v))
	}
	return truncateUTF8HeadBytes(tok, 64)
}

// browserExitedError：浏览器在打印完成前就断了，chromedp 这时只给出 context canceled，
// 真正的线索在浏览器输出里。错误文本把已确认的事实放在最前，原始错误和三个窗口跟在后面。
// 它属于引擎故障（没有发布任何成品），不属于可重试的启动类故障。
type browserExitedError struct {
	cause  error
	window browserCrashWindow
	// startup：调试连接还没建立就断了，浏览器是在启动阶段结束的。
	startup bool
}

// legacyExitedFact 是已确认的事实：只说连接断了、本次没有成品，不断言是哪个进程、为什么。
const legacyExitedFact = "Legacy 浏览器在打印完成前中止（与导出器的调试连接已断开），已中止本次导出"
const legacyStartupLostFact = "Legacy 浏览器在启动阶段中断（调试连接未能建立或被关闭），已中止本次导出"

func (e *browserExitedError) Error() string {
	var b strings.Builder
	b.WriteString(e.engineFailureFact() + "。" + engineFailureGuidance)
	if e.cause != nil {
		causeMsg := redactBrowserURLs(strings.ToValidUTF8(e.cause.Error(), "\uFFFD"))
		b.WriteString("\n原始错误: " + truncateUTF8HeadBytes(causeMsg, 512))
	}
	if e.window.ExitCount > 0 {
		codes := e.window.ExitCodes
		if len(codes) == 0 {
			codes = []string{"未知"}
		}
		suffix := ""
		if e.window.ExitCodesTruncated > 0 {
			suffix = fmt.Sprintf("（另省略 %d 个退出码）", e.window.ExitCodesTruncated)
		}
		b.WriteString(fmt.Sprintf("\n进程异常退出 %d 次，退出码 %s%s", e.window.ExitCount, strings.Join(codes, "、"), suffix))
	}
	if e.window.ExitCount == 0 && e.window.FirstImportant == "" && e.window.LastFatal == "" {
		b.WriteString("\n浏览器输出里没有留下进程退出记录")
	}
	var wb strings.Builder
	if e.window.FirstImportant != "" {
		wb.WriteString("\n浏览器输出（最早的重要错误）: " + truncateUTF8HeadBytes(redactBrowserURLs(e.window.FirstImportant), browserFirstMaxBytes))
	}
	if e.window.LastFatal != "" {
		wb.WriteString("\n浏览器输出（最终致命错误）: " + truncateUTF8HeadBytes(redactBrowserURLs(e.window.LastFatal), browserFatalMaxBytes))
	}
	if e.window.Tail != "" {
		wb.WriteString("\n浏览器输出（退出前尾部）: " + truncateUTF8TailBytes(redactBrowserURLs(e.window.Tail), browserTailMaxBytes))
	}
	if wb.Len() > 0 {
		b.WriteString(truncateUTF8HeadBytes(wb.String(), browserWindowsTotalMaxBytes))
	}
	return truncateUTF8HeadBytes(b.String(), browserExitedErrorMaxBytes)
}

func (e *browserExitedError) Unwrap() error { return e.cause }
func (e *browserExitedError) engineFailureFact() string {
	if e.startup {
		return legacyStartupLostFact
	}
	return legacyExitedFact
}

// isBrowserStartupMessage 识别 chromedp 的启动类错误：只有它们走既有的“最多 3 次”启动重试。
func isBrowserStartupMessage(msg string) bool {
	return strings.Contains(msg, "chrome failed to start") || strings.Contains(msg, "websocket url timeout reached")
}

// isDevToolsDialFailure 识别 chromedp 在浏览器已经通告调试端口、连接却建立不起来时给出的错误
// （浏览器在启动阶段就结束了）。它不在既有的启动类名单里，不走启动重试，只按引擎故障报告。
func isDevToolsDialFailure(msg string) bool {
	return strings.Contains(msg, `could not dial "ws://`)
}

// browserConnectionLost 报告 chromedp 与浏览器的调试连接是否已经断开：连接断开时 chromedp 会关闭
// 这个信号，并取消它自己的浏览器上下文。只读状态，不等待；浏览器还没建立时返回 false。
func browserConnectionLost(browserCtx context.Context) bool {
	c := chromedp.FromContext(browserCtx)
	if c == nil || c.Browser == nil {
		return false
	}
	select {
	case <-c.Browser.LostConnection:
		return true
	default:
		return false
	}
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
	pageCSS := `<style>@page{size:8.27in 11.69in;margin:.78in .70in;@bottom-center{content:` + pageFooter + `;font:8pt Arial;color:#666}} @page lit-table-wide{size:11.69in 8.27in;margin:.78in .70in;@bottom-center{content:` + pageFooter + `;font:8pt Arial;color:#666}} @media print{img{max-height:8.8in;object-fit:contain;break-inside:avoid}.lit-table-wide-page{page:lit-table-wide;break-after:page;page-break-after:always}}</style>`
	return htmlDoc[:idx] + pageCSS + htmlDoc[idx:], nil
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

func legacyMissingImagesError(missing []string) error {
	if len(missing) == 0 {
		return nil
	}
	// 不把本地图片相对路径写进工人错误与日志摘要，统一转为结构化 missing_asset 阻断。
	return printBlocked("missing_asset", "本地图片加载失败，拒绝交付残缺PDF", len(missing))
}

func printPDFLegacy(ctx context.Context, workDir, htmlContent, outPDF, userFontsDir string, footer bool, jobRoot string, logf func(string)) (htmlPrintStats, error) {
	browser, err := FindBrowser()
	if err != nil {
		return htmlPrintStats{}, err
	}
	htmlContent, err = injectPrintPageCSS(htmlContent, false)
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
	const legacyReportJS = `(()=>{if(typeof collectRenderReport==='function'){return JSON.stringify(collectRenderReport());}if(!window.__renderStats||!Array.isArray(window.__renderStats.errors))return '';var ov=typeof formulaOverflowPx==='function'?Array.from(document.querySelectorAll('.ktx-disp:not(.formula-error)')).filter(e=>formulaOverflowPx(e)>2).map((e,i)=>'#'+(i+1)+' over='+formulaOverflowPx(e).toFixed(1)+'px '+(e.getAttribute('data-tex')||'').slice(0,80)):[];return JSON.stringify({katexLoaded:(typeof katex!=='undefined'&&typeof katex.render==='function'),rendered:window.__renderStats.rendered||0,errors:window.__renderStats.errors,copyErrors:window.__renderStats.copyErrors||0,total:document.querySelectorAll('.ktx,.ktx-disp').length,htmlEqnCount:document.querySelectorAll('.doc-title .eqn-num,.content .eqn-num').length,mmlEqnCount:document.querySelectorAll('.doc-title .mml-eqn-num,.content .mml-eqn-num').length,overflowCount:ov.length,overflow:ov.slice(0,8),inlineOverflowCount:0,inlineOverflow:[]})})()`
	err = chromedp.Run(runCtx,
		// 本会话所有请求带上访问令牌（对应上方 HTTP 服务的校验）
		network.Enable(),
		network.SetExtraHTTPHeaders(network.Headers{"X-Lit-Token": token}),
		chromedp.Navigate(url),
		chromedp.Poll(`window.__ktxDone === true && (!document.fonts || document.fonts.status === "loaded")`, nil,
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
			return legacyMissingImagesError(missingImages)
		}),
		// 公式渲染与溢出报告整体取回（资源缺失与越界溢出与 WebView2 保持同一阻断门禁，合法红字公式降级保留并写明警告）。
		chromedp.Evaluate(legacyReportJS, &ktxStatsJSON),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if ktxStatsJSON == "" {
				return fmt.Errorf("缺少公式渲染结果")
			}
			var ktxStats struct {
				KatexLoaded             bool             `json:"katexLoaded"`
				Rendered                int              `json:"rendered"`
				Errors                  []string         `json:"errors"`
				CopyErrors              int              `json:"copyErrors"`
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
			if err := json.Unmarshal([]byte(ktxStatsJSON), &ktxStats); err != nil {
				return fmt.Errorf("解析公式渲染结果失败: %w", err)
			}
			printStats = htmlPrintStats{
				TableMath:      ktxStats.TableMath,
				TableLandscape: ktxStats.TableLandscape,
				FormulaErrors:  len(ktxStats.Errors),
				HTMLEqnCount:   ktxStats.HTMLEqnCount,
				MMLEqnCount:    ktxStats.MMLEqnCount,
			}
			if err := validateHTMLPrintAssets(ktxStats.Total, ktxStats.KatexLoaded, ktxStats.Missing, ktxStats.FontErrors); err != nil {
				return err
			}
			if ktxStats.Rendered+len(ktxStats.Errors)+ktxStats.CopyErrors != ktxStats.Total {
				printStats.FormulaErrorsUnknown = true
				if logf != nil {
					logf(fmt.Sprintf("警告：legacy 路线公式渲染统计数量不符（rendered=%d, errors=%d, copyErrors=%d, total=%d）；不计为完整验收通过",
						ktxStats.Rendered, len(ktxStats.Errors), ktxStats.CopyErrors, ktxStats.Total))
				}
			}
			// 完印门禁与 WebView2 一致：行间/行内越界或单元格重叠禁止发布为成功成品。
			if ktxStats.OverflowCount > 0 || len(ktxStats.Overflow) > 0 ||
				ktxStats.InlinePageOverflowCount > 0 || len(ktxStats.InlinePageOverflow) > 0 ||
				ktxStats.InlineOverflowCount > 0 || len(ktxStats.InlineOverflow) > 0 {
				ovTotal := max(ktxStats.OverflowCount, len(ktxStats.Overflow))
				inlTotal := max(ktxStats.InlinePageOverflowCount, len(ktxStats.InlinePageOverflow))
				cellTotal := max(ktxStats.InlineOverflowCount, len(ktxStats.InlineOverflow))
				return printBlocked("layout_overflow", "公式适配后仍存在越界或单元格重叠，拒绝交付裁剪成品", ovTotal+max(inlTotal, cellTotal))
			}
			if len(ktxStats.Errors) > 0 && logf != nil {
				seen := map[string]bool{}
				uniq := 0
				for _, m := range ktxStats.Errors {
					if !seen[m] {
						seen[m] = true
						uniq++
						if uniq <= 8 {
							logf(fmt.Sprintf("公式降级样例 %d: %s", uniq, formulaErrorKind(m)))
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
				PreferCSSPageSize:   true,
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
		// 内容门禁已经提供安全诊断，不附带浏览器输出（可能含路径或正文）。
		var blocked *printContentError
		if errors.As(err, &blocked) {
			return htmlPrintStats{}, blocked
		}
		// 启动类错误（chrome failed to start）已由 chromedp 自带浏览器输出；
		// 其余错误（轮询超时、打印失败等）的浏览器输出本会被丢弃，这里补上，
		// 否则 Edge 静默失败时无任何诊断线索
		// 启动类错误在附带任何浏览器输出之前先判定，分类不受下面的窗口影响。
		startup := isBrowserStartupMessage(err.Error())
		// 浏览器一侧在打印完成前断了，有三种已确认的表现：调试连接建立不起来（启动阶段就结束）、
		// chromedp 因连接断开而取消自己的上下文、连接信号已经关闭。调用方的 ctx 没有被取消或超时，
		// 说明不是用户取消和超时。换成以事实开头的引擎故障说明，带上三个有上限的输出窗口。
		dialLost := isDevToolsDialFailure(err.Error())
		exited := !startup && ctx.Err() == nil && (dialLost || errors.Is(err, context.Canceled) || browserConnectionLost(browserCtx))
		var w browserCrashWindow
		if exited {
			w = browserOutput.CrashWindow()
		}
		if startup {
			// startup 错误可能内嵌了未经清洗的浏览器输出 URL，在附带尾部或返回前先统一脱敏。
			err = errors.New(redactBrowserURLs(err.Error()))
		}
		// 引擎故障的说明已带输出窗口（含退出前尾部），不再另附一份尾部；其余错误路径同样走统一脱敏尾部。
		if out := browserOutput.RedactedTail(browserTailMaxBytes); out != "" && !exited && !strings.Contains(err.Error(), out) {
			err = fmt.Errorf("%w\n浏览器输出: %s", err, out)
		}
		if exited {
			err = &browserExitedError{cause: err, window: w, startup: dialLost}
		}
		if startup {
			return htmlPrintStats{}, &browserStartupError{err}
		}
	}
	if err != nil {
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

// validateHTMLPrintAssets 在 HTML 打印导出前核验公式引擎、图片资源与本地字体是否就绪，缺失时阻断交付。
func validateHTMLPrintAssets(total int, katexLoaded bool, missing, fontErrors []string) error {
	if total > 0 && !katexLoaded {
		return printBlocked("missing_asset", "KaTeX 公式引擎脚本未就绪，拒绝交付残缺PDF", total)
	}
	if len(missing) > 0 {
		return printBlocked("missing_asset", "图片缺失，拒绝交付残缺PDF", len(missing))
	}
	if len(fontErrors) > 0 {
		return printBlocked("missing_asset", "本地字体加载失败", len(fontErrors))
	}
	return nil
}

// KaTeX diagnostics include surrounding TeX (and sometimes paths). Retain
// only a bounded command name for troubleshooting, never the input context.
var unknownCommand = regexp.MustCompile(`Undefined control sequence: \\([a-zA-Z]{1,64})\b`)

func formulaErrorKind(msg string) string {
	if m := unknownCommand.FindStringSubmatch(msg); m != nil {
		return "未识别命令 " + m[1]
	}
	return "公式无法排版"
}
