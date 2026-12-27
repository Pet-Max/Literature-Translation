package typstconv

import (
	"bytes"
	"errors"
	"html"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

func TestCrossDisciplinaryPositiveAndRejectionRegression(t *testing.T) {
	const posMD = "\xEF\xBB\xBF" + `# Cross-Disciplinary \eqref{eq:navier} Study

Note<sup>\eqref{eq:navier}</sup> and prose \ref{eq:navier}, inline $u=\eqref{eq:navier}$, and blank $$   $$ plus $   $.

$$u_t + (u\cdot\nabla)u = -\nabla p + \nu \Delta u \tag{3.1}\label{eq:navier}$$

Reaction $\ce{2H2 + O2 -> 2H2O}$ and $\ce{SO4^{2-}(aq)}$ and $\ce{Fe^{2+}}$ with $\ce{Co + CO}$.

Kinematics $\dv{f}{x}$, $\dv[2]{x}{t}$, $\pdv[2]{\psi}{x}$, and units $\SI{9.81}{\meter\per\second\squared}$, $\qty{1.20e-3}{\micro\ampere}$, $\SI{27}{\degreeCelsius}$.

\begin{align}
x &= \frac{1}{2} \tag{1.1} \\
\frac{a}{b} &= \frac{c + \frac{d}{e}}{f + \frac{g}{h + i}} \notag \\
y_{i_0} &= \sum_{k=1}^{n} \frac{1}{k^2} + z^{2^m} \\
\text{very long left side} &= \xrightarrow{\text{long arrow label}} B \tag{*}
\end{align}

Also missing \ref{missing}, code ` + "`\\eqref{eq:navier}`" + `.

~~~tex
$$\label{eq:navier}\tag{99.9}$$
\eqref{eq:navier}
~~~`

	htmlDoc, htmlStats := render.BuildWithStats(posMD, render.Options{})
	res, err := Convert(posMD, DocOptions{})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		t.Fatalf("span accounting mismatch: %d != %d", res.Stats.SpanCheckAccounted, res.Stats.SpanCheckTotal)
	}
	if htmlStats.Scientific != res.Stats.Scientific {
		t.Fatalf("audit mismatch html=%+v typst=%+v", htmlStats.Scientific, res.Stats.Scientific)
	}
	if res.Stats.FormulaErrors != 0 {
		t.Fatalf("unexpected formula errors: %+v", res.Stats)
	}
	// Blank $$   $$ and $   $ must not inflate counts on either HTML or Typst, nor diverge from Scientific.Formulas.
	htmlFormulas := strings.Count(htmlDoc, `class="ktx"`) + strings.Count(htmlDoc, `class="ktx-disp"`)
	typstFormulas := res.Stats.InlineFormulas + res.Stats.DisplayFormulas
	if htmlFormulas != typstFormulas || typstFormulas != res.Stats.Scientific.Formulas {
		t.Fatalf("formula count mismatch html=%d typst=%d audit=%d", htmlFormulas, typstFormulas, res.Stats.Scientific.Formulas)
	}
	if !strings.Contains(htmlDoc, `<h1 class="doc-title">Cross-Disciplinary (3.1) Study</h1>`) {
		t.Fatalf("BOM-prefixed CoverH1 or sup ref failed in HTML:\n%s", htmlDoc[:minInt(len(htmlDoc), 600)])
	}
	if !strings.Contains(htmlDoc, `<sup>(3.1)</sup>`) {
		t.Fatalf("nested \\eqref inside <sup> not resolved in HTML:\n%s", htmlDoc)
	}
	if !strings.Contains(res.Typst, `#super[`+escapeTypstMarkup("(3.1)")+`]`) {
		t.Fatalf("nested \\eqref inside <sup> not resolved in Typst:\n%s", res.Typst)
	}
	if res.Stats.MissingGlyphCount != 0 {
		t.Fatalf("BOM should not trigger missing glyph warning: %v", res.Stats.MissingGlyphSamples)
	}
	if strings.Contains(htmlDoc, `\ce{`) || strings.Contains(htmlDoc, `\SI{`) || strings.Contains(htmlDoc, `\dv{`) {
		t.Fatalf("supported scientific syntax left unexpanded in HTML")
	}
	for _, want := range []string{"(3.1)", "prose 3.1", `{\text{(3.1)}}`, `\ref{missing}`, `\eqref{eq:navier}`} {
		if !strings.Contains(htmlDoc, want) {
			t.Errorf("HTML missing %q", want)
		}
	}
	if res.Stats.Scientific.Resolved != 4 || res.Stats.Scientific.Unresolved != 1 {
		t.Fatalf("unexpected ref counts: %+v", res.Stats.Scientific)
	}
	if strings.Count(res.Typst, "#fitdisp($ #h(0pt) $") > 0 {
		t.Fatalf("blank display math emitted phantom fitdisp block")
	}

	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		outPDF := filepath.Join(t.TempDir(), "cross_disc.pdf")
		compileTypstMustPass(t, typstBin, res.Typst, outPDF)
		pages, err := pdftext.ExtractPages(outPDF)
		if err != nil {
			t.Fatalf("ExtractPages: %v", err)
		}
		txt := strings.ReplaceAll(strings.Join(pages, "\n"), "\u00a0", " ")
		for _, want := range []string{"Cross-Disciplinary (3.1) Study", "(3.1)", "prose 3.1", "H2O", "9.81", "missing", "(1.1)", "(1)", "(*)", "long arrow label"} {
			if !strings.Contains(txt, want) {
				t.Errorf("rendered PDF missing %q; text=%q", want, txt)
			}
		}
		if strings.Contains(txt, "\uFEFF") {
			t.Errorf("rendered PDF leaked UTF-8 BOM character")
		}
	}

	// Negative / rejection counterexamples: never partially expand, guess numbers, or bypass strict mode.
	negScientific := []string{
		`$\pdv{f}{x}{y}$`,
		`$\dv*{f}{x}$`,
		`$\ce{Co+CO}$`,
		`$\ce{Fe2+}$`,
		`$\ce{Xx2}$`,
		`$\ce{H2 -> O2 -> N2}$`,
		`$\SI{1.2}{\unknownunit}$`,
		`$\num{12.3.4}$`,
	}
	for _, sample := range negScientific {
		h, hs := render.BuildWithStats("Item "+sample, render.Options{})
		inner := strings.Trim(sample, "$")
		if hs.Scientific.Unhandled != 1 || hs.Scientific.Expanded != 0 || !strings.Contains(h, html.EscapeString(inner)) {
			t.Errorf("counterexample %s misconverted or miscounted: stats=%+v html=%s", sample, hs.Scientific, h)
		}
	}
	dupRefDoc := "See \\eqref{dup} and $p \\neq \\ref{dup}$.\n\n$$x\\tag{1}\\label{dup}$$\n\n$$y\\tag{2}\\label{dup}$$"
	dh, ds := render.BuildWithStats(dupRefDoc, render.Options{})
	dt, derr := Convert(dupRefDoc, DocOptions{})
	if derr != nil || ds.Scientific != dt.Stats.Scientific || ds.Scientific.Resolved != 0 || ds.Scientific.Unresolved != 2 || ds.Scientific.UnboundLabels != 2 || dt.Stats.FormulaErrors != 3 || !strings.Contains(dh, `\eqref{dup}`) {
		t.Fatalf("duplicate label ref must not guess: derr=%v ds=%+v dt=%+v", derr, ds.Scientific, dt.Stats)
	}

	// Strict mode must fail on FormulaUnsupported, whereas FormulaFallback:true preserves raw delimiter+source.
	const unsupMD = `$\textcolor{notacssname}{x}$`
	if _, err := Convert(unsupMD, DocOptions{}); err == nil {
		t.Fatal("strict mode must reject FormulaUnsupported")
	} else {
		var ce *ConvertError
		if !errors.As(err, &ce) || ce.Kind != FormulaUnsupported {
			t.Fatalf("expected ConvertError(FormulaUnsupported), got %T %v", err, err)
		}
	}
	fbRes, err := Convert(unsupMD, DocOptions{FormulaFallback: true})
	if err != nil || fbRes.Stats.FormulaFallbacks != 1 || !strings.Contains(fbRes.Typst, typstStringPreserveLF(unsupMD)) {
		t.Fatalf("fallback must preserve complete original source: err=%v stats=%+v typst=%s", err, fbRes.Stats, fbRes.Typst)
	}
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		fbPDF := filepath.Join(t.TempDir(), "fallback.pdf")
		compileTypstMustPass(t, typstBin, fbRes.Typst, fbPDF)
		txt, err := pdftext.ExtractText(fbPDF)
		if err != nil {
			t.Fatalf("ExtractText fallback: %v", err)
		}
		if !strings.Contains(txt, unsupMD) {
			t.Fatalf("fallback PDF missing literal raw formula %q: got %q", unsupMD, txt)
		}
	}
}

