package typstconv

import (
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

// Orthogonal axes: math structure, presentation and table geometry. The PDF
// harness uses the same cases; no input filenames or test markers in production.
var readabilityMath = []string{
	`\frac{1}{1+\sqrt{x^2+y^2}}`,
	`\int_0^\infty e^{-x^2}\,dx`,
	`\ce{CaCO3 -> CaO + CO2}`,
	`\alpha_{i,j}^{2}+\beta_{k}`,
	`\mathrm{DNA}_{n+1}`,
	`p<0.05`,
	`\sum_{i=1}^{n}(x_i-\bar{x})^2`,
	`\mathcal{O}(n\log n)`,
	`\begin{pmatrix}1 & 0 \\ 0 & 1\end{pmatrix}`,
	`\sigma=\frac{F}{A}`,
	`\prod_{t=1}^{T}(1+r_t)`,
	`1.25\times10^{-6}\,\mathrm{mg/L}`,
}

func readabilityInput(i, mode, layout int) string {
	body := readabilityMath[i]
	formula := []string{
		"$" + body + "$",
		"$$" + body + "$$",
		"$$" + body + `\tag{21}$$`,
		`$$\begin{align} a&=` + body + `\tag{31} \\ b&=2\tag{32}\end{align}$$`,
		"结果：$" + body + "$ (SI)",
	}[mode]
	if layout == 9 {
		return `<table><thead><tr><th rowspan="2">ID</th><th colspan="2">Measured value</th></tr><tr><th>观测值</th><th>单位</th></tr></thead><tbody><tr><td>REF</td><td colspan="2">` + formula + `</td></tr></tbody></table>` + "\n\nEND42\n"
	}
	cols := []int{2, 3, 4, 6, 7, 8, 10, 12, 16}[layout]
	pos := 1 + (i+mode)%(cols-1)
	h, d, v := make([]string, cols), make([]string, cols), make([]string, cols)
	for j := range h {
		h[j], d[j], v[j] = fmt.Sprintf("C%d", j), "---", fmt.Sprint(j)
	}
	h[0], v[0] = "ID", "REF"
	h[pos], v[pos] = "Value", formula
	if cols > 2 {
		j := 1 + pos%(cols-1)
		h[j], v[j] = "温度", "298 K"
	}
	if layout == 3 {
		h[0] = "Standard deviation"
		d[pos] = ":---:"
	}
	if layout == 4 {
		h[0] = "Pressure"
		d[pos] = "---:"
	}
	prefix := ""
	if layout == 2 {
		prefix = "> "
	}
	row := func(c []string) string { return prefix + "| " + strings.Join(c, " | ") + " |\n" }
	return row(h) + row(d) + row(v) + "\nEND42\n"
}

func TestTableReadabilityMatrix(t *testing.T) {
	stack := DefaultFontStack("songti", "", "")
	seen := make(map[string]bool)
	for i := range readabilityMath {
		for m := range 5 {
			for l := range 10 {
				input := readabilityInput(i, m, l)
				if seen[input] {
					t.Fatal("duplicate input")
				}
				seen[input] = true
				md, stats := repair.NormalizeStructure(input)
				html, hs := render.BuildWithStats(md, render.Options{})
				res, err := Convert(md, DocOptions{PreferReadableTables: true, FontStack: stack})
				if err != nil || stats.BlockingError() != nil || res.Stats.Tables != 1 || res.Stats.TableMath != 1 || res.Stats.FormulaErrors != 0 || hs.RawHTMLOmitted != 0 || res.Stats.SpanCheckTotal != res.Stats.SpanCheckAccounted || hs.Scientific != res.Stats.Scientific ||
					strings.Count(html, "<table>") != 1 || strings.Count(html, "data-tex=") != 1 || !strings.Contains(res.Typst, "#fitcellmath(") || !strings.Contains(res.Typst, "END42") || !strings.Contains(html, "END42") {
					t.Fatalf("case %d/%d/%d: err=%v tables=%d formula=%d errors=%d html=%s", i, m, l, err, res.Stats.Tables, res.Stats.TableMath, res.Stats.FormulaErrors, html)
				}
				if l == 9 && (!strings.Contains(html, `colspan="2"`) || !strings.Contains(res.Typst, "colspan: 2")) {
					t.Fatalf("lost span: %d/%d", i, m)
				}
				if l == 2 && (strings.Contains(res.Typst, ", goal: 0.72") || strings.Contains(res.Typst, ", goal: 0.95")) {
					t.Fatal("soft page requested inside quote")
				}
			}
		}
	}
	if len(seen) != 600 {
		t.Fatal(len(seen))
	}
	t.Logf("%d distinct table cases", len(seen))
}

func TestTableMathSamplingRetainsKinds(t *testing.T) {
	prose := strings.Repeat("very long prose ", 25)
	rows := [][]typstCellData{
		{{body: "Temperature", sampleBody: "Temperature", plainWidth: len("Temperature")}},
		{{body: prose, sampleBody: prose, plainWidth: len(prose)}},
		{{body: "298 K", sampleBody: "298 K", plainWidth: len("298 K")}},
		{{body: "#fitcellmath($x$, cellw(0))", sampleBody: "$x$", hasMath: true, plainWidth: 1}},
		{{body: "#fitcellmath($y$, cellw(0))", sampleBody: "$y$", hasMath: true, plainWidth: 1}},
	}
	covered, anchors := buildTypstSpanLookup(len(rows), 1, nil)
	samples := buildTypstTableSamples(1, rows, 1, anchors, covered)
	if len(samples) != 5 {
		t.Fatalf("evicted samples %+v", samples)
	}
}
