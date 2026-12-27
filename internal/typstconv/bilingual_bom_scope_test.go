package typstconv

import (
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

func TestTypstBOMAndBilingualAndScope(t *testing.T) {
	// 1. BOM 与无 BOM 在 Convert 输出上逐字节一致
	const bom = "\xEF\xBB\xBF"
	raw := "# Cover Title\r\n\r\n\\begin{equation}\na=\\SI{3}{\\meter}\n\\end{equation}\r\n"
	res1, err1 := Convert(raw, DocOptions{})
	res2, err2 := Convert(bom+raw, DocOptions{})
	if err1 != nil || err2 != nil || res1.Typst != res2.Typst {
		t.Fatalf("Typst BOM mismatch: err1=%v err2=%v diff=%v", err1, err2, res1.Typst != res2.Typst)
	}

	// 2. 双语对照共享 \tag{5}\label{k} 与引用块表格：无红字、RawHTMLOmitted=0、正确输出 (5)
	normTbl, _ := repair.NormalizeStructure(`<table><tr><td colspan="2">S1</td></tr><tr><td>T0</td><td>T1</td></tr></table>`)
	quotedTbl := "> " + strings.ReplaceAll(strings.TrimSpace(normTbl), "\n", "\n> ")
	biMD := markdownmeta.BilingualPair(
		"见 $\\eqref{k}$。\n\n$$x=2\\tag{5}\\label{k}$$\n\n"+normTbl,
		"> See $\\eqref{k}$.\n>\n> $$x=2\\tag{5}\\label{k}$$\n>\n"+quotedTbl,
	)
	biRes, biErr := Convert(biMD, DocOptions{Render: render.Options{NoCoverTitle: true}})
	if biErr != nil {
		t.Fatalf("bilingual pair Convert failed: %v", biErr)
	}
	if biRes.Stats.FormulaErrors != 0 || biRes.Stats.RawHTMLOmitted != 0 {
		t.Fatalf("bilingual pair failed: errors=%d omit=%d warnings=%v", biRes.Stats.FormulaErrors, biRes.Stats.RawHTMLOmitted, biRes.Stats.Warnings)
	}
	if biRes.Stats.Scientific.Resolved != 2 || biRes.Stats.TaggedFormulas != 2 || strings.Count(biRes.Typst, "(5)") < 2 || strings.Count(biRes.Typst, `tag: [\(`) != 2 {
		t.Fatalf("expected (5) resolved and tagged in both translation and quote: sci=%+v tagged=%d", biRes.Stats.Scientific, biRes.Stats.TaggedFormulas)
	}

	// 3. 冲突上标声明不可猜号 (5)
	supConflict := "$$x\\tag{5}\\label{a}$$\n\n<sup>$y\\label{a}$</sup>\n\nSee \\eqref{a}."
	supRes, supErr := Convert(supConflict, DocOptions{Render: render.Options{NoCoverTitle: true}})
	if supErr != nil {
		t.Fatalf("supConflict Convert failed unexpectedly: %v", supErr)
	}
	if supRes.Stats.Scientific.Resolved != 0 || supRes.Stats.Scientific.Unresolved == 0 {
		t.Fatalf("conflicting sup label wrongly resolved: %+v", supRes.Stats.Scientific)
	}
}
