package typstconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReview01Batch3P03DisplayCellMathInTable(t *testing.T) {
	terms := make([]string, 110)
	for i := range terms {
		terms[i] = "a_{" + strings.Repeat("1", 1) + "}"
	}
	frac := `\frac{` + strings.Join(terms, "+") + `+\mathrm{ENDZZ}}{` + strings.Join(terms, "+") + `+\mathrm{ENDZZ}}`
	md := "| Left | Formula | Right |\n| --- | --- | --- |\n| L1 | $$" + frac + "$$ | R1 |\n"

	// 1. Display math inside table cell MUST route through #fitcellmath (not #fitdisp)
	res, err := Convert(md, DocOptions{})
	if err != nil {
		t.Fatalf("Convert strict display-in-table failed: %v", err)
	}
	if strings.Contains(res.Typst, "#fitdisp(") {
		t.Fatalf("P0-3 display math inside table cell bypassed #fitcellmath and emitted #fitdisp")
	}
	if !strings.Contains(res.Typst, "#fitcellmath($ ") {
		t.Fatalf("P0-3 display math inside table cell missing #fitcellmath($ ... $):\n%s", res.Typst)
	}

	// 2. Explicit FormulaFallback + CellMathRawFallback[0] MUST emit wrapped #formulasource with full source and counts
	resFB, err := Convert(md, DocOptions{
		FormulaFallback:     true,
		LandscapeTables:     map[int]bool{0: true},
		CellMathRawFallback: map[int]bool{0: true},
	})
	if err != nil {
		t.Fatalf("Convert fallback display-in-table failed: %v", err)
	}
	if resFB.Stats.FormulaErrors != 1 || resFB.Stats.FormulaFallbacks != 1 {
		t.Fatalf("P0-3 expected FormulaErrors=1 FormulaFallbacks=1, got %+v", resFB.Stats)
	}
	if !strings.Contains(resFB.Typst, "#formulasource(") || strings.Count(resFB.Typst, "ENDZZ") < 2 {
		t.Fatalf("P0-3 fallback missing #formulasource or ENDZZ markers")
	}

	// 3. Compile check with typst.exe for display math, tagged display math, and aligned env inside table cells
	typstBin := os.Getenv("LIT_TYPST_BIN")
	if typstBin == "" {
		typstBin = os.Getenv("TYPST_BIN")
	}
	if typstBin == "" {
		t.Skip("LIT_TYPST_BIN/TYPST_BIN not set")
	}
	comboMD := "| Item | Equation | Note |\n| --- | --- | --- |\n" +
		"| Plain | $$\\frac{x+y}{z+1}$$ | ok |\n" +
		"| Tagged | $$E=mc^2\\tag{9}$$ | ok |\n" +
		"| Aligned | $$\\begin{aligned} a &= 1 \\\\ b &= 2 \\end{aligned}$$ | ok |\n"
	comboRes, err := Convert(comboMD, DocOptions{})
	if err != nil {
		t.Fatalf("Convert combo display-in-table failed: %v", err)
	}
	if strings.Contains(comboRes.Typst, "#fitdisp(") {
		t.Fatalf("P0-3 combo display-in-table still emitted #fitdisp:\n%s", comboRes.Typst)
	}
	dir := t.TempDir()
	typFile := filepath.Join(dir, "combo.typ")
	pdfFile := filepath.Join(dir, "combo.pdf")
	if err := os.WriteFile(typFile, []byte(comboRes.Typst), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(typstBin, "compile", typFile, pdfFile).CombinedOutput()
	if err != nil {
		t.Fatalf("P0-3 typst compile of display-in-table failed: %v\n%s", err, string(out))
	}
}
