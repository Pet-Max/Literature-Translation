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

func TestWebView2FormulaExportFixes(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	// 覆盖：空公式与空白 <eq> 清理、1.0 缩放 >=800px 视口、双栏含 \tag 宽公式与双语混合引用块拆块跨栏、
	// 双栏第 1 栏行内长公式自适应，以及 TOC 目录副本不重复计错与独立 HTML/MathML 自动编号计数。
	wideEq := `A_{11}+A_{12}+A_{13}+A_{14}+A_{15}+A_{16}+A_{17}+A_{18}+A_{19}+A_{20} = B_{11}+B_{12}+B_{13}+B_{14}\tag{9.1}`
	md := strings.Join([]string{
		`# Heading with bad $\badcmdxyz$`,
		"",
		`Empty forms: $\normalfont$ $\(\)$ $&$ <eq></eq> ok <eq></eq> and $\phantom{x}$.`,
		"",
		"$$",
		wideEq,
		"$$",
		"",
		"> English quote lead text before wide equation.",
		">",
		"> $$",
		"> " + wideEq,
		"> $$",
		">",
		"> English quote trailing text after wide equation.",
		"",
		`Inline wide in col1: $\alpha_1+\alpha_2+\alpha_3+\alpha_4+\alpha_5+\alpha_6+\alpha_7+\alpha_8+\alpha_9+\alpha_{10}+\alpha_{11}+\alpha_{12}$.`,
		"",
		"$$",
		`\begin{align} x &= 1 \\ y &= 2 \tag{X} \\ z &= 3 \end{align}`,
		"$$",
	}, "\n")
	mdPath := filepath.Join(dir, "sample.md")
	if err := os.WriteFile(mdPath, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.pdf")
	report, err := PrintMarkdown(context.Background(), mdPath, dir, out, MarkdownOptions{
		Engine: EngineWebView2,
		Render: render.Options{NoCoverTitle: true, TOC: true, TwoColumn: true},
	}, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatalf("WebView2 two-column export failed: %v", err)
	}
	// 标题坏公式被 TOC 复制 1 份，但源公式错误数应严格为 1（不重复计错）
	if !report.FormulaErrorsKnown || report.FormulaErrors != 1 {
		t.Fatalf("expected 1 source formula error (excluding TOC copy), got %+v", report)
	}
	// align 含 2 个自动号行 + 1 个显式 \tag{X} 行：HTML 计数=2，MathML 计数=3
	if report.HTMLEqnCount != 2 || report.MMLEqnCount != 3 {
		t.Fatalf("unexpected eqn counts: html=%d mml=%d (want 2, 3)", report.HTMLEqnCount, report.MMLEqnCount)
	}
	txt, err := pdftext.ExtractText(out)
	if err != nil {
		t.Fatalf("ExtractText: %v", err)
	}
	for _, want := range []string{"(9.1)", "(1)", "(X)", "(2)", "English quote trailing text"} {
		if !strings.Contains(txt, want) {
			t.Errorf("PDF missing %q; excerpt=%q", want, txt)
		}
	}

	// 验证 PrintHTML 直传空 data-tex 节点时 renderAll 仍正确计数不报错
	rawHTML := render.Build("ok $x$", render.Options{NoCoverTitle: true})
	rawHTML = strings.Replace(rawHTML, `<article class="content">`, `<article class="content"><span class="ktx" data-tex=""></span>`, 1)
	outEmpty := filepath.Join(dir, "empty-node.pdf")
	repEmpty, err := PrintHTML(context.Background(), dir, rawHTML, outEmpty, "", EngineWebView2, false, nil)
	if err != nil || repEmpty.FormulaErrors != 0 {
		t.Fatalf("direct empty .ktx PrintHTML failed: err=%v rep=%+v", err, repEmpty)
	}

	// 验证分段续段独立计数器注入后 PDF 实际从 (3) 开始编号
	part2HTML := render.Build("$$\n\\begin{align} p &= 1 \\\\ q &= 2 \\end{align}\n$$", render.Options{NoCoverTitle: true})
	part2HTML = render.InjectEqnCounterReset(part2HTML, report.HTMLEqnCount, report.MMLEqnCount)
	outP2 := filepath.Join(dir, "part2.pdf")
	if _, err := PrintHTML(context.Background(), dir, part2HTML, outP2, "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("part2 PrintHTML failed: %v", err)
	}
	txt2, err := pdftext.ExtractText(outP2)
	compact2 := strings.Join(strings.Fields(txt2), "")
	if err != nil || !strings.Contains(compact2, "(3)") || !strings.Contains(compact2, "(4)") {
		t.Fatalf("continuation chunk equation numbering mismatch: err=%v text=%q", err, txt2)
	}
}

func TestWebView2WideSingleColTailPreserved(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()
	// 单栏超宽行间公式经冻结适配后，尾部文本须完整保留在最终 PDF 中（不被横向裁切）
	wide := strings.Repeat("x+", 42) + `\mathrm{END}`
	html := render.Build("$$\n"+wide+"\n$$", render.Options{NoCoverTitle: true})
	out := filepath.Join(dir, "frozen.pdf")
	if _, err := PrintHTML(context.Background(), dir, html, out, "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("wide single-col export failed: %v", err)
	}
	txt, err := pdftext.ExtractText(out)
	compact := strings.Join(strings.Fields(txt), "")
	if err != nil || !strings.Contains(compact, "END") {
		t.Fatalf("wide equation tail missing from PDF: err=%v text=%q", err, txt)
	}
}

func TestLegacyOverflowReportsWarning(t *testing.T) {
	if _, err := FindBrowser(); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	huge := strings.Repeat("x+", 100) + `\mathrm{ENDMATH}`
	html := render.Build("$$\n"+huge+"\n$$", render.Options{NoCoverTitle: true})
	out := filepath.Join(dir, "legacy-ov.pdf")
	var logs []string
	rep, err := PrintHTML(context.Background(), dir, html, out, "", EngineLegacy, false, func(s string) {
		logs = append(logs, s)
	})
	if err != nil {
		t.Fatalf("legacy compat route should still produce PDF with warning, got err=%v", err)
	}
	joined := strings.Join(rep.Warnings, "\n") + "\n" + strings.Join(logs, "\n")
	if !strings.Contains(joined, "仍溢出") {
		t.Fatalf("expected legacy overflow warning, got warnings=%v logs=%v", rep.Warnings, logs)
	}
}

func TestWebView2ZeroWidthLapInkOverflowAndMultiChunkTOC(t *testing.T) {
	requireWebView2(t)
	dir := t.TempDir()

	// 零宽 \mathllap 真实墨迹越出打印左边界，WebView2 必须拒收而非静默丢字
	llapHTML := render.Build(`$\mathllap{12345678901234567890}z$`, render.Options{NoCoverTitle: true})
	_, err := PrintHTML(context.Background(), dir, llapHTML, filepath.Join(dir, "llap.pdf"), "", EngineWebView2, false, nil)
	if err == nil || !strings.Contains(err.Error(), "拒绝交付裁剪成品") {
		t.Fatalf("expected WebView2 to reject overflowing \\mathllap, got err=%v", err)
	}
	// 行间 80 位 \mathllap 可经 ink-aware 适配缩至可排范围，导出 PDF 须完整保留数字；
	// 140 位 \mathllap 与 \mathrlap 缩至 6px 硬底仍越界，必须硬拒收
	dispLapFit := render.Build("$$\n\\mathllap{"+strings.Repeat("9", 80)+"}z\n$$", render.Options{NoCoverTitle: true})
	fitPDF := filepath.Join(dir, "dlap-fit.pdf")
	if _, err := PrintHTML(context.Background(), dir, dispLapFit, fitPDF, "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("fittable display \\mathllap failed: %v", err)
	}
	if ft, err := pdftext.ExtractText(fitPDF); err != nil || strings.Count(ft, "9") != 80 {
		t.Fatalf("fittable display \\mathllap lost digits: err=%v count9=%d", err, strings.Count(ft, "9"))
	}
	dispLap := render.Build("$$\n\\mathllap{"+strings.Repeat("9", 140)+"}z\n$$", render.Options{NoCoverTitle: true})
	if _, err := PrintHTML(context.Background(), dir, dispLap, filepath.Join(dir, "dlap.pdf"), "", EngineWebView2, false, nil); err == nil || !strings.Contains(err.Error(), "拒绝交付裁剪成品") {
		t.Fatalf("expected WebView2 to reject overflowing display \\mathllap, got err=%v", err)
	}
	dispRlap := render.Build("$$\nz\\mathrlap{"+strings.Repeat("8", 140)+"}\n$$", render.Options{NoCoverTitle: true})
	if _, err := PrintHTML(context.Background(), dir, dispRlap, filepath.Join(dir, "drlap.pdf"), "", EngineWebView2, false, nil); err == nil || !strings.Contains(err.Error(), "拒绝交付裁剪成品") {
		t.Fatalf("expected WebView2 to reject overflowing display \\mathrlap, got err=%v", err)
	}
	// 不可见的 \phantom 即使在 \mathllap 内也不得误报溢出
	phantomHTML := render.Build(`$\mathllap{\phantom{12345678901234567890}}z$`, render.Options{NoCoverTitle: true})
	if _, err := PrintHTML(context.Background(), dir, phantomHTML, filepath.Join(dir, "phantom.pdf"), "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("invisible \\phantom inside \\mathllap falsely rejected: %v", err)
	}

	// 完整 PrintMarkdown 两段合并 PDF（含标题自动编号 + TOC + \tag{B} + \notag + 续段自动编号）不得出现重号
	filler := strings.Repeat("Normal filler sentence to force two safe print chunks cleanly. ", 2500)
	md := strings.Join([]string{
		`# $$\begin{align}h&=0\end{align}$$`,
		"",
		"$$\\begin{align}\na&=1\\\\\nb&=2\\tag{B}\\\\\nc&=3\\notag\\\\\nd&=4\n\\end{align}$$",
		"",
		filler,
		"",
		"$$\\begin{align}\ne&=5\n\\end{align}$$",
	}, "\n")
	mdPath := filepath.Join(dir, "two-chunks.md")
	if err := os.WriteFile(mdPath, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	mergedOut := filepath.Join(dir, "merged.pdf")
	rep, err := PrintMarkdown(context.Background(), mdPath, dir, mergedOut, MarkdownOptions{
		Engine: EngineWebView2,
		Render: render.Options{NoCoverTitle: true, TOC: true},
	}, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatalf("multi-chunk TOC PrintMarkdown failed: %v", err)
	}
	if len(rep.Chunks) < 2 {
		t.Fatalf("expected at least 2 chunks, got %d", len(rep.Chunks))
	}
	txt, err := pdftext.ExtractText(mergedOut)
	if err != nil {
		t.Fatalf("ExtractText merged: %v", err)
	}
	compact := strings.Join(strings.Fields(txt), "")
	// 期望正文编号精确为 (1) h=0、(2) a=1、(B) b=2、(3) d=4、(4) e=5，且 TOC 副本不产生重复 (1) 或 (4)
	for _, want := range []string{"(1)", "(2)", "(B)", "(3)", "(4)"} {
		if c := strings.Count(compact, want); c != 1 {
			t.Errorf("expected label %s exactly once in merged PDF, got count=%d", want, c)
		}
	}
	if strings.Contains(compact, "(0)") {
		t.Errorf("unexpected misleading (0) in TOC/body")
	}

	// 封面标题内行内公式自适应与越界拒收、\begin{CD} 左右标签测量与拒收、
	// \mathllap{...}\tag{1} 避让重排保护与双栏含多公式引用块提升后兄弟公式字号复位
	titleFitHTML := render.Build("# $\\alpha_1+\\alpha_2+\\alpha_3+\\alpha_4+\\alpha_5+\\alpha_6+\\alpha_7+\\alpha_8+\\alpha_9+\\alpha_{10}+\\alpha_{11}+\\alpha_{12}+\\alpha_{13}+\\alpha_{14}$\n\n正文段落", render.Options{})
	if _, err := PrintHTML(context.Background(), dir, titleFitHTML, filepath.Join(dir, "title-fit.pdf"), "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("fittable cover .doc-title inline math failed: %v", err)
	}
	titleOverflowHTML := render.Build("# $\\mathllap{"+strings.Repeat("9", 140)+"}z$\n\n正文段落", render.Options{})
	if _, err := PrintHTML(context.Background(), dir, titleOverflowHTML, filepath.Join(dir, "title-ov.pdf"), "", EngineWebView2, false, nil); err == nil || !strings.Contains(err.Error(), "拒绝交付裁剪成品") {
		t.Fatalf("expected WebView2 to reject overflowing cover .doc-title math, got err=%v", err)
	}
	cdLeftHTML := render.Build("$$\n\\begin{CD} A \\\\ @V{"+strings.Repeat("7", 220)+"}VV \\\\ B \\end{CD}\n$$", render.Options{NoCoverTitle: true})
	if _, err := PrintHTML(context.Background(), dir, cdLeftHTML, filepath.Join(dir, "cd-left.pdf"), "", EngineWebView2, false, nil); err == nil || !strings.Contains(err.Error(), "拒绝交付裁剪成品") {
		t.Fatalf("expected WebView2 to reject overflowing CD left label, got err=%v", err)
	}
	cdRightHTML := render.Build("$$\n\\begin{CD} A \\\\ @VV{"+strings.Repeat("6", 220)+"}V \\\\ B \\end{CD}\n$$", render.Options{NoCoverTitle: true})
	if _, err := PrintHTML(context.Background(), dir, cdRightHTML, filepath.Join(dir, "cd-right.pdf"), "", EngineWebView2, false, nil); err == nil || !strings.Contains(err.Error(), "拒绝交付裁剪成品") {
		t.Fatalf("expected WebView2 to reject overflowing CD right label, got err=%v", err)
	}
	cdLeftFitPDF := filepath.Join(dir, "cd-left-fit.pdf")
	cdLeftFitHTML := render.Build("$$\n\\begin{CD} A \\\\ @V{"+strings.Repeat("7", 140)+"}VV \\\\ B \\end{CD}\n$$", render.Options{NoCoverTitle: true})
	if _, err := PrintHTML(context.Background(), dir, cdLeftFitHTML, cdLeftFitPDF, "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("fittable CD left label failed: %v", err)
	}
	if ft, err := pdftext.ExtractText(cdLeftFitPDF); err != nil || strings.Count(ft, "7") != 140 {
		t.Fatalf("fittable CD left label lost digits (ink not shrunk): err=%v count7=%d", err, strings.Count(ft, "7"))
	}
	tagLlapHTML := render.Build("$$\n\\mathllap{"+strings.Repeat("9", 80)+"}z\\tag{1}\n$$", render.Options{NoCoverTitle: true})
	tagLlapPDF := filepath.Join(dir, "dlap-tag.pdf")
	if _, err := PrintHTML(context.Background(), dir, tagLlapHTML, tagLlapPDF, "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("fittable tagged \\mathllap failed: %v", err)
	}
	if ft, err := pdftext.ExtractText(tagLlapPDF); err != nil || strings.Count(ft, "9") != 80 || !strings.Contains(strings.Join(strings.Fields(ft), ""), "(1)") {
		t.Fatalf("tagged \\mathllap lost digits or tag: err=%v count9=%d text=%q", err, strings.Count(ft, "9"), ft)
	}

	// 双栏含两个行间公式的纯公式引用块整体提升后，兄弟公式不能保留窄栏缩放残留的小字号
	bqSiblingMD := "> $$\n> A_1+A_2+A_3+A_4+A_5+A_6+A_7+A_8+A_9+A_{10}\n> $$\n>\n> $$\n> B_1+B_2+B_3+B_4+B_5+B_6+B_7+B_8+B_9+B_{10}+B_{11}+B_{12}\n> $$\n"
	bqSiblingHTML := render.Build(bqSiblingMD, render.Options{NoCoverTitle: true, TwoColumn: true})
	if _, err := PrintHTML(context.Background(), dir, bqSiblingHTML, filepath.Join(dir, "bq-sibling.pdf"), "", EngineWebView2, false, nil); err != nil {
		t.Fatalf("two-column multi-display blockquote export failed: %v", err)
	}
}
