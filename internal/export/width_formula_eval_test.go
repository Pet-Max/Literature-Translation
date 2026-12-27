package export

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatchBP03ExportWidthAndSmallFormulaEval(t *testing.T) {
	typstBin := findTypstBinForTest(t)
	if typstBin == "" {
		t.Skip("typst binary not configured")
	}
	widthMD := "# Measured rates\n\n" +
		"| Series | Temperature | Pressure | Concentration | Uncertainty | Result |\n" +
		"|---|---|---|---|---|---|\n" +
		"| A | 298 | 0.97 | 10 | 0.0021 | $\\frac{A_{\\mathrm{measured}} + A_{\\mathrm{control}} + A_{\\mathrm{reference}} + A_{\\mathrm{standard}} + A_{\\mathrm{background}} + A_{\\mathrm{correction}}}{B_{\\mathrm{measured}} + B_{\\mathrm{control}} + B_{\\mathrm{reference}} + B_{\\mathrm{standard}} + B_{\\mathrm{background}} + B_{\\mathrm{correction}}}$ |\n" +
		"| B | 298 | 0.97 | 15 | 0.0014 | 77 |\n"
	dir := t.TempDir()
	inMD := filepath.Join(dir, "width.md")
	outPDF := filepath.Join(dir, "width.pdf")
	if err := os.WriteFile(inMD, []byte(widthMD), 0o600); err != nil {
		t.Fatal(err)
	}
	var warns []string
	req := workerRequest{
		Input:   inMD,
		OutPDF:  outPDF,
		WorkDir: dir,
		Root:    filepath.Join(dir, "root"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}
	rep, err := runTypstMarkdownWorker(context.Background(), req, nil, func(w string) { warns = append(warns, w) }, func(string) {})
	if err != nil {
		t.Fatalf("width export failed: %v", err)
	}
	if !rep.Typst.SmallFormulasKnown {
		t.Fatalf("SmallFormulasKnown=false, warns=%v", warns)
	}
	for _, w := range warns {
		if strings.Contains(w, "统计未完成") {
			t.Fatalf("unexpected eval failure warning: %v", warns)
		}
	}

	// 2. 触发横页（LIT-TBL-NEED-LANDSCAPE -> 局部 #page(flipped: true) 自动重试成功，而不改变其他页方向）
	var medTerms []string
	for i := 1; i <= 32; i++ {
		medTerms = append(medTerms, "A_{term}")
	}
	landMD := "前文正常段落。\n\n| C1 | C2 | F |\n| --- | --- | --- |\n| x | y | $\\frac{" + strings.Join(medTerms, "+") + "}{" + strings.Join(medTerms, "+") + "}$ |\n\n后文正常段落。\n"
	landIn := filepath.Join(dir, "land.md")
	landPDF := filepath.Join(dir, "land.pdf")
	if err := os.WriteFile(landIn, []byte(landMD), 0o600); err != nil {
		t.Fatal(err)
	}
	var landWarns []string
	_, err = runTypstMarkdownWorker(context.Background(), workerRequest{
		Input:   landIn,
		OutPDF:  landPDF,
		WorkDir: dir,
		Root:    filepath.Join(dir, "land_root"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil, func(w string) { landWarns = append(landWarns, w) }, func(string) {})
	if err != nil {
		t.Fatalf("landscape escalation failed: %v", err)
	}
	hasLandWarn := false
	for _, w := range landWarns {
		if strings.Contains(w, "横向宽页") {
			hasLandWarn = true
		}
	}
	if !hasLandWarn {
		t.Fatalf("expected landscape fallback warning, got: %v", landWarns)
	}

	// 3. 即使横向宽页仍低于 4.5pt 的极限超长公式：strict 明确报错；开启 FormulaFallback 才退回完整换行源码；真实缺图不得被伪装为公式兼容
	var ultraTerms []string
	for i := 1; i <= 90; i++ {
		ultraTerms = append(ultraTerms, "B_{very_long}")
	}
	ultraMD := "| C1 | F |\n| --- | --- |\n| x | $\\frac{" + strings.Join(ultraTerms, "+") + "}{" + strings.Join(ultraTerms, "+") + "}$ |\n"
	ultraIn := filepath.Join(dir, "ultra.md")
	if err := os.WriteFile(ultraIn, []byte(ultraMD), 0o600); err != nil {
		t.Fatal(err)
	}
	_, strictErr := runTypstMarkdownWorker(context.Background(), workerRequest{
		Input:   ultraIn,
		OutPDF:  filepath.Join(dir, "ultra_strict.pdf"),
		WorkDir: dir,
		Root:    filepath.Join(dir, "ultra_strict_root"),
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FormulaFallback: false}},
	}, nil, func(string) {}, func(string) {})
	if strictErr == nil {
		t.Fatal("strict mode must fail on formula still overflowing after landscape page")
	}

	var fbWarns []string
	fbRep, fbErr := runTypstMarkdownWorker(context.Background(), workerRequest{
		Input:   ultraIn,
		OutPDF:  filepath.Join(dir, "ultra_fb.pdf"),
		WorkDir: dir,
		Root:    filepath.Join(dir, "ultra_fb_root"),
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FormulaFallback: true}},
	}, nil, func(w string) { fbWarns = append(fbWarns, w) }, func(string) {})
	if fbErr != nil {
		t.Fatalf("formula fallback should succeed with wrapped source, got err=%v warns=%v", fbErr, fbWarns)
	}
	if fbRep.FormulaErrors < 1 || fbRep.Typst.FormulaFallbacks < 1 {
		t.Fatalf("expected FormulaErrors/FormulaFallbacks >= 1, got %+v", fbRep)
	}

	// 4. 缺图真实错误即便在 FormulaFallback=true 下也不得被伪装为公式回退
	missMD := "![](does_not_exist_image.png)\n\n" + ultraMD
	missIn := filepath.Join(dir, "miss.md")
	_ = os.WriteFile(missIn, []byte(missMD), 0o600)
	missRep, missErr := runTypstMarkdownWorker(context.Background(), workerRequest{
		Input:   missIn,
		OutPDF:  filepath.Join(dir, "miss.pdf"),
		WorkDir: dir,
		Root:    filepath.Join(dir, "miss_root"),
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FormulaFallback: true}},
	}, nil, func(string) {}, func(string) {})
	if missErr == nil || missRep.Typst.ErrorCategory != "missing_input" {
		t.Fatalf("missing image must fail as missing_input even with FormulaFallback=true, got err=%v cat=%q", missErr, missRep.Typst.ErrorCategory)
	}
}

func findTypstBinForTest(t *testing.T) string {
	t.Helper()
	if b := os.Getenv("LIT_TYPST_BIN"); b != "" {
		return b
	}
	return os.Getenv("TYPST_BIN")
}
