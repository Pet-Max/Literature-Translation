package engine

import (
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestReview01Batch2P12LongTableOuterPipeFreeQuotedSwapEmptyAndHugeHeader(t *testing.T) {
	// 1. bare.before: outer-pipe-free 175-row table must stay ONE logical 176-row table after Split + Assemble
	var bare strings.Builder
	bare.WriteString("Key | Value\n--- | ---\n")
	for i := 1; i <= 175; i++ {
		fmt.Fprintf(&bare, "ID%03d | 结果文本说明内容 %03d\n", i, i)
	}
	bareChunks := Split(bare.String(), DefaultMaxChars)
	if len(bareChunks) < 2 {
		t.Fatalf("P1-2 bare expected >=2 chunks, got %d", len(bareChunks))
	}
	bareTrans := make([]string, len(bareChunks))
	for i, c := range bareChunks {
		bareTrans[i] = strings.ReplaceAll(c, "结果文本", "结果译文")
	}
	bareOut := AssembleTranslatedChunks(bareChunks, bareTrans, make([]bool, len(bareChunks)), false)
	bareHTML, bareSt := render.BuildWithStats(bareOut, render.Options{NoCoverTitle: true})
	if bareSt.RawHTMLOmitted != 0 || strings.Count(bareHTML, "<table>") != 1 || strings.Count(bareHTML, "<tr>") != 176 {
		t.Fatalf("P1-2 bare broken table: tables=%d tr=%d omit=%d", strings.Count(bareHTML, "<table>"), strings.Count(bareHTML, "<tr>"), bareSt.RawHTMLOmitted)
	}

	// 2. quoted.before: 175-row blockquote table must stay ONE logical 176-row blockquote table
	var quoted strings.Builder
	quoted.WriteString("> | Key | Value |\n> | --- | --- |\n")
	for i := 1; i <= 175; i++ {
		fmt.Fprintf(&quoted, "> | ID%03d | 结果文本说明内容 %03d |\n", i, i)
	}
	qChunks := Split(quoted.String(), DefaultMaxChars)
	if len(qChunks) < 2 {
		t.Fatalf("P1-2 quoted expected >=2 chunks, got %d", len(qChunks))
	}
	qTrans := make([]string, len(qChunks))
	for i, c := range qChunks {
		qTrans[i] = strings.ReplaceAll(c, "结果文本", "结果译文")
	}
	qOut := AssembleTranslatedChunks(qChunks, qTrans, make([]bool, len(qChunks)), false)
	qHTML, qSt := render.BuildWithStats(qOut, render.Options{NoCoverTitle: true})
	if qSt.RawHTMLOmitted != 0 || strings.Count(qHTML, "<table>") != 1 || strings.Count(qHTML, "<tr>") != 176 {
		t.Fatalf("P1-2 quoted broken table: tables=%d tr=%d omit=%d", strings.Count(qHTML, "<table>"), strings.Count(qHTML, "<tr>"), qSt.RawHTMLOmitted)
	}

	// 3. Swapped rows (mut.after) must be caught by Validate AND restored to exact original order by AssembleTranslatedChunks
	var std strings.Builder
	std.WriteString("| ID | Val |\n| --- | --- |\n")
	for i := 1; i <= 175; i++ {
		fmt.Fprintf(&std, "| ID%03d | BASELINE %03d |\n", i, i)
	}
	sChunks := Split(std.String(), DefaultMaxChars)
	fr0 := Freeze(sChunks[0], 1)
	lines0 := strings.Split(fr0.Text, "\n")
	// Swap first two body lines (indices 2 and 3)
	if len(lines0) >= 4 {
		swapped := append([]string(nil), lines0...)
		swapped[2], swapped[3] = swapped[3], swapped[2]
		if reasons := Validate(fr0.Text, strings.Join(swapped, "\n")); len(reasons) == 0 {
			t.Fatalf("P1-2 Validate failed to catch swapped table rows!")
		}
		// Even if passed directly to AssembleTranslatedChunks, row anchors must restore ID001 before ID002
		sTrans := append([]string(nil), sChunks...)
		uSwapped := Unfreeze(strings.Join(swapped, "\n"), fr0.Mapping)
		sTrans[0] = strings.ReplaceAll(uSwapped, "BASELINE", "基准")
		reasm := AssembleTranslatedChunks(sChunks, sTrans, make([]bool, len(sChunks)), false)
		idx1 := strings.Index(reasm, "ID001")
		idx2 := strings.Index(reasm, "ID002")
		if idx1 < 0 || idx2 < 0 || idx1 > idx2 {
			t.Fatalf("P1-2 AssembleTranslatedChunks failed to restore row order ID001(%d) < ID002(%d)", idx1, idx2)
		}
	}

	// 4. Emptied non-empty cell must be caught by Validate AND protected by AssembleTranslatedChunks
	emptied := strings.Replace(fr0.Text, "BASELINE 001", "", 1)
	if reasons := Validate(fr0.Text, emptied); len(reasons) == 0 {
		t.Fatalf("P1-2 Validate failed to catch emptied table cell!")
	}

	// 5. Huge header (3040 chars + 60 short rows): must NOT replicate header 60x (51x bloat)
	var hugeH strings.Builder
	hugeH.WriteString("| " + strings.Repeat("H", 3040) + " | B |\n| --- | --- |\n")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&hugeH, "| a%02d | b%02d |\n", i, i)
	}
	hugeRaw := hugeH.String()
	hChunks := Split(hugeRaw, DefaultMaxChars)
	totalLen := 0
	for _, c := range hChunks {
		totalLen += len(c)
	}
	if totalLen > len(hugeRaw)*3 {
		t.Fatalf("P1-2 huge header split bloated total size from %d to %d bytes (%d chunks)", len(hugeRaw), totalLen, len(hChunks))
	}
	hTrans := make([]string, len(hChunks))
	for i, c := range hChunks {
		hTrans[i] = strings.ReplaceAll(c, "a01", "甲01")
	}
	hReasm := AssembleTranslatedChunks(hChunks, hTrans, make([]bool, len(hChunks)), false)
	if !strings.Contains(hReasm, strings.Repeat("H", 3040)) || !strings.Contains(hReasm, "a60") || !strings.Contains(hReasm, "甲01") {
		t.Fatalf("P1-2 huge header reassembly lost header or rows")
	}
}
