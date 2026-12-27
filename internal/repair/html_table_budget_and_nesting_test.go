package repair

import (
	"runtime"
	"strings"
	"testing"
)

func TestBatchAP05ResourceBudgetAndSparseAllocation(t *testing.T) {
	// 1. 256 列首行配 7812 个单格行（理论格数 2,000,128）：不得补满 200 万格、6 MB 输出或百兆瞬时分配。
	sparseHTML := "<table><tr>" + strings.Repeat("<td>k</td>", 256) + "</tr>" +
		strings.Repeat("<tr><td>n</td></tr>", 7812) + "</table>"

	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	norm, st := NormalizeStructure(sparseHTML)
	runtime.ReadMemStats(&mAfter)

	allocDelta := mAfter.TotalAlloc - mBefore.TotalAlloc
	if allocDelta > 64<<20 {
		t.Fatalf("sparse HTML table caused excessive transient allocation: %d bytes (norm len=%d)", allocDelta, len(norm))
	}
	if len(norm) > len(sparseHTML)*2 {
		t.Fatalf("sparse HTML table output bloated from %d to %d bytes", len(sparseHTML), len(norm))
	}
	if pipeCells := strings.Count(norm, "|"); pipeCells > 40000 {
		t.Fatalf("sparse HTML table padded empty pipe cells: count=%d", pipeCells)
	}
	if !strings.Contains(norm, "k") || !strings.Contains(norm, "n") || !strings.Contains(norm, "w=") {
		t.Fatalf("sparse HTML missing content or warning metadata (details=%v)", st.Details)
	}

	// 2. 多表累计预算与深层嵌套限制
	var multi strings.Builder
	for i := 0; i < 6; i++ {
		multi.WriteString("<table><tr>")
		multi.WriteString(strings.Repeat("<td>h</td>", 40))
		multi.WriteString("</tr>")
		for r := 0; r < 600; r++ {
			multi.WriteString("<tr><td>v</td></tr>")
		}
		multi.WriteString("</table>\n\n")
	}
	multiNorm, _ := NormalizeStructure(multi.String())
	if len(multiNorm) > 1<<20 {
		t.Fatalf("cumulative sparse tables bloated output to %d bytes", len(multiNorm))
	}
	if !strings.Contains(multiNorm, "w=") {
		t.Fatalf("expected cumulative/sparse warning metadata in multi-table output")
	}

	// 3. 深层嵌套子表受深度上限拦截且不溢出/丢正文
	var deepOpen, deepClose strings.Builder
	for i := 0; i < 20; i++ {
		deepOpen.WriteString("<table><tr><td>")
		deepClose.WriteString("</td></tr></table>")
	}
	deepHTML := deepOpen.String() + "DEEP_LEAF" + deepClose.String()
	deepNorm, _ := NormalizeStructure(deepHTML)
	if !strings.Contains(deepNorm, "DEEP_LEAF") || !strings.Contains(deepNorm, "w=") {
		t.Fatalf("deep nested table lost content or warning: %q", deepNorm)
	}
}

func TestBatchAP01EmptyRowAndRowGroupAndHeadless(t *testing.T) {
	// 1. 无 <thead> 纯 <td> 首行含 rowspan=2：h 必须为 0 且保留合并。
	noHead := `<table><tr><td rowspan="2">S1</td><td>T0</td></tr><tr><td>T1</td></tr></table>`
	noHeadOut, _ := NormalizeStructure(noHead)
	if !strings.Contains(noHeadOut, "<!-- lit-table: v1 h=0 r=2 c=2 m=0,0:2,1 -->") {
		t.Fatalf("unexpected headless rowspan metadata:\n%s", noHeadOut)
	}

	// 2. 两个 rowspan=2 中间夹全覆盖空 <tr></tr>：必须保留 3x2 网格，N0/N1 在第 2 行，不可错位成 2x4。
	emptyTR := `<table><tr><td rowspan="2">S1</td><td rowspan="2">S2</td></tr><tr></tr><tr><td>N0</td><td>N1</td></tr></table>`
	emptyOut, _ := NormalizeStructure(emptyTR)
	if !strings.Contains(emptyOut, "<!-- lit-table: v1 h=0 r=3 c=2 m=0,0:2,1;0,1:2,1 -->") {
		t.Fatalf("empty <tr> covered by rowspan miscounted rows/cols:\n%s", emptyOut)
	}
	if !strings.Contains(emptyOut, "| N0 | N1 |") {
		t.Fatalf("N0/N1 missing from row 2:\n%s", emptyOut)
	}

	// 3. 禁止跨 rowgroup（<tbody> 到 <tfoot>）的 rowspan 合并。
	crossGroup := `<table><tbody><tr><td rowspan="2">A</td><td>B</td></tr></tbody><tfoot><tr><td>C</td></tr></tfoot></table>`
	crossOut, _ := NormalizeStructure(crossGroup)
	if !strings.Contains(crossOut, "m=-") || !strings.Contains(crossOut, "w=") || !strings.Contains(crossOut, "A") || !strings.Contains(crossOut, "C") {
		t.Fatalf("cross-rowgroup span must refuse merge with warning:\n%s", crossOut)
	}

	// 4. 越界 rowspan（超出总行数）禁止伪造合并并给出告警。
	oobSpan := `<table><tr><td rowspan="5">A</td><td>B</td></tr><tr><td>C</td></tr></table>`
	oobOut, _ := NormalizeStructure(oobSpan)
	if !strings.Contains(oobOut, "m=-") || !strings.Contains(oobOut, "w=") || !strings.Contains(oobOut, "A") || !strings.Contains(oobOut, "C") {
		t.Fatalf("out-of-bounds rowspan must refuse merge with warning:\n%s", oobOut)
	}
}

