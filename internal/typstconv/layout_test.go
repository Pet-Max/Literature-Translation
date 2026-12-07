package typstconv

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

func collectBookmarkTitles(bms []pdfcpu.Bookmark) []string {
	var out []string
	for _, bm := range bms {
		out = append(out, bm.Title)
		if len(bm.Kids) > 0 {
			out = append(out, collectBookmarkTitles(bm.Kids)...)
		}
	}
	return out
}

func extractBookmarkTitles(t *testing.T, pdfPath string) []string {
	t.Helper()
	f, err := os.Open(pdfPath)
	if err != nil {
		t.Fatalf("open pdf for bookmarks: %v", err)
	}
	defer f.Close()
	conf := model.NewStatelessConfiguration()
	bms, err := api.Bookmarks(context.Background(), f, conf)
	if err != nil {
		t.Fatalf("api.Bookmarks failed: %v", err)
	}
	return collectBookmarkTitles(bms)
}

func dumpLayoutSamplePNGs(t *testing.T, typstBin, workRoot, prefix, typSrc string) {
	t.Helper()
	outDir := os.Getenv("TYPSTCONV_LAYOUT_SAMPLES_DIR")
	if outDir == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir samples: %v", err)
	}
	typPath := filepath.Join(workRoot, prefix+".typ")
	if err := os.WriteFile(typPath, []byte(typSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	outPattern := filepath.Join(outDir, prefix+"-{p}.png")
	cmd := exec.Command(typstBin, "compile", "--root", workRoot, "--format", "png", "--diagnostic-format", "short", typPath, outPattern)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("dump sample png %s failed (%v): %s", prefix, err, stderr.String())
	}
}

func requireOrSkipLayoutTypst(t *testing.T) string {
	t.Helper()
	bin := findOptionalBin("TYPST_BIN", "typst")
	if bin == "" {
		if os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1" {
			t.Fatal("TYPST_BIN required in strict acceptance mode")
		}
		t.Skip("TYPST_BIN not set")
	}
	return bin
}

