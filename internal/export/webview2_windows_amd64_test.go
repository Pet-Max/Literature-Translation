//go:build windows && amd64

package export

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

func requireWebView2(t *testing.T) {
	t.Helper()
	if _, err := WebView2Version(); err != nil {
		t.Skip(err)
	}
}

func TestDefaultMarkdownUsesWebView2(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	md, out := filepath.Join(dir, "default.md"), filepath.Join(dir, "default.pdf")
	if err := os.WriteFile(md, []byte("# 默认导出\n\n中文正文 $x_i^2+1$，DEFAULTWEBVIEW2END。\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var logs []string
	report, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{}, func(s string) {
		logs = append(logs, s)
		t.Log(s)
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Engine != EngineWebView2 || !report.FormulaErrorsKnown || report.FormulaErrors != 0 || len(report.Chunks) != 1 {
		t.Fatalf("unexpected default export report: %+v", report)
	}
	joined := strings.Join(logs, "\n")
	for _, want := range []string{"排版预处理完成：结构还原", "单段成品写入完成："} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing single-chunk phase log %q in:\n%s", want, joined)
		}
	}
	text, err := pdftext.ExtractText(out)
	if err != nil || !strings.Contains(text, "DEFAULTWEBVIEW2END") {
		t.Fatalf("default PDF text missing: %q, %v", text, err)
	}
}

func TestWebView2RichDocument(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 640, 1029))
	for y := 0; y < 1029; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 255), uint8(y % 255), 100, 255})
		}
	}
	f, err := os.Create(filepath.Join(dir, "tall.png"))
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(f, img)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	md := "# 中文排版测试\n\n中英文 Test123，$x_i^2$。\n\n$$\\frac{a+b}{c}+\\sqrt{x}=" + strings.Repeat("x+", 28) + "y\\tag{11.6.10}$$\n\n> ![长图](tall.png)\n\n中文图注。\n\n| 中文 | English |\n|---|---|\n| 123 | ENDTEST |\n"
	out := filepath.Join(dir, "rich.pdf")
	r, err := PrintHTML(context.Background(), dir, render.Build(md, render.Options{}), out, "", EngineWebView2, true, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatal(err)
	}
	if r.FormulaErrors != 0 {
		t.Fatal(r)
	}
	text, err := pdftext.ExtractText(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "ENDTEST") || !strings.Contains(text, "Test123") {
		t.Fatal("missing searchable text")
	}
}
func TestWebView2MissingImageAndBadFormula(t *testing.T) {
	requireWebView2(t)
	for _, tc := range []struct {
		name, md      string
		fail          bool
		formulaErrors int
	}{{"missing", "![missing](not-here.png)", true, 0}, {"bad-formula", "正文 $\\notARealCommand{x}$。", false, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "out.pdf")
			r, err := PrintHTML(context.Background(), dir, render.Build(tc.md, render.Options{}), out, "", EngineWebView2, true, func(s string) { t.Log(s) })
			if tc.fail {
				if err == nil || !strings.Contains(err.Error(), "图片缺失") {
					t.Fatal("missing image silently passed")
				}
				if _, err := os.Stat(out); !os.IsNotExist(err) {
					t.Fatal("partial PDF retained")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if r.FormulaErrors != tc.formulaErrors {
					t.Fatal(r)
				}
			}
		})
	}
}
func TestWebView2Cancellation(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := PrintHTML(ctx, dir, render.Build("test $x$", render.Options{}), filepath.Join(dir, "out.pdf"), "", EngineWebView2, true, nil)
	if err == nil {
		t.Fatal("expected cancellation")
	}
	if time.Since(start) > 8*time.Second {
		t.Fatal("cancellation cleanup too slow")
	}
}