func TestBatchAP04MetadataBoundaryNoSwallow(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "adjacent_prose_math",
			in:   `<table><tr><td colspan="2">S1</td></tr><tr><td>T0</td><td>T1</td></tr></table>Conclusion: $p=0.05$.`,
			want: []string{"Conclusion: $p=0.05$.", "| S1 |  |"},
		},
		{
			name: "adjacent_table",
			in:   `<table><tr><td colspan="2">S1</td></tr><tr><td>T0</td><td>T1</td></tr></table><table><tr><td>S2</td><td>T2</td></tr><tr><td>42</td><td>89</td></tr></table>`,
			want: []string{"| S1 |  |", "| S2 | T2 |", "| 42 | 89 |"},
		},
		{
			name: "adjacent_chinese_and_list",
			in:   `<table><tr><td>A</td></tr></table>结论：$x=1$。` + "\n- 列表项",
			want: []string{"结论：$x=1$。", "- 列表项"},
		},
		{
			name: "comparison_with_apostrophe_in_cell",
			in:   `<table><tr><th>Metric</th><th>P</th></tr><tr><td>Student's t</td><td>p < 0.05, Student's t</td></tr></table>`,
			want: []string{"| Metric | P |", "Student's t", `p \< 0.05`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := NormalizeStructure(tc.in)
			if strings.Contains(out, "<table") || strings.Contains(out, "</table>") {
				t.Fatalf("raw table remained:\n%s", out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Fatalf("missing %q in:\n%s", w, out)
				}
			}
			if strings.Contains(out, "-->Conclusion") || strings.Contains(out, "-->|") || strings.Contains(out, "-->结论") {
				t.Fatalf("metadata comment fused with trailing block:\n%s", out)
			}
			out2, _ := NormalizeStructure(out)
			if out2 != out {
				t.Fatalf("not idempotent on second NormalizeStructure:\nfirst:\n%s\nsecond:\n%s", out, out2)
			}
		})
	}
}

func TestBatchAP11FakeHeaderDistinction(t *testing.T) {
	// 1. 56 行纯 <td> <tbody> 表不得标记 h=1
	var b strings.Builder
	b.WriteString("<table><tbody>")
	for i := 1; i <= 56; i++ {
		b.WriteString("<tr><td>DATA001</td><td>val</td></tr>")
	}
	b.WriteString("</tbody></table>")
	headlessOut, _ := NormalizeStructure(b.String())
	if !strings.Contains(headlessOut, "<!-- lit-table: v1 h=0 ") {
		t.Fatalf("56-row <tbody> table falsely marked with repeating header:\n%s", headlessOut)
	}

	// 2. 只有行表头（每行首格是 <th> 但整行不全是 <th>）不得标成可重复列表头
	rowHdr := `<table><tr><th>Row1</th><td>10</td></tr><tr><th>Row2</th><td>20</td></tr></table>`
	rowHdrOut, _ := NormalizeStructure(rowHdr)
	if !strings.Contains(rowHdrOut, "<!-- lit-table: v1 h=0 ") {
		t.Fatalf("row-header-only table falsely marked as repeating column header:\n%s", rowHdrOut)
	}

	// 3. 标准 <thead> 多级表头与无 <thead> 但首行全 <th> 的列头仍正确标为列头
	multiThead := `<table><thead><tr><th rowspan="2">Metric</th><th colspan="2">Group</th></tr><tr><th>A</th><th>B</th></tr></thead><tbody><tr><td>x</td><td>1</td><td>2</td></tr></tbody></table>`
	multiOut, _ := NormalizeStructure(multiThead)
	if !strings.Contains(multiOut, "h=2 ") {
		t.Fatalf("real multi-row <thead> lost h=2:\n%s", multiOut)
	}
	thRow := `<table><tr><th>Metric</th><th>Score</th></tr><tr><td>A</td><td>1</td></tr></table>`
	thOut, _ := NormalizeStructure(thRow)
	if strings.Contains(thOut, "h=0") {
		t.Fatalf("explicit all-<th> column header row lost h=1:\n%s", thOut)
	}
}

func TestBatchAP17NestedTableNoDoubleEscape(t *testing.T) {
	in1 := `<table><tr><td>R<table><tr><td>1|2</td><td>&amp;lt;</td></tr></table>REPEAT</td><td>Q</td></tr></table>`
	out1, _ := NormalizeStructure(in1)
	if strings.Contains(out1, `\\\|`) || strings.Contains(out1, `\\\<`) {
		t.Fatalf("nested table double-escaped pipes/entities:\n%s", out1)
	}
	if !strings.Contains(out1, `1\|2`) || !strings.Contains(out1, `\&lt;`) {
		t.Fatalf("nested table failed single-level literal preservation:\n%s", out1)
	}
	out2, _ := NormalizeStructure(out1)
	if out2 != out1 {
		t.Fatalf("nested table not idempotent:\n%s\nvs\n%s", out1, out2)
	}

	in2 := `<table><tr><td>X<table><tr><td><eq>\alpha</eq> <img src="cell.png"> M&amp;amp; 2|3</td></tr></table>TAIL</td></tr></table>`
	out2a, _ := NormalizeStructure(in2)
	if strings.Contains(out2a, `\\\|`) || strings.Contains(out2a, `\\\&`) {
		t.Fatalf("nested table with mixed math/img/entity double-escaped:\n%s", out2a)
	}
	for _, want := range []string{`$\alpha$`, `![](cell.png)`, `M\&amp;`, `2\|3`, "X", "TAIL"} {
		if !strings.Contains(out2a, want) {
			t.Fatalf("nested table missing %q:\n%s", want, out2a)
		}
	}
}