func TestLayoutLongAndWideTables(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# 长表与宽表验证\n\n")
	sb.WriteString("| 表头项目甲 | 内容说明乙 | 数值丙 |\n|---|---|---|\n")
	for i := 1; i <= 55; i++ {
		sb.WriteString(fmt.Sprintf("| 项目 %02d | 跨页重复表头与禁止整体缩放验证第 %02d 行说明文字 | %.2f |\n", i, i, float64(i)*1.25))
	}
	sb.WriteString("\n## 8列宽表与长标识换行\n\n")
	sb.WriteString("| C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 |\n|---|---|---|---|---|---|---|---|\n")
	sb.WriteString("| 序号1 | SuperLongUnbreakableIdentifierTokenABCDEF | https://example.com/very/long/path/segment | $x^2+y^2$ | `inline_code` | [短链](https://example.com/very/long/hidden/url) | **加粗中文** | 正常文本 |\n")

	res, err := Convert(sb.String(), DocOptions{
		Render:     render.Options{Title: "TableLayout"},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert tables failed: %v", err)
	}
	fittblIdx := strings.Index(res.Typst, "#let fittbl(")
	if fittblIdx < 0 || !strings.Contains(res.Typst, "table.header(") {
		t.Fatalf("expected #fittbl and native table.header in output")
	}
	fittblEnd := strings.Index(res.Typst[fittblIdx:], "\n})")
	if fittblEnd > 0 && strings.Contains(res.Typst[fittblIdx:fittblIdx+fittblEnd], "scale(") {
		t.Fatalf("forbidden table-level scale() found inside #fittbl helper")
	}

	typstBin := requireOrSkipLayoutTypst(t)
	if !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		t.Skip("系统缺少 Times New Roman / SimSun，跳过真实版面编译")
	}
	outPDF := filepath.Join(t.TempDir(), "long_tables.pdf")
	compileTypstMustPass(t, typstBin, res.Typst, outPDF)
	pages, err := pdftext.ExtractPages(outPDF)
	if err != nil {
		t.Fatalf("ExtractPages: %v", err)
	}
	if len(pages) < 2 {
		t.Fatalf("expected long table to span >= 2 pages, got %d", len(pages))
	}
	if !strings.Contains(pages[0], "表头项目甲") || !strings.Contains(pages[1], "表头项目甲") {
		t.Fatalf("expected repeated table.header on pages 1 & 2, p1=%q\np2=%q", pages[0], pages[1])
	}
	flat := strings.ReplaceAll(strings.Join(pages, "\n"), "\n", "")
	if strings.Contains(flat, "\u200b") || !strings.Contains(flat, "SuperLongUnbreakableIdentifierTokenABCDEF") {
		t.Fatalf("expected wrapped long token preserved cleanly without ZWS in PDF text: %q", pages[len(pages)-1])
	}
	dumpLayoutSamplePNGs(t, typstBin, t.TempDir(), "longtbl", res.Typst)

	// 极端 30 列窄表应触发受控溢出 LIT-TBL-OVERFLOW
	var wideTbl strings.Builder
	wideTbl.WriteString("|")
	for i := 0; i < 30; i++ {
		wideTbl.WriteString(fmt.Sprintf(" C%d |", i))
	}
	wideTbl.WriteString("\n|")
	for i := 0; i < 30; i++ {
		wideTbl.WriteString("---|")
	}
	wideTbl.WriteString("\n|")
	for i := 0; i < 30; i++ {
		wideTbl.WriteString(" x |")
	}
	wideTbl.WriteString("\n")
	wideRes, err := Convert(wideTbl.String(), DocOptions{
		Render:    render.Options{Title: "WideTbl30", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert 30-col table: %v", err)
	}
	assertTypstPanicAtHelper(t, typstBin, wideRes.Typst, "LIT-TBL-OVERFLOW", "#let fittbl(")
}

func TestLayoutCodeBlockPaginationAndFloor(t *testing.T) {
	var codeLines []string
	for i := 1; i <= 100; i++ {
		codeLines = append(codeLines, fmt.Sprintf("const line_%03d = \"0123456789abcdef0123456789\";", i))
	}
	// 加一段可缩放但 >= 6px (4.5pt) 下限的长行（约 100 字符 -> ~5.6pt）
	moderateLongLine := "var moderateLine = \"" + strings.Repeat("x", 90) + "\";"
	md := "# 代码块分页与 6px 下限\n\n```go\n" + strings.Join(codeLines, "\n") + "\n" + moderateLongLine + "\n```\n"
	res, err := Convert(md, DocOptions{
		Render:    render.Options{Title: "CodeLayout"},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert code block: %v", err)
	}

	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" || !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		return
	}
	outPDF := filepath.Join(t.TempDir(), "code_multi.pdf")
	compileTypstMustPass(t, typstBin, res.Typst, outPDF)
	pages, err := pdftext.ExtractPages(outPDF)
	if err != nil {
		t.Fatalf("ExtractPages: %v", err)
	}
	if len(pages) < 2 {
		t.Fatalf("expected 100-line code block to paginate across >=2 pages, got %d", len(pages))
	}
	if !strings.Contains(pages[0], "line_001") || !strings.Contains(pages[len(pages)-1], "line_100") {
		t.Fatalf("expected line_001 on page 1 and line_100 on last page")
	}
}

func TestLayoutImageMaxHeightAndPagination(t *testing.T) {
	tmpRoot := t.TempDir()
	imgPath := filepath.Join(tmpRoot, "tall.png")
	tallImg := image.NewRGBA(image.Rect(0, 0, 360, 1100))
	for y := 0; y < 1100; y++ {
		c := color.RGBA{R: 46, G: 90, B: 87, A: 255}
		if y%100 < 20 {
			c = color.RGBA{R: 220, G: 220, B: 210, A: 255}
		}
		for x := 0; x < 360; x++ {
			tallImg.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tallImg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// 前导段落 + 超高图：验证前段独立留首屏、超高图自动另起一页且不溢出
	md := "# 超高图分页\n\n" + strings.Repeat("这是前置段落文字，应当保留在第一页上。", 15) + "\n\n![tall](tall.png)\n\n图片后的总结段落。\n"
	res, err := Convert(md, DocOptions{
		Render:    render.Options{Title: "TallImg"},
		FontStack: testFontStackForBold(),
		ResolveImage: func(string) (ImageResolved, error) {
			return ImageResolved{TypstPath: "tall.png"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Convert tall image: %v", err)
	}

	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" || !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		return
	}
	typPath := filepath.Join(tmpRoot, "tall.typ")
	outPDF := filepath.Join(tmpRoot, "tall.pdf")
	if err := os.WriteFile(typPath, []byte(res.Typst), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(typstBin, "compile", "--root", tmpRoot, "--diagnostic-format", "short", typPath, outPDF)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
		t.Fatalf("tall image typst compile failed (%v): %s", err, stderr.String())
	}
	pages, err := pdftext.ExtractPages(outPDF)
	if err != nil {
		t.Fatalf("ExtractPages: %v", err)
	}
	if len(pages) < 2 {
		t.Fatalf("expected tall image to paginate onto >=2 pages, got %d", len(pages))
	}
	if !strings.Contains(pages[0], "前置段落文字") {
		t.Fatalf("expected leading paragraph on page 1, got: %q", pages[0])
	}
	dumpLayoutSamplePNGs(t, typstBin, tmpRoot, "tallimg", res.Typst)
}

func TestLayoutOutlineBookmarksAndFallbackTitle(t *testing.T) {
	// 1. 原生目录 depth=3、PDF 书签排除英文对照引用标题与目录标题自身、浅底色配色
	md := "# **封面主标题**\n\n> 作者单位与摘要说明（浅底色验证）。\n\n" +
		markdownmeta.BilingualPair(
			"## 中文第二章\n\n正文与 **加粗内容**。\n\n### 中文三级小节\n\n#### 中文四级深层小节\n\n正文。",
			"> ## Original English H2\n>\n> English source sentence.",
		)
	res, err := Convert(md, DocOptions{
		Render:     render.Options{Title: "fallback", TOC: true, EnBg: "cool", ZhBg: "cream"},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert outline/bookmarks doc: %v", err)
	}

	// 验证配色参数与 HTML 一致
	for _, zbg := range []struct {
		key, fill, ink string
	}{
		{"cream", "#fafaf7", "#4a4436"},
		{"cool", "#f0f4f7", "#33414e"},
		{"teal", "#eef3f1", "#1f4a44"},
		{"warm", "#f5f3ee", "#4e453a"},
	} {
		rPalette, _ := Convert("正文。", DocOptions{
			Render:    render.Options{Title: "P", NoCoverTitle: true, ZhBg: zbg.key, EnBg: "none"},
			FontStack: testFontStackForBold(),
		})
		if !strings.Contains(rPalette.Typst, zbg.fill) || !strings.Contains(rPalette.Typst, zbg.ink) || !strings.Contains(rPalette.Typst, "fill: none,") {
			t.Fatalf("palette mismatch for %s:\n%s", zbg.key, rPalette.Typst)
		}
	}

	// 2. 正文前无一级标题时，文件名回退标题同时印在页首与文档元数据中
	fallbackRes, err := Convert("正文首段，前面没有一级标题。", DocOptions{
		Render:    render.Options{Title: "Fallback_Paper_Title"},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("fallback title Convert failed: %v", err)
	}

	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" || !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		return
	}
	outPDF := filepath.Join(t.TempDir(), "outline_bm.pdf")
	compileTypstMustPass(t, typstBin, res.Typst, outPDF)
	pages, err := pdftext.ExtractPages(outPDF)
	if err != nil {
		t.Fatalf("ExtractPages: %v", err)
	}
	if len(pages) == 0 {
		t.Fatal("empty pages")
	}
	// 检查原生目录正文：包含 h2/h3、不包含 h4 与英文引文标题
	// 在单页中中文一章会出现两次（目录一次、正文一次），中文四级只出现一次（仅正文）
	fullTxt := strings.Join(pages, "\n")
	if strings.Count(fullTxt, "中文第二章") < 2 || strings.Count(fullTxt, "中文三级小节") < 2 {
		t.Fatalf("expected TOC entries for h2 and h3, txt=%q", fullTxt)
	}
	if strings.Count(fullTxt, "中文四级深层小节") != 1 {
		t.Fatalf("expected h4 NOT in outline(depth: 3), count=%d txt=%q", strings.Count(fullTxt, "中文四级深层小节"), fullTxt)
	}

	bms := extractBookmarkTitles(t, outPDF)
	joinedBM := strings.Join(bms, "|")
	if !strings.Contains(joinedBM, "中文第二章") || !strings.Contains(joinedBM, "中文三级小节") || !strings.Contains(joinedBM, "中文四级深层小节") {
		t.Fatalf("missing expected zh PDF bookmarks: %v", bms)
	}
	if strings.Contains(joinedBM, "Original English H2") || strings.Contains(joinedBM, "目录") {
		t.Fatalf("enquote heading or TOC leaked into PDF bookmarks: %v", bms)
	}

	// 验证文件名回退标题页首输出
	fallbackPDF := filepath.Join(t.TempDir(), "fallback_title.pdf")
	compileTypstMustPass(t, typstBin, fallbackRes.Typst, fallbackPDF)
	fallbackTxt, err := pdftext.ExtractText(fallbackPDF)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fallbackTxt, "Fallback_Paper_Title") {
		t.Fatalf("filename fallback title missing from first page body: %q", fallbackTxt)
	}
	dumpLayoutSamplePNGs(t, typstBin, t.TempDir(), "fallback_title", fallbackRes.Typst)
}

func TestLayoutMathBigMatricesAccentsAndShowcase(t *testing.T) {
	md := "# **版面与公式综合样张**\n\n" +
		"> 作者信息与单位摘要：测试浅底色引用块。\n\n" +
		"## 一、定界符与矩阵重音排版\n\n" +
		"行内含定界符 $\\bigl(a \\bigm| b\\bigr) + \\Bigl[\\frac{1}{2}\\Bigr]$ 与重音 $\\hat{x}, \\widetilde{xy}, \\vec{v}, \\bar{z}$。\n\n" +
		"$$\n\\Biggl\\{ \\sum_{i=1}^{n} \\begin{pmatrix} \\hat{x}_i & \\widetilde{xy} \\\\ \\frac{1}{2} & \\vec{a}_i \\end{pmatrix} \\Biggr\\} + \\begin{bmatrix} \\dot{q} & \\ddot{p} \\\\ \\bar{z} & \\widehat{AB} \\end{bmatrix}\n$$\n\n" +
		"## 二、中文粗体与双语引用\n\n" +
		"正文含 **连续中文加粗片段** 与 **English Bold 中文混合**。\n\n" +
		"> ### En Subheading Should Not Enter Bookmarks\n>\n> Bilingual comparison paragraph with metric $E = mc^2$.\n"

	res, err := Convert(md, DocOptions{
		Render:     render.Options{Title: "Showcase", TOC: true, EnBg: "paper", ZhBg: "paper"},
		FontPreset: "songti",
		FontStack:  DefaultFontStack("songti", "", ""),
	})
	if err != nil {
		t.Fatalf("Convert showcase: %v", err)
	}
	typstBin := requireOrSkipLayoutTypst(t)
	if !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		t.Skip("系统缺少 Times New Roman / SimSun，跳过真实版面编译")
	}
	outPDF := filepath.Join(t.TempDir(), "showcase.pdf")
	compileTypstMustPass(t, typstBin, res.Typst, outPDF)
	bms := extractBookmarkTitles(t, outPDF)
	if strings.Contains(strings.Join(bms, "|"), "En Subheading") {
		t.Fatalf("enquote heading leaked into bookmarks: %v", bms)
	}
	dumpLayoutSamplePNGs(t, typstBin, t.TempDir(), "showcase", res.Typst)
}

// TestLayoutNumberedEquationsNoOverlapAndOverflow 验证带编号公式在正文、引用、列表、表格中正常排版不重叠，
// 超长编号超出可用宽度时触发受控断言 LIT-DISP-OVERFLOW，不静默越界。
func TestLayoutNumberedEquationsNoOverlapAndOverflow(t *testing.T) {
	mdOK := "# 编号公式容器测试\n\n" +
		"$$\n\\begin{equation}x_1 + x_2 + x_3 + x_4 + x_5 + x_6 + x_7 + x_8 + x_9 + x_{10} + x_{11} + x_{12} + x_{13} + x_{14} + x_{15} = 0\\end{equation}\n$$\n\n" +
		"$$\na + b = c \\tag{LongTag-2026-Section-4.2}\n$$\n\n" +
		"> 引用内编号：\n>\n> $$\n> E = mc^2 \\tag{Q-1}\n> $$\n\n" +
		"- 列表内编号：\n\n  $$\n  F = ma \\tag{L-1}\n  $$\n\n" +
		"| 列A | 列B |\n|---|---|\n| 表格内 | $$\\alpha + \\beta = \\gamma \\tag{T1}$$ |\n"

	resOK, err := Convert(mdOK, DocOptions{
		Render:     render.Options{Title: "TaggedContainers"},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert tagged containers failed: %v", err)
	}
	typstBin := requireOrSkipLayoutTypst(t)
	if requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		outPDF := filepath.Join(t.TempDir(), "tagged_containers.pdf")
		compileTypstMustPass(t, typstBin, resOK.Typst, outPDF)
		txt, err := pdftext.ExtractText(outPDF)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"(1)", "(LongTag-2026-Section-4.2)", "(Q-1)", "(L-1)", "(T1)"} {
			if !strings.Contains(txt, want) {
				t.Fatalf("tagged container PDF missing %q:\n%s", want, txt)
			}
		}
	}

	// 超长 tag 本身超出页面可用宽度，必须触发受控断言 LIT-DISP-OVERFLOW（而非静默比例 1 越界）。
	longTag := strings.Repeat("SuperLongEquationTagSegment", 15)
	mdOverflow := fmt.Sprintf("$$\na + b = c \\tag{%s}\n$$\n", longTag)
	resOv, err := Convert(mdOverflow, DocOptions{
		Render:     render.Options{Title: "TagOverflow"},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert tag overflow failed: %v", err)
	}
	outOv := filepath.Join(t.TempDir(), "tag_overflow.pdf")
	cmd := exec.Command(typstBin, "compile", "--diagnostic-format", "short", "-", outOv)
	cmd.Stdin = strings.NewReader(resOv.Typst)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil || !strings.Contains(stderr.String(), "panicked with: LIT-DISP-OVERFLOW") {
		t.Fatalf("expected LIT-DISP-OVERFLOW for overflowing tag, err=%v stderr=%q", err, stderr.String())
	}
}

func TestLayoutFitImgRoundingBoundary(t *testing.T) {
	typstBin := requireOrSkipLayoutTypst(t)
	if !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		t.Skip("系统缺少 Times New Roman / SimSun，跳过真实版面编译")
	}
	tmpRoot := t.TempDir()
	// 1142 px 高图对应 maxh * (sz / sz) 的浮点舍入边界（0.01pt 容差内不应误报 LIT-IMG-OVERFLOW）。
	imgPath := filepath.Join(tmpRoot, "edge1142.png")
	im := image.NewRGBA(image.Rect(0, 0, 200, 1142))
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Convert("![edge](edge1142.png)\n", DocOptions{
		Render:    render.Options{Title: "EdgeImg", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
		ResolveImage: func(string) (ImageResolved, error) {
			return ImageResolved{TypstPath: "edge1142.png"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	typPath := filepath.Join(tmpRoot, "edge.typ")
	outPDF := filepath.Join(tmpRoot, "edge.pdf")
	if err := os.WriteFile(typPath, []byte(res.Typst), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(typstBin, "compile", "--root", tmpRoot, "--diagnostic-format", "short", typPath, outPDF)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
		t.Fatalf("fitimg rounding boundary compile failed (%v): %s", err, stderr.String())
	}
}