func TestWebView2MultiChunkSmallMarkdownAndPhaseLogs(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{12, 120, 180, 255})
		}
	}
	f, err := os.Create(filepath.Join(dir, "fig.png"))
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(f, img)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}

	var b strings.Builder
	b.WriteString("# 小正文分段与阶段耗时测试\n\n![插图](fig.png)\n\n公式示例 $\\frac{x^2+1}{y+2} = z$。\n\n")
	denseSpan := strings.Repeat("**a** *b* `c` ", 30)
	for i := 1; i <= 180; i++ {
		fmt.Fprintf(&b, "第 %d 段：%s\n\n", i, denseSpan)
	}
	b.WriteString("结束标记 SMALLMDPHASEEND。\n")

	md := filepath.Join(dir, "small-multi.md")
	if err := os.WriteFile(md, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(md)
	if err != nil || st.Size() >= 128<<10 {
		t.Fatalf("unexpected small-multi.md size: st=%v err=%v", st, err)
	}

	out := filepath.Join(dir, "small-multi.pdf")
	var logs []string
	report, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{}, func(s string) {
		logs = append(logs, s)
		t.Log(s)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Chunks) < 2 {
		t.Fatalf("expected >= 2 chunks so merge/watermark timing runs, got %d", len(report.Chunks))
	}
	if !report.FormulaErrorsKnown || report.FormulaErrors != 0 {
		t.Fatalf("unexpected formula stats: %+v", report)
	}
	joined := strings.Join(logs, "\n")
	for _, want := range []string{
		"排版预处理完成：结构还原",
		"合并PDF完成：",
		"补连续总页码完成：",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing phase timing log %q in:\n%s", want, joined)
		}
	}
	text, err := pdftext.ExtractText(out)
	if err != nil || !strings.Contains(text, "SMALLMDPHASEEND") {
		t.Fatalf("output PDF text verification failed: err=%v containsEnd=%v", err, strings.Contains(text, "SMALLMDPHASEEND"))
	}
}

func TestWebView2MarkdownCancellation(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	md := filepath.Join(dir, "cancel.md")
	if err := os.WriteFile(md, []byte("# 取消测试\n\n"+strings.Repeat("包含公式 $x_i^2+1$ 的长段落内容。\n\n", 40)), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "cancel.pdf")
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := PrintMarkdown(ctx, md, dir, out, MarkdownOptions{}, nil)
	if err == nil {
		t.Fatal("expected markdown cancellation error")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("markdown cancellation cleanup too slow: %v", time.Since(start))
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("partial output PDF retained: statErr=%v", statErr)
	}
}

func TestInjectPrintPageCSSAndNilCleanupSafety(t *testing.T) {
	releaseWV2Resources(nil)
	releaseWV2Resources(&wv2OwnedResources{})

	for _, tc := range []struct {
		name     string
		html     string
		footer   bool
		wantErr  bool
		wantBody string
	}{
		{"lowercase", "<html><head><title>a</title></head><body>ok</body></html>", true, false, `counter(page) " / " counter(pages)`},
		{"uppercase-unicode", "<html><HEAD><title>İ测试</title></HEAD><body>ok</body></html>", false, false, `content:none;`},
		{"missing-head", "<body>fragment</body>", true, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := injectPrintPageCSS(tc.html, tc.footer)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %s, got %q", tc.name, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(got, tc.wantBody) || !strings.Contains(got, "<body>ok</body>") {
				t.Fatalf("injected HTML missing expected parts: %q", got)
			}
		})
	}
}

func TestWebView2DataURIImageExport(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	// 1x1 蓝色 PNG 的内嵌 data URI（不放宽现有 WebResourceRequested 外域 403 拦截规则，实测验证兼容性）
	const png1x1 = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC"
	html := `<!doctype html><html><head><meta charset="utf-8"><script>window.__ktxDone=true;window.__renderStats={rendered:0,errors:[]};function fitWideFormulas(){}function fitWideOverflow(){}function fitPrintFormulas(){}function formulaOverflowPx(){return 0;}</script></head><body><p>DATAURIIMGTEST</p><img src="` + png1x1 + `" width="16" height="16"></body></html>`
	out := filepath.Join(dir, "data-uri.pdf")
	report, err := PrintHTML(context.Background(), dir, html, out, "", EngineWebView2, true, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatalf("内嵌 data:image 图片在现有安全拦截策略下导出失败: %v", err)
	}
	if !report.FormulaErrorsKnown || report.FormulaErrors != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	text, err := pdftext.ExtractText(out)
	if err != nil || !strings.Contains(text, "DATAURIIMGTEST") {
		t.Fatalf("data URI PDF text verification failed: err=%v text=%q", err, text)
	}
}