func TestTableMergeAndFigureCaptionPDFRegression(t *testing.T) {
	tmpRoot := t.TempDir()
	imgPath := filepath.Join(tmpRoot, "panel.png")
	im := image.NewRGBA(image.Rect(0, 0, 800, 260))
	for y := 0; y < 260; y++ {
		for x := 0; x < 800; x++ {
			im.Set(x, y, color.RGBA{R: 40, G: 90, B: 87, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, im); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	rawHTML := strings.Repeat("普通正文占据首页面积以确保图片组接近页面底部，但普通文本自身允许自由分页而不被错误锁定。这是普通说明文字，用于测试分页边界。\n\n", 26) +
		"![panel](panel.png)\n\n" +
		"(a) SUBPANEL_KEEP_MARKER\n\n" +
		"图 1 图像与图注防跨页拆散验证\n\n" +
		`<table>
<caption>表 1 跨列跨行合并校验</caption>
<thead>
  <tr><th rowspan="2">Metric</th><th colspan="2">Model A</th></tr>
  <tr><th>Acc</th><th>F1</th></tr>
</thead>
<tbody>
  <tr><td>ResNet</td><td colspan="2">$E=mc^2$ <img src="panel.png"></td></tr>
</tbody>
</table>` + "\n\n" +
		`<table><tr><th>H1</th><th rowspan="2">H2</th></tr><tr><td colspan="2">OVERLAP_KEPT</td></tr></table>` + "\n\n" +
		"| P | Q |\n| --- | --- |\n| dup | dup |"

	normMD, _ := repair.NormalizeStructure(rawHTML)
	res, err := Convert(normMD, DocOptions{
		Render: render.Options{Title: "TableFigTest", NoCoverTitle: true},
		ResolveImage: func(string) (ImageResolved, error) {
			return ImageResolved{TypstPath: "panel.png"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if res.Stats.RawHTMLOmitted != 0 {
		t.Fatalf("unexpected RawHTMLOmitted=%d", res.Stats.RawHTMLOmitted)
	}
	if !strings.Contains(res.Typst, "table.cell(colspan: 2)") || !strings.Contains(res.Typst, "table.cell(rowspan: 2)") {
		t.Fatalf("Typst missing native merged cells:\n%s", res.Typst)
	}
	if strings.Count(res.Typst, "table.cell(") != 3 {
		t.Fatalf("expected exactly 3 merged cells (no fake merge on dup|dup table), got %d:\n%s", strings.Count(res.Typst, "table.cell("), res.Typst)
	}
	if res.Stats.InlineFormulas != 1 {
		t.Fatalf("merged formula duplicated: InlineFormulas=%d, want 1", res.Stats.InlineFormulas)
	}
	if len(res.Stats.Warnings) == 0 {
		t.Fatalf("expected explicit overlap warning in Typst stats")
	}

	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		typPath := filepath.Join(tmpRoot, "tblfig.typ")
		outPDF := filepath.Join(tmpRoot, "tblfig.pdf")
		if err := os.WriteFile(typPath, []byte(res.Typst), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(typstBin, "compile", "--root", tmpRoot, "--diagnostic-format", "short", typPath, outPDF)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
			t.Fatalf("typst compile failed (%v): %s", err, stderr.String())
		}
		pages, err := pdftext.ExtractPages(outPDF)
		if err != nil {
			t.Fatalf("ExtractPages: %v", err)
		}
		if len(pages) < 2 {
			t.Fatalf("expected multi-page document to test pagination boundary, got %d pages", len(pages))
		}
		subPage, figCapPage, tblCapPage, tblBodyPage := -1, -1, -1, -1
		for idx, ptxt := range pages {
			if strings.Contains(ptxt, "SUBPANEL_KEEP_MARKER") {
				subPage = idx
			}
			if strings.Contains(ptxt, "图 1 图像与图注防跨页拆散验证") {
				figCapPage = idx
			}
			if strings.Contains(ptxt, "表 1 跨列跨行合并校验") {
				tblCapPage = idx
			}
			if strings.Contains(ptxt, "ResNet") {
				tblBodyPage = idx
			}
		}
		if subPage < 0 || figCapPage != subPage {
			t.Errorf("subfigure label and figure caption split across pages: sub=%d cap=%d", subPage, figCapPage)
		}
		if tblCapPage < 0 || tblBodyPage != tblCapPage {
			t.Errorf("table caption and table body split across pages: cap=%d tbl=%d", tblCapPage, tblBodyPage)
		}
		fullTxt := strings.Join(pages, "\n")
		for _, want := range []string{"表 1 跨列跨行合并校验", "Metric", "Model A", "ResNet", "OVERLAP_KEPT"} {
			if !strings.Contains(fullTxt, want) {
				t.Errorf("PDF missing %q; text=%q", want, fullTxt)
			}
		}
		if strings.Count(fullTxt, "ResNet") != 1 || strings.Count(fullTxt, "OVERLAP_KEPT") != 1 {
			t.Errorf("cell duplicated or dropped in PDF:\n%s", fullTxt)
		}
	}
}
