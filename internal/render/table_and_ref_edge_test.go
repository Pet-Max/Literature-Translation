package render

import (
	"context"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"

	"literature-translation/internal/repair"
)

func TestReview01Batch1P04ConsecutiveMetaAndDupeFieldsAndContainers(t *testing.T) {
	// 1. adjacent.md: consecutive <!-- lit-table --> comments followed immediately by prose+math
	adjacent := "| H | B |\n| --- | --- |\n| A | B |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=- --><!-- lit-table: v1 h=1 r=2 c=2 m=- -->Conclusion: $p=0.05$.\n\nEND42\n"
	htmlOut, st := BuildWithStats(adjacent, Options{NoCoverTitle: true})
	if st.RawHTMLOmitted != 0 {
		t.Fatalf("P0-4 adjacent triggered RawHTMLOmitted=%d:\n%s", st.RawHTMLOmitted, htmlOut)
	}
	if !strings.Contains(htmlOut, "Conclusion:") || !strings.Contains(htmlOut, `data-tex="p=0.05"`) || !strings.Contains(htmlOut, "END42") {
		t.Fatalf("P0-4 adjacent swallowed Conclusion or math:\n%s", htmlOut)
	}
	if len(st.TableAudit.AllWarnings()) == 0 {
		t.Fatalf("P0-4 adjacent consecutive metadata must emit warning and revoke ambiguous metadata")
	}

	// 2. dupefield.input: duplicate field r=27 r=2 must be rejected, not silently accept colspan=2
	dupe := "| H | B |\n|---|---|\n| A | |\n\n<!-- lit-table: v1 h=1 r=27 r=2 c=2 m=1,0:1,2 -->\n\nEND\n"
	htmlDupe, stDupe := BuildWithStats(dupe, Options{NoCoverTitle: true})
	if stDupe.RawHTMLOmitted != 0 {
		t.Fatalf("P0-4 dupefield RawHTMLOmitted=%d", stDupe.RawHTMLOmitted)
	}
	if strings.Contains(htmlDupe, `colspan="2"`) {
		t.Fatalf("P0-4 dupefield silently applied colspan=2 from conflicting r=27 r=2:\n%s", htmlDupe)
	}
	if len(stDupe.TableAudit.AllWarnings()) == 0 {
		t.Fatalf("P0-4 dupefield must emit invalid metadata warning")
	}

	// 3. qtail / ltail AST container ownership
	qNorm, _ := repair.NormalizeStructure("> <table><tr><td>H1</td><td>H2</td></tr><tr><td>x</td><td>y</td></tr></table>后文 $z$.\n> 后续正文\n")
	qDoc := Parse(qNorm, Options{NoCoverTitle: true})
	var bqHasTable, bqHasTail bool
	_ = ast.Walk(qDoc.Tree(), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if bq, ok := n.(*ast.Blockquote); ok {
			for ch := bq.FirstChild(); ch != nil; ch = ch.NextSibling() {
				if _, isT := ch.(*extast.Table); isT {
					bqHasTable = true
				}
				if p, isP := ch.(*ast.Paragraph); isP && strings.Contains(qDoc.nodePlainText(p), "后文") {
					bqHasTail = true
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if !bqHasTable || !bqHasTail {
		t.Fatalf("P0-4 qtail lost blockquote parent: table=%v tail=%v\nnorm:\n%s", bqHasTable, bqHasTail, qNorm)
	}

	lNorm, _ := repair.NormalizeStructure("- <table><tr><td>H1</td><td>H2</td></tr><tr><td>x</td><td>y</td></tr></table>后文 $z$.\n\n- 下一个条目\n")
	lDoc := Parse(lNorm, Options{NoCoverTitle: true})
	var liHasTable, liHasTail bool
	_ = ast.Walk(lDoc.Tree(), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if li, ok := n.(*ast.ListItem); ok {
			for ch := li.FirstChild(); ch != nil; ch = ch.NextSibling() {
				if _, isT := ch.(*extast.Table); isT {
					liHasTable = true
				}
				if p, isP := ch.(*ast.Paragraph); isP && strings.Contains(lDoc.nodePlainText(p), "后文") {
					liHasTail = true
				}
			}
		}
		return ast.WalkContinue, nil
	})
	if !liHasTable || !liHasTail {
		t.Fatalf("P0-4 ltail lost list-item parent: table=%v tail=%v\nnorm:\n%s", liHasTable, liHasTail, lNorm)
	}

	// 4. P0-5 rej=1 metadata comment must fail BuildPrintPlan cleanly
	rejMD := "R1\n\n<!-- lit-table: v1 h=0 r=0 c=0 m=- rej=1 w=truncated -->\n"
	if _, err := BuildPrintPlan(context.Background(), rejMD, Options{NoCoverTitle: true}, DefaultPrintLimits()); err == nil {
		t.Fatalf("P0-5 rej=1 metadata must reject BuildPrintPlan")
	}
}

func TestReview01Batch2P05PipeFreeAndSparseCoords(t *testing.T) {
	// 1. pipefree.input: 64-col header + sep + 790 pipe-free 'alpha' rows -> must be caught BEFORE Goldmark parses 50,624 cells!
	var pf strings.Builder
	pf.WriteString("|")
	for c := 1; c <= 64; c++ {
		pf.WriteString(" H |")
	}
	pf.WriteString("\n|")
	for c := 1; c <= 64; c++ {
		pf.WriteString(" --- |")
	}
	pf.WriteString("\n")
	for r := 0; r < 790; r++ {
		pf.WriteString("alpha\n")
	}
	hPF, stPF := BuildWithStats(pf.String(), Options{NoCoverTitle: true})
	if strings.Contains(hPF, "<table>") {
		t.Fatalf("P0-5 pipefree.input bypassed precheck and constructed huge HTML table!")
	}
	if stPF.RawHTMLOmitted != 0 {
		t.Fatalf("P0-5 sparse output triggered RawHTMLOmitted=%d", stPF.RawHTMLOmitted)
	}

	// 2. sparse.md vs sparse2.md: MED55 in col 64 vs col 2 must produce distinct column coordinates and RawHTMLOmitted=0
	makeSparse := func(medCol int) string {
		var sb strings.Builder
		sb.WriteString("|")
		for c := 1; c <= 65; c++ {
			sb.WriteString(" H")
			if c < 10 {
				sb.WriteByte('0')
			}
			sb.WriteString(string(rune('0'+c/10)) + string(rune('0'+c%10)) + " |")
		}
		sb.WriteString("\n|")
		for c := 1; c <= 65; c++ {
			sb.WriteString(" --- |")
		}
		sb.WriteString("\n|")
		for c := 1; c <= 65; c++ {
			switch c {
			case 1:
				sb.WriteString(" ID101 |")
			case medCol:
				sb.WriteString(" MED55 |")
			default:
				sb.WriteString("  |")
			}
		}
		sb.WriteString("\n")
		return sb.String()
	}
	hS1, stS1 := BuildWithStats(makeSparse(64), Options{NoCoverTitle: true})
	hS2, stS2 := BuildWithStats(makeSparse(2), Options{NoCoverTitle: true})
	if hS1 == hS2 {
		t.Fatalf("P0-5 sparse col 64 and col 2 produced identical HTML:\n%s", hS1)
	}
	if !strings.Contains(hS1, "C64[") || !strings.Contains(hS2, "C2[") {
		t.Fatalf("P0-5 sparse output missing explicit column coordinates:\ns1=%s\ns2=%s", hS1, hS2)
	}
	if stS1.RawHTMLOmitted != 0 || stS2.RawHTMLOmitted != 0 {
		t.Fatalf("P0-5 sparse output leaked raw <br>: omitted=%d/%d", stS1.RawHTMLOmitted, stS2.RawHTMLOmitted)
	}
}

func TestReview01Batch2P13BilingualFingerprintAndDuplicateNumbers(t *testing.T) {
	// 1. bilmut.md: same tag & label inside BilingualPair, but equation body mutated (x=2 vs x=999) -> MUST REJECT!
	bilmut := "<!--lit-bilingual:start-->\n\n见 \\eqref{k}.\n\n$$x=2\\tag{5}\\label{k}$$\n\n> See \\eqref{k}.\n>\n> $$x=999\\tag{5}\\label{k}$$\n\n<!--lit-bilingual:end-->\n"
	hBM, stBM := BuildWithStats(bilmut, Options{NoCoverTitle: true})
	if stBM.Scientific.Resolved != 0 || stBM.Scientific.Unresolved != 2 || stBM.Scientific.UnboundLabels != 2 || strings.Contains(hBM, "(5)") {
		t.Fatalf("P1-3 bilmut wrongly merged mutated equations: sci=%+v\nhtml=%s", stBM.Scientific, hBM)
	}

	// 2. seventag.input: two distinct equations sharing display tag (7) -> must flag DuplicateNumbers collision!
	seven := "$$x=1\\tag{7}\\label{one}$$\n\n$$y=2\\tag{7}\\label{two}$$\n\nSee \\eqref{one} and \\eqref{two}.\n"
	_, stSeven := BuildWithStats(seven, Options{NoCoverTitle: true})
	if stSeven.Scientific.DuplicateNumbers != 1 {
		t.Fatalf("P1-3 seventag missing duplicate display number diagnostic: %+v", stSeven.Scientific)
	}
	if len(stSeven.Scientific.Warnings()) == 0 {
		t.Fatalf("P1-3 seventag missing warning in ScientificAudit.Warnings()")
	}
}

func TestReview01Batch2P21RedLabelPreservesOriginalRawB64(t *testing.T) {
	// redlabel.md: \nonesuch{x}\tag{2}\label{key} and x+\equivq\tag{35}\label{special} must keep data-raw-b64 with original \label!
	md := "$$\\nonesuch{x}\\tag{2}\\label{key}$$\n\nSee \\eqref{key}.\n\n$$x + \\equivq\\tag{35}\\label{special}$$\n\nSee \\eqref{special}.\n"
	hOut, _ := BuildWithStats(md, Options{NoCoverTitle: true})
	if strings.Count(hOut, `data-raw-b64="`) < 2 {
		t.Fatalf("P2-1 redlabel lost data-raw-b64 for formulas whose \\label was stripped:\n%s", hOut)
	}
}

func TestReview01Batch2P15SevenSubfiguresStayGroupedWithinBudget(t *testing.T) {
	// cap7.input with TargetBytes-110 prefix: all 7 images + caption must stay together in 1 print part
	limits := DefaultPrintLimits()
	var sb strings.Builder
	sb.WriteString(strings.Repeat("a", limits.TargetBytes-110))
	sb.WriteString("\n\n")
	for i := 1; i <= 7; i++ {
		sb.WriteString("![](fig" + string(rune('0'+i)) + ".png)\n\n")
	}
	sb.WriteString("Figure 7: Seven panels.\n")
	plan, err := BuildPrintPlan(context.Background(), sb.String(), Options{NoCoverTitle: true}, limits)
	if err != nil {
		t.Fatalf("BuildPrintPlan failed: %v", err)
	}
	for idx, pt := range plan.Parts {
		imgs := strings.Count(pt.HTML, "<img ")
		hasCap := strings.Contains(pt.HTML, "Figure 7: Seven panels.")
		if imgs > 0 && (imgs != 7 || !hasCap) {
			t.Fatalf("P1-5 7-image group split in part %d: imgs=%d hasCap=%v", idx, imgs, hasCap)
		}
	}
}

func TestReview01Batch2P11RowHeadAndP17NestMixEndToEnd(t *testing.T) {
	// 1. P1-7 nestmix end-to-end: <code>a|b</code> renders as HTML <code>a|b</code>, not literal &lt;code&gt;
	nestMix := "<table><tr><td>X<table><tr><td>2|3</td><td>k\\q &amp;lt; <code>a|b</code> $a|b$</td></tr></table>TAIL</td></tr></table>"
	normMix, _ := repair.NormalizeStructure(nestMix)
	hMix, stMix := BuildWithStats(normMix, Options{NoCoverTitle: true})
	if stMix.RawHTMLOmitted != 0 {
		t.Fatalf("P1-7 nestmix RawHTMLOmitted=%d:\n%s", stMix.RawHTMLOmitted, hMix)
	}
	if !strings.Contains(hMix, "<code>a|b</code>") || strings.Contains(hMix, "&lt;code&gt;") {
		t.Fatalf("P1-7 nestmix lost <code> semantic:\n%s", hMix)
	}
	if !strings.Contains(hMix, "2|3") || !strings.Contains(hMix, `k\q`) || !strings.Contains(hMix, `data-tex="a|b"`) {
		t.Fatalf("P1-7 nestmix corrupted cell text or math:\n%s", hMix)
	}

	// 2. P1-1 rowhead.md: <th scope="row" colspan="2"> must NOT be placed in <thead>
	rowHead := `<table><tbody><tr><th scope="row" colspan="2">GROUP001</th></tr><tr><td>OBS100</td><td>400</td></tr></tbody></table>`
	normRH, _ := repair.NormalizeStructure(rowHead)
	hRH, stRH := BuildWithStats(normRH, Options{NoCoverTitle: true})
	if stRH.RawHTMLOmitted != 0 {
		t.Fatalf("P1-1 rowhead RawHTMLOmitted=%d", stRH.RawHTMLOmitted)
	}
	if strings.Contains(hRH, "<thead>") {
		t.Fatalf("P1-1 rowhead wrongly emitted <thead> for scope=row group header:\n%s", hRH)
	}
	if !strings.Contains(hRH, `colspan="2"`) || !strings.Contains(hRH, "GROUP001") {
		t.Fatalf("P1-1 rowhead lost colspan=2 or GROUP001:\n%s", hRH)
	}

	// 3. P1-1 realhead.md: explicit <thead> with 2 rows keeps <thead> with both rows
	realHead := `<table><thead><tr><th colspan="2">MEASURE77</th></tr><tr><th>COLA</th><th>COLB</th></tr></thead><tbody><tr><td>OBS100</td><td>400</td></tr></tbody></table>`
	normReal, _ := repair.NormalizeStructure(realHead)
	hReal, _ := BuildWithStats(normReal, Options{NoCoverTitle: true})
	theadStart := strings.Index(hReal, "<thead>")
	theadEnd := strings.Index(hReal, "</thead>")
	if theadStart < 0 || theadEnd <= theadStart {
		t.Fatalf("P1-1 realhead missing <thead>:\n%s", hReal)
	}
	thead := hReal[theadStart:theadEnd]
	if !strings.Contains(thead, "MEASURE77") || !strings.Contains(thead, "COLA") || !strings.Contains(thead, "COLB") {
		t.Fatalf("P1-1 realhead <thead> incomplete:\n%s", thead)
	}
}
