//go:build windows && amd64

package export

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

func TestLandscapeTableOuterColumnInlineMathAndTwoColumn(t *testing.T) {
	requireWebView2(t)
	wideDisplay := "$$\\begin{align} z&=" + strings.Repeat("x+", 37) + "x\\tag{81} \\\\ u&=" + strings.Repeat("x+", 37) + "x\\tag{82} \\end{align}$$"
	outerInline := "$\\alpha_1 + \\beta_2 + \\gamma_3 + \\delta_4$"

	makeDoc := func(wrap string, extraWide string) string {
		lines := []string{
			"| Group | WideFormula | OuterMath | Trace |",
			"| --- | --- | --- | --- |",
			"| A | " + wideDisplay + " | " + outerInline + " | " + extraWide + "RIGHT81 |",
		}
		var b strings.Builder
		b.WriteString("Before table.\n\n")
		for _, ln := range lines {
			b.WriteString(wrap + ln + "\n")
		}
		b.WriteString("\nAfter table END81.\n")
		return b.String()
	}

	for _, engine := range []string{EngineWebView2, EngineLegacy} {
		for _, tc := range []struct {
			name      string
			wrap      string
			twoColumn bool
		}{
			{"single-top", "", false},
			{"twocol-top", "", true},
			{"twocol-blockquote", "> ", true},
		} {
			t.Run(engine+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				md := filepath.Join(dir, "wide_outer.md")
				if err := os.WriteFile(md, []byte(makeDoc(tc.wrap, "")), 0o600); err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(dir, "wide_outer.pdf")
				rep, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{
					Engine: engine,
					Render: render.Options{TwoColumn: tc.twoColumn},
				}, nil)
				if err != nil {
					t.Fatalf("outer-column inline math in landscape table should pass, got err: %v report=%+v", err, rep)
				}
				land := 0
				for _, d := range rep.Diagnostics {
					if d.Code == "table_landscape" && d.Severity == "info" {
						land = d.Count
					}
				}
				if land != 1 || !rep.FormulaErrorsKnown || rep.FormulaErrors != 0 {
					t.Fatalf("unexpected report metrics: %+v", rep)
				}
				pages, err := pdftext.InspectGeometry(out)
				if err != nil {
					t.Fatal(err)
				}
				texts, err := pdftext.ExtractPages(out)
				if err != nil {
					t.Fatal(err)
				}
				if len(pages) != 3 || pages[1].Width <= pages[1].Height || math.Abs(float64(pages[1].Width)-a4Tall) > a4Tolerance {
					t.Fatalf("expected 3-page landscape middle sheet, got %+v\npageTexts=%q", pages, texts)
				}
			})
		}

		t.Run(engine+"/physical-landscape-overflow-still-blocked", func(t *testing.T) {
			dir := t.TempDir()
			md := filepath.Join(dir, "wide_overflow.md")
			hugeUnbreakable := "$\\text{" + strings.Repeat("M", 220) + "}$"
			doc := "Before.\n\n| Group | WideFormula | HugeOuter |\n| --- | --- | --- |\n| A | " + wideDisplay + " | " + hugeUnbreakable + " |\n\nAfter.\n"
			if err := os.WriteFile(md, []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "wide_overflow.pdf")
			_, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{Engine: engine}, nil)
			if err == nil {
				t.Fatal("expected unbreakable landscape overflow to be blocked by layout_overflow")
			}
		})
	}
}
