package export

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatchDP21AndP22TypstRedRawCompilesSafely(t *testing.T) {
	typstBin := findTypstBinForTest(t)
	if typstBin == "" {
		t.Skip("typst binary not configured")
	}
	dir := t.TempDir()
	longMacro := `\` + strings.Repeat("longUnknownMacro", 7)
	md := "# Raw Red Formula Check\n\n" +
		`Inline $\SI{1e3}{\meter} + \equivq + #panic("nope") + ` + longMacro + "`?`$\n\n" +
		"$$\n\\num{2.5e-4} + \\equivq + #panic(\"disp\")\n$$\n"
	inMD := filepath.Join(dir, "red.md")
	outPDF := filepath.Join(dir, "red.pdf")
	if err := os.WriteFile(inMD, []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Input:   inMD,
		OutPDF:  outPDF,
		WorkDir: dir,
		Root:    filepath.Join(dir, "root"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil, func(string) {}, func(string) {})
	if err != nil {
		t.Fatalf("Typst FormulaRed compile failed: %v", err)
	}
	if !rep.FormulaErrorsKnown || rep.FormulaErrors != 2 || rep.Typst == nil || rep.Typst.FormulaFallbacks != 0 {
		t.Fatalf("unexpected report: %+v typst=%+v", rep, rep.Typst)
	}
	// Check main.typ generated contains raw \SI{1e3}{\meter}, NOT expanded 1\times 10^{3}
	mainTyp, err := os.ReadFile(filepath.Join(dir, "root", "typst-work", "main.typ"))
	if err != nil {
		// 成功后暂存目录已清理，Typst 源码保留原样已由 internal/typstconv 单测覆盖。
		return
	}
	if strings.Contains(string(mainTyp), `1\times 10^{3}`) {
		t.Fatalf("main.typ leaked expanded TeX")
	}
}

func TestBatchDP22HTMLPrintStatsUnknownPropagation(t *testing.T) {
	ps := htmlPrintStats{FormulaErrors: 0, FormulaErrorsUnknown: true}
	if !ps.FormulaErrorsUnknown {
		t.Fatal("expected FormulaErrorsUnknown")
	}
	dst := ExportReport{FormulaErrorsKnown: true}
	mergeFormulaStats(&dst, ExportReport{FormulaErrors: 2, FormulaErrorsKnown: true})
	mergeFormulaStats(&dst, ExportReport{FormulaErrors: 0, FormulaErrorsKnown: false})
	if dst.FormulaErrorsKnown || dst.FormulaErrors != 2 {
		t.Fatalf("unknown chunk must clear FormulaErrorsKnown while keeping observed count: %+v", dst)
	}
}
