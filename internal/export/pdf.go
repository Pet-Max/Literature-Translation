// Package export 用系统 Edge 或 Chrome（无头）把渲染好的 HTML 打印为 PDF。
//
// 流程：在 127.0.0.1 随机端口起临时 HTTP 服务（根为工作目录，附
// /assets/ 供给嵌入的 KaTeX）→ chromedp 驱动导出浏览器打开 final.html →
// 轮询 window.__ktxDone（KaTeX 渲染完成标志）→ page.printToPDF 落盘。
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
	return b.buf.Write(p)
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

// PrintPDF 将 HTML 打印到一个新的暂存文件，不覆盖既有文件。
// 正式发布、输入复检与占用时另存由管线处理。
func PrintPDF(ctx context.Context, workDir, htmlContent, outPDF, userFontsDir string, logf func(string)) (string, error) {
	browser, err := FindBrowser()
	if err != nil {
		return "", err
	}

	// 临时服务只接受携带当前打印任务令牌的请求。
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("生成访问令牌失败: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	pagePath, handler := printHandler(workDir, htmlContent, userFontsDir, token)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(ln)
	defer srv.Close()
	url := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, pagePath)

	profileDir, err := os.MkdirTemp("", "literature-edge-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(profileDir)

	var browserOutput browserOutputBuf
	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(browser),
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		// Edge 157 起实测：stderr 走管道时被应用层全缓冲，DevTools 端点通告
		//（chromedp 靠扫描它启动）延迟不刷出，导致 "chrome failed to start"；
		// 此 flag 强制日志直写 stderr，恢复端点通告的即时可见。
		chromedp.Flag("enable-logging", "stderr"),
		chromedp.UserDataDir(profileDir),
		chromedp.CombinedOutput(&browserOutput),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, allocOpts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx, chromedp.WithErrorf(func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		// 忽略新版 Chromium/Edge 新增 IPAddressSpace 值导致的无害 cdproto 反序列化刷屏
		if strings.Contains(msg, "unknown IPAddressSpace value") {
			return
		}
		log.Printf("%s", msg)
	}))
	defer cancelBrowser()
	// 整本直出限时 6 分钟。超限即视为整本打印规模类失败，由调用方
	// （pipeline.export）转为分段打印回退，避免在无法完成的超大文档上无谓等待。
	runCtx, cancelRun := context.WithTimeout(browserCtx, 6*time.Minute)
	defer cancelRun()

	// 公式渲染等待预算随公式规模自适应（30s..90s），防万级公式文档在慢机上误超时
	ktxPollTimeout := 30*time.Second + time.Duration(strings.Count(htmlContent, `class="ktx`)/250)*time.Second
	if ktxPollTimeout > 90*time.Second {
		ktxPollTimeout = 90 * time.Second
	}

	var ktxStatsJSON string
	var missingImages []string
	err = chromedp.Run(runCtx,
		// 本会话所有请求带上访问令牌（对应上方 HTTP 服务的校验）
		network.Enable(),
		network.SetExtraHTTPHeaders(network.Headers{"X-Lit-Token": token}),
		chromedp.Navigate(url),
		chromedp.Poll(`window.__ktxDone === true`, nil,
			chromedp.WithPollingTimeout(ktxPollTimeout)),
		// 打印前由 Go 侧再驱动两轮适配（字体晚到时布局会变，页面自身
		// 的定时器可能已经停了）：宽公式 → 宽表格/代码块 → 打印期公式
		// 第二阶段（无下限续缩，见 render.js fitPrintFormulas 注释）
		chromedp.Sleep(300*time.Millisecond),
		chromedp.Evaluate(`fitWideFormulas();fitWideOverflow();fitPrintFormulas()`, nil),
		chromedp.Sleep(400*time.Millisecond),
		chromedp.Evaluate(`fitWideFormulas();fitWideOverflow();fitPrintFormulas()`, nil),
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
		// 公式渲染结果整体取回（数量+样例消息）；空串说明页面异常
		chromedp.Evaluate(`window.__renderStats && Array.isArray(window.__renderStats.errors)
			? JSON.stringify({ n: window.__renderStats.errors.length,
				msgs: window.__renderStats.errors.slice(0, 8) })
			: '' `, &ktxStatsJSON),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if ktxStatsJSON == "" {
				return fmt.Errorf("缺少公式渲染结果")
			}
			var ktxStats struct {
				N    int      `json:"n"`
				Msgs []string `json:"msgs"`
			}
			if err := json.Unmarshal([]byte(ktxStatsJSON), &ktxStats); err != nil {
				return fmt.Errorf("解析公式渲染结果失败: %w", err)
			}
			// 降级放行：个别公式解析失败不再否决整个任务——失败公式已在
			// 页面上以红字源码呈现（render.js 的 catch 路径），PDF 照常
			// 产出，避免长文档因局部受损公式而整任务失败无产物。
			if ktxStats.N > 0 && logf != nil {
				// 双语对照下同一坏公式在英文引用行与中文行各渲染一次、
				// 错误串相同——去重条数才对应「独立坏公式」数
				seen := map[string]bool{}
				uniq := 0
				for _, m := range ktxStats.Msgs {
					if !seen[m] {
						seen[m] = true
						uniq++
						logf(fmt.Sprintf("降级样例 %d/%d: %s", uniq, len(ktxStats.Msgs), m))
					}
				}
				logf(fmt.Sprintf("公式渲染降级 %d 处（样例去重 %d 条），坏公式以红字源码保留在 PDF 中", ktxStats.N, uniq))
			}
			params := page.PrintToPDFParams{
				PaperWidth:          8.27, // A4 竖版
				PaperHeight:         11.69,
				MarginTop:           0.78,
				MarginBottom:        0.78,
				MarginLeft:          0.70,
				MarginRight:         0.70,
				PrintBackground:     true,
				DisplayHeaderFooter: true,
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
		// 包裹 %w 供 IsPrintScaleErr 分类，触发调用方的分段打印回退
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("PDF 打印超时（6 分钟）：文档较大或公式较多时可能发生（%w）", err)
		}
		// 启动类错误（chrome failed to start）已由 chromedp 自带浏览器输出；
		// 其余错误（轮询超时、打印失败等）的浏览器输出本会被丢弃，这里补上，
		// 否则 Edge 静默失败时无任何诊断线索
		if out := browserOutput.Tail(400); out != "" && !strings.Contains(err.Error(), out) {
			err = fmt.Errorf("%w\n浏览器输出: %s", err, out)
		}
	}
	if err != nil {
		return "", err
	}
	return outPDF, nil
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

// IsPrintScaleErr 判定是否为「整本文档打印规模类」失败：打印生成阶段
// 崩溃（Chromium -32000 Printing failed，落在「打印 PDF 失败」前缀里）
// 或整本直出超时。这类失败换多大的预算都出不来，应由调用方切分段落
// 分批打印再合并；浏览器启动类瞬时故障不属此列（另有自动重试）。
func IsPrintScaleErr(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) ||
		strings.Contains(err.Error(), "打印 PDF 失败")
}
