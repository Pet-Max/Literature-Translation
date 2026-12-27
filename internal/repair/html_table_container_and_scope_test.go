package repair

import (
	"strings"
	"testing"
)

func TestReview01Batch1P05TruncationHardReject(t *testing.T) {
	// rawcap.md: 1 row FIRST001 + 19,999 empty <tr> + row 20,001 TAIL789 + END42
	var b strings.Builder
	b.WriteString("<table><tr><td>FIRST001</td></tr>")
	for i := 0; i < 19999; i++ {
		b.WriteString("<tr></tr>")
	}
	b.WriteString("<tr><td>TAIL789</td></tr></table>\n\nEND42\n")

	out, st := NormalizeStructure(b.String())
	if len(st.RejectedTables) == 0 || st.BlockingError() == nil {
		t.Fatalf("P0-5: truncated HTML table must populate RejectedTables and BlockingError, got st=%+v", st)
	}
	if !strings.Contains(out, "rej=1") {
		t.Fatalf("P0-5: rejected table metadata must carry rej=1 so downstream render/typstconv also rejects:\n%s", out[max(0, len(out)-200):])
	}
}

func TestReview01Batch1P04ContainerPreservation(t *testing.T) {
	// qtail.input: HTML table + trailing prose inside blockquote must stay inside the blockquote.
	qtail := "> <table><tr><td>H1</td><td>H2</td></tr><tr><td>x</td><td>y</td></tr></table>后文 $z$.\n> 后续正文\n"
	qOut, _ := NormalizeStructure(qtail)
	for _, ln := range strings.Split(strings.TrimRight(qOut, "\n"), "\n") {
		if !strings.HasPrefix(strings.TrimLeft(ln, " "), ">") {
			t.Fatalf("P0-4 qtail broke out of blockquote on line %q:\n%s", ln, qOut)
		}
	}
	if !strings.Contains(qOut, "后文 $z$.") || !strings.Contains(qOut, "后续正文") {
		t.Fatalf("P0-4 qtail lost trailing text:\n%s", qOut)
	}
	if qOut2, _ := NormalizeStructure(qOut); qOut2 != qOut {
		t.Fatalf("P0-4 qtail not idempotent:\n1=%s\n2=%s", qOut, qOut2)
	}

	// ltail.input: HTML table + trailing prose inside list item must stay indented inside that list item.
	ltail := "- <table><tr><td>H1</td><td>H2</td></tr><tr><td>x</td><td>y</td></tr></table>后文 $z$.\n\n- 下一个条目\n"
	lOut, _ := NormalizeStructure(ltail)
	if !strings.HasPrefix(lOut, "- |") && !strings.HasPrefix(lOut, "-  ") {
		t.Fatalf("P0-4 ltail left empty list shell:\n%s", lOut)
	}
	if !strings.Contains(lOut, "  后文 $z$.") {
		t.Fatalf("P0-4 ltail trailing text escaped list item:\n%s", lOut)
	}
	if lOut2, _ := NormalizeStructure(lOut); lOut2 != lOut {
		t.Fatalf("P0-4 ltail not idempotent:\n1=%s\n2=%s", lOut, lOut2)
	}
}

func TestReview01Batch2P11ScopeRowAndP17NestedEmptyAndCode(t *testing.T) {
	// P1-1: explicit scope="row" must NOT become repeated column header (h=0)
	rowHead := `<table><tbody><tr><th scope="row" colspan="2">GROUP001</th></tr><tr><td>OBS100</td><td>400</td></tr><tr><td>OBS101</td><td>401</td></tr></tbody></table>`
	outRH, _ := NormalizeStructure(rowHead)
	if !strings.Contains(outRH, "h=0 ") {
		t.Fatalf("P1-1 scope=row was wrongly promoted to repeated column header:\n%s", outRH)
	}
	// Real thead with scope="col" still gets h=2
	realHead := `<table><thead><tr><th scope="colgroup" colspan="2">MEASURE77</th></tr><tr><th scope="col">COLA</th><th scope="col">COLB</th></tr></thead><tbody><tr><td>OBS100</td><td>400</td></tr></tbody></table>`
	outReal, _ := NormalizeStructure(realHead)
	if !strings.Contains(outReal, "h=2 ") {
		t.Fatalf("P1-1 real two-row thead lost h=2:\n%s", outReal)
	}

	// P1-7: nested empty slot position must distinguish [A, "", B] vs [A, B, ""]
	pos0 := `<table><tr><td>X<table><tr><td>A</td><td></td><td>B</td></tr></table>TAIL</td></tr></table>`
	pos1 := `<table><tr><td>X<table><tr><td>A</td><td>B</td><td></td></tr></table>TAIL</td></tr></table>`
	n0, _ := NormalizeStructure(pos0)
	n1, _ := NormalizeStructure(pos1)
	if n0 == n1 {
		t.Fatalf("P1-7 nested table lost empty cell position:\npos0=%s\npos1=%s", n0, n1)
	}

	// P1-7: nested HTML <code>a|b</code> converts cleanly to Markdown backtick code span, not escaped literal &lt;code&gt;
	nestMix := `<table><tr><td>X<table><tr><td>2|3</td><td>k\q &amp;lt; <code>a|b</code> $a|b$</td></tr></table>TAIL</td></tr></table>`
	nMix, _ := NormalizeStructure(nestMix)
	if strings.Contains(nMix, `\<code\>`) || strings.Contains(nMix, `<code>`) {
		t.Fatalf("P1-7 HTML <code> was left as literal tag text instead of Markdown code span:\n%s", nMix)
	}
	if !strings.Contains(nMix, "`a\\|b`") {
		t.Fatalf("P1-7 HTML <code>a|b</code> missing escaped pipe code span:\n%s", nMix)
	}
	if nMix2, _ := NormalizeStructure(nMix); nMix2 != nMix {
		t.Fatalf("P1-7 nestMix not idempotent:\n1=%s\n2=%s", nMix, nMix2)
	}
}
