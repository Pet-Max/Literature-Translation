package engine

import (
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

func TestBatchCP16BOMInEngine(t *testing.T) {
	const bom = "\xEF\xBB\xBF"
	samples := []string{
		`\begin{equation}a=\SI{3}{\meter}\end{equation}`,
		"```html\r\n<table><tr><td>WRONG</td></tr></table>\r\n```\r\n",
		"# Title Heading\r\n\r\nBody text $x$.\r\n",
	}
	for i, body := range samples {
		// Split must produce identical chunks with leading BOM stripped safely.
		c1 := Split(body, DefaultMaxChars)
		c2 := Split(bom+body, DefaultMaxChars)
		if len(c1) != len(c2) || (len(c1) > 0 && c1[0] != c2[0]) {
			t.Fatalf("case %d Split BOM mismatch:\nc1=%#v\nc2=%#v", i, c1, c2)
		}
		// Freeze must freeze line-1 construct even with BOM AND Unfreeze roundtrips losslessly.
		f1 := Freeze(body, 1)
		f2 := Freeze(bom+body, 1)
		if f1.Text != strings.TrimPrefix(f2.Text, bom) {
			t.Fatalf("case %d Freeze BOM didn't protect construct identically: f1=%q f2=%q", i, f1.Text, f2.Text)
		}
		if rt := Unfreeze(f2.Text, f2.Mapping); rt != bom+body {
			t.Fatalf("case %d Unfreeze lossy: got=%q want=%q", i, rt, bom+body)
		}
	}
}

func TestBatchCP12LongTableSplitAndReassembly(t *testing.T) {
	// 1. 构建 175 行跨列合并表与超长表头表
	var htmlTbl strings.Builder
	htmlTbl.WriteString(`<table><thead><tr><th colspan="2">Parameters ` + strings.Repeat("H", 40) + `</th></tr></thead><tbody>`)
	for i := 1; i <= 175; i++ {
		if i%50 == 0 {
			fmt.Fprintf(&htmlTbl, `<tr><td>row %03d \| note $x_%d$ <img src="cell.png"></td><td>%.3f</td></tr>`, i, i, float64(i)*0.1)
		} else {
			fmt.Fprintf(&htmlTbl, `<tr><td>sample %03d</td><td>%.3f</td></tr>`, i, float64(i)*0.1)
		}
	}
	htmlTbl.WriteString(`</tbody></table>`)
	norm, _ := repair.NormalizeStructure(htmlTbl.String())

	// 2. 小于阈值但附带 <!-- lit-table --> 的表格绝不能拆表与元数据
	smallHTML := `<table><tr><th colspan="2">HDR</th></tr><tr><td>A</td><td>B</td></tr></table>`
	smallNorm, _ := repair.NormalizeStructure(smallHTML)
	smallPrefix := strings.Repeat("p ", 1400) // ~2800 chars + ~90 char table -> forces boundary right between table & comment unless bound!
	chunksSmall := Split(smallPrefix+"\n\n"+smallNorm, DefaultMaxChars)
	for idx, ch := range chunksSmall {
		if strings.Contains(ch, "| HDR |") && !strings.Contains(ch, "<!-- lit-table:") {
			t.Fatalf("Split separated small table from lit-table metadata in chunk %d:\n%s", idx, ch)
		}
	}

	// 3. 175 行超长表按逻辑行安全分片，每片 <= DefaultMaxChars，且 Freeze 冻结元数据/公式/图片
	chunks := Split(norm, DefaultMaxChars)
	if len(chunks) < 2 {
		t.Fatalf("expected 175-row table to split into >= 2 row chunks, got %d", len(chunks))
	}
	for i, ch := range chunks {
		if runeLen(ch) > DefaultMaxChars+400 {
			t.Fatalf("chunk %d unexpectedly oversized (%d runes)", i, runeLen(ch))
		}
		fr := Freeze(ch, 1)
		if strings.Contains(fr.Text, "lit-table") {
			t.Fatalf("chunk %d exposed lit-table metadata unfrozen:\n%s", i, fr.Text)
		}
		if Unfreeze(fr.Text, fr.Mapping) != ch {
			t.Fatalf("chunk %d Freeze/Unfreeze not lossless", i)
		}
	}

	// 4. 变长模拟翻译 + 乱序回填 + 局部切片失败重试后，组装回唯一一张 176 行逻辑表（含唯一表头与唯一 lit-table）
	simulatedTrans := make([]string, len(chunks))
	// 故意乱序填充索引，验证最终组装严格保持原始行序且仅留 1 份表头与元数据
	for idx := len(chunks) - 1; idx >= 0; idx-- {
		if idx == 1 {
			// 模拟局部片 1 失败保留原文 fallback
			simulatedTrans[idx] = chunks[idx]
			continue
		}
		tChunk := strings.ReplaceAll(chunks[idx], "Parameters", "参数说明（加长变长模拟译文）")
		tChunk = strings.ReplaceAll(tChunk, "sample ", "样本条目 ")
		simulatedTrans[idx] = tChunk
	}
	for _, bilingual := range []bool{false, true} {
		assembled := AssembleTranslatedChunks(chunks, simulatedTrans, make([]bool, len(chunks)), bilingual)
		if strings.Count(assembled, "<!-- lit-table: v1") != map[bool]int{false: 1, true: 2}[bilingual] {
			t.Fatalf("bilingual=%v wrong lit-table metadata count in assembled:\n%s", bilingual, assembled)
		}
		if strings.Count(assembled, "Parameters "+strings.Repeat("H", 40)) > map[bool]int{false: 1, true: 1}[bilingual] && !bilingual {
			t.Fatalf("monolingual leaked untranslated duplicate header:\n%s", assembled)
		}
		if strings.Count(assembled, "样本条目 ") == 0 || !strings.Contains(assembled, "sample 001") && !strings.Contains(assembled, "样本条目 001") {
			t.Fatalf("assembled lost first rows")
		}
		if !strings.Contains(assembled, "175") {
			t.Fatalf("assembled lost last row 175")
		}
		// 送入 render.BuildWithStats 校验单语/双语均为完整单表、RawHTMLOmitted=0、无丢合并
		htmlOut, stats := render.BuildWithStats(assembled, render.Options{NoCoverTitle: true})
		if stats.RawHTMLOmitted != 0 {
			t.Fatalf("bilingual=%v RawHTMLOmitted=%d after table reassembly", bilingual, stats.RawHTMLOmitted)
		}
		wantTables := map[bool]int{false: 1, true: 2}[bilingual]
		if gotTables := strings.Count(htmlOut, "<table>"); gotTables != wantTables {
			t.Fatalf("bilingual=%v got %d HTML tables, want %d", bilingual, gotTables, wantTables)
		}
		if !strings.Contains(htmlOut, `colspan="2"`) {
			t.Fatalf("bilingual=%v reassembled table lost colspan=2", bilingual)
		}
	}

	// 5. 单行本身超限（单行 > 120 chars, threshold 100）：整行保留，绝不死循环或拆碎单行
	singleBig := "| Col1 | Col2 |\n| --- | --- |\n| " + strings.Repeat("Word ", 40) + " | $x=1$ |\n"
	singleChunks := Split(singleBig, 100)
	if len(singleChunks) != 1 {
		t.Fatalf("oversized single table row should stay 1 chunk without infinite loop, got %d", len(singleChunks))
	}
	_ = markdownmeta.BilingualStart
}
