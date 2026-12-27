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

// 纸面常量（pt）：A4 与打印边距 0.70 in；Chromium 成品为 8.27×11.69 in（594.96×841.92）。
const (
	a4Wide, a4Tall = 595.28, 841.89
	a4Tolerance    = 1.0
	printMargin    = 0.70 * 72
)

// landscapeMarkdown 是一张表内公式过宽的表；wrap 决定表格所在的容器（空串为顶层）。
func landscapeMarkdown(wrap string, heading bool) string {
	formula := "$$\\begin{align} z&=" + strings.Repeat("x+", 37) + "x\\tag{71} \\\\ u&=" + strings.Repeat("x+", 37) + "x\\tag{72} \\end{align}$$"
	var b strings.Builder
	b.WriteString("Before table\n\n")
	var lines []string
	if heading {
		lines = append(lines, "## Wide table section", "", "Table 4. Wide formula comparison", "")
	}
	lines = append(lines, "| Group | Measured | Trace |", "| --- | --- | --- |", "| A | "+formula+" | RIGHT71 |")
	for i, line := range lines {
		if line == "" {
			b.WriteString("\n")
			continue
		}
		prefix := wrap
		if wrap == "   " && i == 0 {
			prefix = "1. " // 列表变体：首行是列表项标记，其余行按三个空格缩进
		}
		b.WriteString(prefix + line + "\n")
	}
	b.WriteString("\nAfter table END42\n")
	return b.String()
}

// 横页只认最终成品：命名页必须印出真实的横向纸面，前后页回到纵向；
// 宽表落在页边距之内且左右对称，不因引用块、列表等容器的缩进被裁掉边框或首列。
func TestLandscapeTableKeepsRealPaperSizeAndMargins(t *testing.T) {
	requireWebView2(t)
	for _, engine := range []string{EngineWebView2, EngineLegacy} {
		for _, tc := range []struct{ name, wrap string }{
			{"top-level", ""},
			{"blockquote", "> "},
			{"list", "   "},
		} {
			t.Run(engine+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				md := filepath.Join(dir, "wide.md")
				if err := os.WriteFile(md, []byte(landscapeMarkdown(tc.wrap, tc.wrap != "")), 0600); err != nil {
					t.Fatal(err)
				}
				out := filepath.Join(dir, "wide.pdf")
				report, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{Engine: engine, Render: render.Options{}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				landscapeInfo := 0
				for _, d := range report.Diagnostics {
					if d.Code == "table_landscape" && d.Severity == "info" {
						landscapeInfo = d.Count
					}
				}
				if !report.FormulaErrorsKnown || report.FormulaErrors != 0 || landscapeInfo != 1 {
					t.Fatalf("横页诊断缺失: %+v", report)
				}
				pages, err := pdftext.InspectGeometry(out)
				if err != nil {
					t.Fatal(err)
				}
				if len(pages) != 3 {
					t.Fatalf("应为纵—横—纵三页，实际 %d 页", len(pages))
				}
				for i, p := range pages {
					landscape := p.Width > p.Height
					if landscape != (i == 1) || p.Rotation != 0 {
						t.Fatalf("第 %d 页方向或旋转不符: %.2f×%.2f rot=%d", i+1, p.Width, p.Height, p.Rotation)
					}
					wantW, wantH := a4Wide, a4Tall
					if landscape {
						wantW, wantH = a4Tall, a4Wide
					}
					if math.Abs(float64(p.Width)-wantW) > a4Tolerance || math.Abs(float64(p.Height)-wantH) > a4Tolerance {
						t.Fatalf("第 %d 页不是 A4: %.2f×%.2f", i+1, p.Width, p.Height)
					}
				}
				wide := pages[1]
				if len(wide.Fills) == 0 {
					t.Fatal("横页上没有读到表格图形")
				}
				minX, maxX := wide.Fills[0].Left, wide.Fills[0].Right
				for _, r := range wide.Fills[1:] {
					if r.Left < minX {
						minX = r.Left
					}
					if r.Right > maxX {
						maxX = r.Right
					}
				}
				leftGap, rightGap := float64(minX)-printMargin, float64(wide.Width)-printMargin-float64(maxX)
				if leftGap < -0.5 || rightGap < -0.5 {
					t.Fatalf("宽表压到页边距之外: 左 %.2f pt，右 %.2f pt", leftGap, rightGap)
				}
				if math.Abs(leftGap-rightGap) > 1.5 {
					t.Fatalf("宽表没有在纸面内左右对称: 左 %.2f pt，右 %.2f pt", leftGap, rightGap)
				}
				text, err := pdftext.ExtractText(out)
				if err != nil || !strings.Contains(text, "RIGHT71") || !strings.Contains(text, "END42") {
					t.Fatalf("横页成品内容缺失: %v", err)
				}
			})
		}
	}
}
