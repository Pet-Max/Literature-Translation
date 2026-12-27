package render

import (
	"context"
	"strings"
	"testing"

	extast "github.com/yuin/goldmark/extension/ast"

	"literature-translation/internal/repair"
)

func TestHTMLTableNativeMergedCellsAndNoFakeMerge(t *testing.T) {
	rawHTML := `<table>
<caption>Table 1. Quantitative Comparison</caption>
<thead>
  <tr><th rowspan="2">Metric</th><th colspan="2">Model Group</th></tr>
  <tr><th>Acc</th><th>Loss</th></tr>
</thead>
<tbody>
  <tr><td>Ours</td><td colspan="2">$E=mc^2$ <img src="images/chart.png"></td></tr>
</tbody>
</table>`

	norm, st := repair.NormalizeStructure(rawHTML)
	if st.Tables != 1 {
		t.Fatalf("expected Tables=1, got %+v", st)
	}
	if strings.Count(norm, "$E=mc^2$") != 1 || strings.Count(norm, "images/chart.png") != 1 {
		t.Fatalf("merged formula/image duplicated during NormalizeStructure:\n%s", norm)
	}

	doc := Parse(norm, Options{NoCoverTitle: true})
	if len(doc.TableAudit.Warnings) > 0 || doc.TableAudit.Incomplete {
		t.Fatalf("unexpected table warnings: %+v", doc.TableAudit)
	}
	out, stats := BuildWithStats(norm, Options{NoCoverTitle: true})
	if stats.RawHTMLOmitted != 0 {
		t.Fatalf("internal lit-table metadata must not count as RawHTMLOmitted: %d", stats.RawHTMLOmitted)
	}
	for _, want := range []string{
		`<p class="lit-keep-next">Table 1. Quantitative Comparison</p>`,
		`<th rowspan="2">Metric</th>`,
		`<th colspan="2">Model Group</th>`,
		`<th>Acc</th>`,
		`<th>Loss</th>`,
		`<tbody>`,
		`data-tex="E=mc^2"`,
		`<td colspan="2"><span class="ktx" data-tex="E=mc^2"></span> <img src="images/chart.png" alt=""></td>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, `data-tex="E=mc^2"`) != 1 || strings.Count(out, `images/chart.png`) != 1 {
		t.Fatalf("merged HTML duplicated formula/image:\n%s", out)
	}
	if strings.Contains(out, "lit-table:") {
		t.Fatalf("metadata comment leaked into HTML:\n%s", out)
	}

	// Plain GFM table with repeated values or blank cells must NEVER invent merges.
	plainMD := "| ColA | ColB | ColC |\n| --- | --- | --- |\n| same | same |  |\n| 0 | 0 | 1 |"
	plainDoc := Parse(plainMD, Options{})
	var tblCount int
	for n := plainDoc.Tree().FirstChild(); n != nil; n = n.NextSibling() {
		if tbl, ok := n.(*extast.Table); ok {
			tblCount++
			if plainDoc.TablePlan(tbl) != nil {
				t.Fatalf("plain GFM table must never fabricate TablePlan")
			}
		}
	}
	if tblCount != 1 {
		t.Fatalf("expected 1 table, got %d", tblCount)
	}
	plainHTML, _ := BuildWithStats(plainMD, Options{NoCoverTitle: true})
	if strings.Contains(plainHTML, "colspan") || strings.Contains(plainHTML, "rowspan") {
		t.Fatalf("fabricated merge attributes on plain table:\n%s", plainHTML)
	}
}

func TestHTMLTableRejectsStaleSpansAndWarnsOnOverlapNestedBudget(t *testing.T) {
	// 1. User edited covered cell to non-empty after NormalizeStructure -> refuse merge, warn, keep content.
	baseHTML := `<table><tr><th>Model</th><th>Val</th></tr><tr><td rowspan="2">A</td><td>1</td></tr><tr><td>2</td></tr></table>`
	norm, _ := repair.NormalizeStructure(baseHTML)
	edited := strings.Replace(norm, "|  | 2 |", "| USER_VAL | 2 |", 1)
	if edited == norm {
		t.Fatalf("setup failed: %s", norm)
	}
	doc := Parse(edited, Options{NoCoverTitle: true})
	if len(doc.TableAudit.Warnings) == 0 {
		t.Fatalf("expected warning when covered cell became non-empty")
	}
	out, _ := BuildWithStats(edited, Options{NoCoverTitle: true})
	if strings.Contains(out, "rowspan") || !strings.Contains(out, "USER_VAL") {
		t.Fatalf("stale span must fall back safely preserving USER_VAL:\n%s", out)
	}

	// 2. Overlap / nested / budget overflow all emit explicit warnings and keep all cell data without raw HTML omission.
	cases := []struct {
		name string
		html string
		want []string
	}{
		{
			name: "overlap",
			html: `<table><tr><th>H1</th><th rowspan="2">H2</th></tr><tr><td colspan="2">KEEP_OVERLAP</td></tr></table>`,
			want: []string{"H1", "H2", "KEEP_OVERLAP"},
		},
		{
			name: "nested",
			html: `<table><tr><th>Outer</th><th>Right</th></tr><tr><td>P<table><tr><td>INNER_A</td><td>INNER_B</td></tr></table></td><td>TAIL_C</td></tr></table>`,
			want: []string{"Outer", "INNER_A", "INNER_B", "TAIL_C"},
		},
		{
			name: "budget_invalid_span",
			html: `<table><tr><td colspan="999">HUGE_SPAN_KEEP</td></tr><tr><td>ROW_2</td></tr></table>`,
			want: []string{"HUGE_SPAN_KEEP", "ROW_2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			md, _ := repair.NormalizeStructure(tc.html)
			plan, err := BuildPrintPlan(context.Background(), md, Options{NoCoverTitle: true}, DefaultPrintLimits())
			if err != nil {
				t.Fatalf("BuildPrintPlan failed: %v", err)
			}
			if plan.Stats.RawHTMLOmitted != 0 {
				t.Fatalf("unexpected RawHTMLOmitted=%d", plan.Stats.RawHTMLOmitted)
			}
			if len(plan.Warnings) == 0 {
				t.Fatalf("expected explicit table warning for %s", tc.name)
			}
			joined := plan.Parts[0].HTML
			if strings.Contains(joined, "colspan") || strings.Contains(joined, "rowspan") {
				t.Fatalf("%s must not fake native merge:\n%s", tc.name, joined)
			}
			for _, w := range tc.want {
				if !strings.Contains(joined, w) {
					t.Errorf("%s dropped content %q:\n%s", tc.name, w, joined)
				}
			}
		})
	}
}

func TestFigureSubfigureAndTableCaptionAntiSplitBoundaries(t *testing.T) {
	md := strings.Repeat("普通正文段落，用于验证不会错误吸纳普通文本。\n\n", 10) +
		"Figure shows a conceptual comparison without an adjacent image.\n\n" +
		"![sub-a](a.png)\n\n" +
		"(a) First view\n\n" +
		"![sub-b](b.png)\n\n" +
		"(b) Second view\n\n" +
		"Fig. 1 Multi-subfigure group caption.\n\n" +
		"普通结尾段落。\n\n" +
		"表 2 关键指标统计\n\n" +
		"| Metric | Value |\n| --- | --- |\n| Precision | 0.98 |\n"

	doc := Parse(md, Options{NoCoverTitle: true})
	var keptPlain []string
	for n := doc.Tree().FirstChild(); n != nil; n = n.NextSibling() {
		if doc.KeepWithNext(n) {
			keptPlain = append(keptPlain, doc.nodePlainText(n))
		}
	}
	// Expect [imgA (empty plain), "(a) First view", imgB (empty plain), "(b) Second view", "表 2 关键指标统计"].
	if len(keptPlain) != 5 {
		t.Fatalf("unexpected keepWithNext node count=%d: %#v", len(keptPlain), keptPlain)
	}
	if keptPlain[1] != "(a) First view" || keptPlain[3] != "(b) Second view" || keptPlain[4] != "表 2 关键指标统计" {
		t.Fatalf("unexpected keepWithNext targets: %#v", keptPlain)
	}

	// Verify prose paragraph "Figure shows a conceptual comparison..." did NOT receive lit-keep-next.
	htmlOut, _ := BuildWithStats(md, Options{NoCoverTitle: true})
	if strings.Contains(htmlOut, `<p class="lit-keep-next">Figure shows`) || strings.Contains(htmlOut, `<p class="lit-keep-next">普通`) {
		t.Fatalf("ordinary prose falsely marked lit-keep-next:\n%s", htmlOut)
	}

	// Verify PrintPlan keeps the entire multi-subfigure + caption group in one part under tight budget.
	plan, err := BuildPrintPlan(context.Background(), md, Options{NoCoverTitle: true}, PrintLimits{TargetBytes: 300, MaxBlockBytes: 4096, MaxParts: 64})
	if err != nil {
		t.Fatalf("BuildPrintPlan failed: %v", err)
	}
	foundSubgroup := false
	for _, part := range plan.Parts {
		hasA := strings.Contains(part.HTML, "a.png")
		hasB := strings.Contains(part.HTML, "b.png")
		hasCap := strings.Contains(part.HTML, "Fig. 1 Multi-subfigure group caption.")
		if hasA || hasB || hasCap {
			if !(hasA && hasB && hasCap) {
				t.Fatalf("PrintPlan split subfigure group across chunks:\n%s", part.HTML)
			}
			foundSubgroup = true
		}
		if strings.Contains(part.HTML, "表 2 关键指标统计") != strings.Contains(part.HTML, "Precision") {
			t.Fatalf("PrintPlan split table caption from table:\n%s", part.HTML)
		}
	}
	if !foundSubgroup {
		t.Fatal("missing multi-subfigure group in PrintPlan parts")
	}
}
