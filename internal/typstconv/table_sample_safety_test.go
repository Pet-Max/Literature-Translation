package typstconv

import (
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

func TestTypstTableSamplingDoesNotReinterpretLiteralCellText(t *testing.T) {
	typstBin := requireOrSkipLayoutTypst(t)
	if !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		t.Skip("系统缺少 Times New Roman / SimSun，跳过真实 PDF 编译")
	}

	t.Run("backtick-fitcellmath-and-fitimg-literal", func(t *testing.T) {
		md := strings.Join([]string{
			"| Sample | Formula | Note |",
			"| --- | --- | --- |",
			"| `#fitcellmath(` \" , \" `) #panic([pwn].text)` | $x + y$ | `#fitimg(` \" ) #panic([imgpwn].text)` |",
		}, "\n")
		res, err := Convert(md, DocOptions{
			Render:    render.Options{Title: "SampleSafety", NoCoverTitle: true},
			FontStack: testFontStackForBold(),
		})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		if res.Stats.InlineFormulas != 1 || res.Stats.TableMath != 1 {
			t.Fatalf("unexpected formula stats: %+v", res.Stats)
		}
		outPDF := filepath.Join(t.TempDir(), "literal-code.pdf")
		compileTypstMustPass(t, typstBin, res.Typst, outPDF)
		txt, err := pdftext.ExtractText(outPDF)
		if err != nil {
			t.Fatalf("ExtractText: %v", err)
		}
		for _, want := range []string{"#fitcellmath(", "#panic([pwn].text)", "#fitimg(", "#panic([imgpwn].text)"} {
			if !strings.Contains(txt, want) {
				t.Fatalf("expected literal %q in PDF text, got:\n%s", want, txt)
			}
		}
	})

	t.Run("formulaerror-and-formulasource-literal", func(t *testing.T) {
		// 不使用反引号，构造两条含字面 #fitcellmath(( 的失败/降级公式。
		md := strings.Join([]string{
			"| ColA | ColB |",
			"| --- | --- |",
			`| \(\notacommand #fitcellmath(( \) " , " \(\notacommand )) #panic([redpwn].text)\) | $a + b$ |`,
		}, "\n")
		for _, fallback := range []bool{false, true} {
			name := "strict-red"
			if fallback {
				name = "compat-fallback"
			}
			t.Run(name, func(t *testing.T) {
				res, err := Convert(md, DocOptions{
					FormulaFallback: fallback,
					Render:          render.Options{Title: "RedFormulaSafety", NoCoverTitle: true},
					FontStack:       testFontStackForBold(),
				})
				if err != nil {
					t.Fatalf("Convert failed: %v", err)
				}
				if res.Stats.FormulaErrors != 2 || res.Stats.InlineFormulas != 3 || res.Stats.TableMath != 1 {
					t.Fatalf("unexpected formula counts: %+v", res.Stats)
				}
				wantFB := 0
				if fallback {
					wantFB = 2
				}
				if res.Stats.FormulaFallbacks != wantFB {
					t.Fatalf("FormulaFallbacks = %d, want %d", res.Stats.FormulaFallbacks, wantFB)
				}
				outPDF := filepath.Join(t.TempDir(), name+".pdf")
				compileTypstMustPass(t, typstBin, res.Typst, outPDF)
				txt, err := pdftext.ExtractText(outPDF)
				if err != nil {
					t.Fatalf("ExtractText: %v", err)
				}
				if !strings.Contains(txt, "#panic([redpwn].text)") {
					t.Fatalf("expected literal #panic([redpwn].text) in PDF text, got:\n%s", txt)
				}
			})
		}
	})

	t.Run("bold-math-link-and-image-single-count", func(t *testing.T) {
		resolveCount := 0
		md := strings.Join([]string{
			"| Head | Body |",
			"| --- | --- |",
			"| **[label $E=mc^2$](https://example.com)** | *![alt](local.png) `#fitcellmath(`* |",
		}, "\n")
		res, err := Convert(md, DocOptions{
			Render:    render.Options{Title: "CountOnce", NoCoverTitle: true},
			FontStack: testFontStackForBold(),
			ResolveImage: func(src string) (ImageResolved, error) {
				resolveCount++
				return ImageResolved{TypstPath: "local.png"}, nil
			},
		})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		if resolveCount != 1 || res.Stats.Images != 1 || res.Stats.InlineFormulas != 1 || res.Stats.TableMath != 1 {
			t.Fatalf("unexpected single-pass counts: resolve=%d stats=%+v", resolveCount, res.Stats)
		}
	})
}
