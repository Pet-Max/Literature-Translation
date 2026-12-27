package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLongTableMathPipesThroughChain(t *testing.T) {
	t.Run("piped_long_table_keeps_math_pipes", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("| Sample | Expression | Status |\n| --- | --- | --- |\n")
		for i := 1; i <= 18; i++ {
			var expr string
			switch i % 3 {
			case 1:
				expr = fmt.Sprintf("$|%d\\rangle$", i)
			case 2:
				expr = fmt.Sprintf("$P(A_%d|B_%d)$", i, i)
			default:
				expr = fmt.Sprintf("$||x_%d||$", i)
			}
			fmt.Fprintf(&sb, "| row-%02d | %s | val-%02d |\n", i, expr, i)
		}
		src := sb.String()
		chunks := Split(src, 240)
		if len(chunks) < 2 {
			t.Fatalf("expected long table to split into >= 2 chunks, got %d", len(chunks))
		}
		trans := make([]string, len(chunks))
		for i, ch := range chunks {
			fr := freezeForTranslation(ch)
			dst := strings.ReplaceAll(fr.Text, "| Sample |", "| 样本 |")
			dst = strings.ReplaceAll(dst, "row-", "行-")
			dst = strings.ReplaceAll(dst, "val-", "值-")
			if errs := Validate(fr.Text, dst); len(errs) > 0 {
				t.Fatalf("chunk %d Validate failed: %v\nsrc=%q\ndst=%q", i, errs, fr.Text, dst)
			}
			trans[i] = Unfreeze(dst, fr.Mapping)
		}
		assembled := AssembleTranslatedChunks(chunks, trans, make([]bool, len(chunks)), false)
		for i := 1; i <= 18; i++ {
			var want string
			switch i % 3 {
			case 1:
				want = fmt.Sprintf("$|%d\\rangle$", i)
			case 2:
				want = fmt.Sprintf("$P(A_%d|B_%d)$", i, i)
			default:
				want = fmt.Sprintf("$||x_%d||$", i)
			}
			if !strings.Contains(assembled, want) {
				t.Fatalf("assembled lost math formula %q:\n%s", want, assembled)
			}
		}
		if strings.Contains(assembled, "lit-row:") {
			t.Fatalf("assembled leaked lit-row anchor:\n%s", assembled)
		}
	})

	t.Run("outer_pipe_free_reordered_frozen_math_cell0", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("Col1 | Expr\n--- | ---\n")
		for i := 1; i <= 14; i++ {
			fmt.Fprintf(&sb, "item-%02d | $|%d\\rangle$ and $P(A|B)$ and $||x_%d||$\n", i, i, i)
		}
		chunks := Split(sb.String(), 220)
		if len(chunks) < 2 {
			t.Fatalf("expected outer-pipe-free table to split into >= 2 chunks, got %d", len(chunks))
		}
		trans := make([]string, len(chunks))
		for i, ch := range chunks {
			fr := freezeForTranslation(ch)
			lines := strings.Split(fr.Text, "\n")
			for li, ln := range lines {
				if !strings.Contains(ln, "<!-- lit-row:") {
					continue
				}
				cells, lead, trail := splitGFMRowCells(ln)
				if len(cells) >= 2 && strings.Contains(cells[0], "<!-- lit-row:") {
					// Simulate an outer-pipe-free row whose first column begins with the frozen math placeholder after translation.
					id, cleanZero, ok := extractAndStripRowAnchor(cells[0])
					if !ok {
						t.Fatalf("expected row anchor in %q", ln)
					}
					cells[0] = fmt.Sprintf("<!-- lit-row:%d --> %s", id, strings.TrimSpace(cells[1]))
					cells[1] = strings.ReplaceAll(strings.TrimSpace(cleanZero), "item-", "条目-")
					lines[li] = rebuildGFMRow(cells, lead, trail)
				}
			}
			dst := strings.Join(lines, "\n")
			// Simulate LLM omitting the row anchor padding so the outer-pipe-free row begins with <!-- lit-row:N --> directly.
			dst = strings.ReplaceAll(dst, "item-", "条目-")
			if errs := Validate(fr.Text, dst); len(errs) > 0 {
				t.Fatalf("chunk %d Validate failed: %v\nsrc=%q\ndst=%q", i, errs, fr.Text, dst)
			}
			trans[i] = Unfreeze(dst, fr.Mapping)
		}
		// Force row-anchor at line start in Validate directly for outer-pipe-free multi-row table.
		srcAnchored := "Col1 | Expr\n--- | ---\nitem-1 ⟦F1⟧ <!-- lit-row:1 --> | note-1\nitem-2 ⟦F2⟧ <!-- lit-row:2 --> | note-2\nitem-3 ⟦F3⟧ <!-- lit-row:3 --> | note-3"
		dstAnchored := "Col1 | Expr\n--- | ---\n<!-- lit-row:1 --> ⟦F1⟧ 条目-1 | 注释-1\n<!-- lit-row:2 --> ⟦F2⟧ 条目-2 | 注释-2\n<!-- lit-row:3 --> ⟦F3⟧ 条目-3 | 注释-3"
		rows := extractValidatedTableRows(dstAnchored)
		bodyRows := 0
		for _, r := range rows {
			if r.body {
				bodyRows++
			}
		}
		if bodyRows != 3 {
			t.Fatalf("extractValidatedTableRows truncated outer-pipe-free anchored table: got %d body rows, want 3", bodyRows)
		}
		if errs := Validate(srcAnchored, dstAnchored); len(errs) > 0 {
			t.Fatalf("Validate rejected valid outer-pipe-free reordered row anchor: %v", errs)
		}
		assembled := AssembleTranslatedChunks(chunks, trans, make([]bool, len(chunks)), false)
		if !strings.Contains(assembled, "$|1\\rangle$") || !strings.Contains(assembled, "$||x_14||$") {
			t.Fatalf("outer-pipe-free reassembled table corrupted math pipes:\n%s", assembled)
		}
	})

	t.Run("stripRowAnchor_preserves_math_pipes", func(t *testing.T) {
		raw := "| <!-- lit-row:4 --> item | $P(A|B)$ and $|0\\rangle$ |"
		got := stripRowAnchor(raw)
		want := "| item | $P(A|B)$ and $|0\\rangle$ |"
		if got != want {
			t.Fatalf("stripRowAnchor corrupted row:\n got: %q\nwant: %q", got, want)
		}
		outerFree := "item <!-- lit-row:5 --> | $||x||$"
		if g2 := stripRowAnchor(outerFree); g2 != "item | $||x||$" {
			t.Fatalf("stripRowAnchor corrupted outer-pipe-free row: got %q", g2)
		}
	})
}

