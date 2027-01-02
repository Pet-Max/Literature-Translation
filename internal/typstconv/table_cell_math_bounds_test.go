package typstconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestBatchBP03TableCellLongMathBounds(t *testing.T) {
	widthMD := "# Measured rates\n\n" +
		"| Series | Temperature | Pressure | Concentration | Uncertainty | Result |\n" +
		"|---|---|---|---|---|---|\n" +
		"| A | 298 | 0.97 | 10 | 0.0021 | $\\frac{A_{\\mathrm{measured}} + A_{\\mathrm{control}} + A_{\\mathrm{reference}} + A_{\\mathrm{standard}} + A_{\\mathrm{background}} + A_{\\mathrm{correction}}}{B_{\\mathrm{measured}} + B_{\\mathrm{control}} + B_{\\mathrm{reference}} + B_{\\mathrm{standard}} + B_{\\mathrm{background}} + B_{\\mathrm{correction}}}$ |\n" +
		"| B | 298 | 0.97 | 15 | 0.0014 | 77 |\n\n" +
		"| Series | Temperature | Pressure | Reaction | Concentration | Uncertainty |\n" +
		"|---|---|---|---|---|---|\n" +
		"| A | 298 | 0.97 | $\\ce{2NaHCO3 -> Na2CO3 + H2O + CO2}$ | 10 | 0.0021 |\n" +
		"| B | 299 | 0.98 | $\\ce{CaCO3 + 2HCl -> CaCl2 + H2O + CO2}$ | 15 | 0.0014 |\n"

	res, err := Convert(widthMD, DocOptions{
		Render:    render.Options{Title: "WidthCheck", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert widthMD failed: %v", err)
	}
	if !strings.Contains(res.Typst, "#fitcellmath(") || !strings.Contains(res.Typst, "#autotbl(") {
		t.Fatalf("expected #autotbl and #fitcellmath in table output")
	}

	typstBin := requireOrSkipLayoutTypst(t)
	if !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		t.Skip("系统缺少 Times New Roman / SimSun，跳过真实 PDF 编译")
	}
	outPDF := filepath.Join(t.TempDir(), "width_check.pdf")
	compileTypstMustPass(t, typstBin, res.Typst, outPDF)
	// Also verify query(<lit-small-formula>).len() via typst eval
	tmpTyp := filepath.Join(t.TempDir(), "w.typ")
	if wErr := os.WriteFile(tmpTyp, []byte(res.Typst), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	evalCmd := exec.Command(typstBin, "eval", "query(<lit-small-formula>).len()", "--in", tmpTyp, "--root", filepath.Dir(tmpTyp), "--diagnostic-format", "short")
	if evOut, evErr := evalCmd.CombinedOutput(); evErr != nil {
		t.Fatalf("typst eval failed: %v out=%s", evErr, string(evOut))
	} else {
		t.Logf("width eval output=%q", string(evOut))
	}

	// 多形态表内长公式（colspan + 矩阵 + 长下标 + 分式）
	mixMD := "| Metric | Details | Note |\n| --- | --- | --- |\n" +
		"| S1 | $\\sum_{i=1}^{N} x_{\\mathrm{calibration,long,index}} + \\begin{pmatrix} a & b \\\\ c & d \\end{pmatrix}$ | $E^{2}_{k}$ |\n"
	resMix, err := Convert(mixMD, DocOptions{
		Render:    render.Options{Title: "MixCellMath", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert mixMD failed: %v", err)
	}
	mixPDF := filepath.Join(t.TempDir(), "mix_cell.pdf")
	compileTypstMustPass(t, typstBin, resMix.Typst, mixPDF)

	// 极长表内公式（即使重分列宽后在纵向页面上也低于 4.5pt 可读下限）必须在首次编译触发 LIT-TBL-NEED-LANDSCAPE
	var terms []string
	for i := 1; i <= 35; i++ {
		terms = append(terms, "A_{term}")
	}
	monster := "| C1 | C2 | F |\n| --- | --- | --- |\n| x | y | $\\frac{" + strings.Join(terms, "+") + "}{" + strings.Join(terms, "+") + "}$ |\n"
	resMon, err := Convert(monster, DocOptions{
		Render:    render.Options{Title: "MonsterCell", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert monster failed: %v", err)
	}
	assertTypstPanicAtHelper(t, typstBin, resMon.Typst, "LIT-TBL-NEED-LANDSCAPE", "#let needlandscape(")
}