func TestLongTableCRLFAndInterrupt(t *testing.T) {
	crlf := "| Item | Value |\r\n| --- | --- |\r\n| A | 12.5 |\r\n| B | 99.1 |\r\n---\r\nParagraph 12.5 after rule.\r\n"
	fr := freezeForTranslation(crlf)
	if !validRestoredTable(fr.Text, fr.Text) {
		t.Fatalf("validRestoredTable failed on frozen CRLF table: %q", fr.Text)
	}
	// Paragraph after thematic break must not be frozen as a table numeric literal.
	restored := Unfreeze(fr.Text, fr.Mapping)
	if restored != crlf {
		t.Fatalf("CRLF freeze/unfreeze mismatch:\n got: %q\nwant: %q", restored, crlf)
	}
	rows := extractValidatedTableRows(fr.Text)
	for _, r := range rows {
		if strings.Contains(r.raw, "Paragraph") {
			t.Fatalf("extractValidatedTableRows crossed thematic break into paragraph: %+v", rows)
		}
	}
	// Ensure 12.5 in prose line is NOT turned into an extra numeric table placeholder.
	var tblNums []string
	for _, v := range fr.Mapping {
		if v == "12.5" {
			tblNums = append(tblNums, v)
		}
	}
	if len(tblNums) != 1 {
		t.Fatalf("expected exactly one frozen table number 12.5, got %v (text=%q)", tblNums, fr.Text)
	}
	_ = slices.Equal([]int{}, []int{})
}

func TestRegionsCodeExclusionAndBlockImage(t *testing.T) {
	inlineSample := "See `<table>` and middle $x+y$ until `</table>` end."
	for _, r := range regions(inlineSample) {
		sub := inlineSample[r.start:r.end]
		if strings.Contains(sub, "and middle") {
			t.Fatalf("regions merged across inline code span and prose: %q", sub)
		}
	}
	fencedSample := "```\n<table>\n```\n\nProse with $z$ then `</table>`."
	for _, r := range regions(fencedSample) {
		sub := fencedSample[r.start:r.end]
		if strings.Contains(sub, "Prose with") {
			t.Fatalf("regions merged across fenced code block and prose: %q", sub)
		}
	}
	if !hasBlockProtectedSpan("See figure:\n\n![Architecture diagram](https://example.com/arch.png)") {
		t.Fatal("hasBlockProtectedSpan returned false for chunk containing Markdown image")
	}
}

func TestAssembleFallbackBilingualNoDuplicate(t *testing.T) {
	orig := "| K | V |\n| --- | --- |\n| A | 1 |"
	badTrans := "| K |\n| --- |\n| 坏 |"
	got := assembleTranslatedChunks([]string{orig}, []string{badTrans}, []bool{false}, []bool{true}, true)
	if n := strings.Count(got, "| A | 1 |"); n != 1 {
		t.Fatalf("bilingual fallback duplicated untranslated chunk %d times:\n%s", n, got)
	}
	if strings.Contains(got, "<!--lit-bilingual:start-->") {
		t.Fatalf("fallback chunk should not emit bilingual wrapper:\n%s", got)
	}
}
