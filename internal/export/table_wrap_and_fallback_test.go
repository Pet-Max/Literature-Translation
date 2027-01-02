package export

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestTwoColumnBlockquoteMathTableMultiPass(t *testing.T) {
	if _, err := FindBrowser(); err != nil {
		t.Skipf("browser not available: %v", err)
	}
	dir := t.TempDir()
	// 正例：双栏中同时存在正文宽数学表与 blockquote 内 8 列科学计数法数学表，
	// 多轮 prepareForPrint() 必须清掉 ktx-wrap 后重测，不得因宽度误判撑破双栏。
	rows := []string{
		"| Scheme | N=16 | N=32 | N=64 | N=128 | N=256 | N=512 | N=1024 |",
		"| --- | --- | --- | --- | --- | --- | --- | --- |",
		`| MethodA | 0.171364 | 0.073171 | 0.019213 | 0.004800 | 0.001308 | 0.000348 | $8.994 \times 10^{-5}$ |`,
		`| MethodB | 0.113706 | 0.025652 | 0.005504 | 0.001301 | 0.000316 | $7.790 \times 10^{-5}$ | $1.932 \times 10^{-5}$ |`,
	}
	var qRows []string
	for _, r := range rows {
		qRows = append(qRows, "> "+r)
	}
	md := "# Two-Column Table Test\n\n" +
		strings.Join(rows, "\n") + "\n\n" +
		strings.Join(qRows, "\n") + "\n"

	inMD := filepath.Join(dir, "twocol_tbl.md")
	outPDF := filepath.Join(dir, "twocol_tbl_legacy.pdf")
	if err := os.WriteFile(inMD, []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := PrintMarkdown(context.Background(), inMD, dir, outPDF, MarkdownOptions{
		Engine: EngineLegacy,
		Render: render.Options{TwoColumn: true},
	}, func(string) {})
	if err != nil {
		t.Fatalf("expected two-column blockquote math table to export cleanly, got err=%v rep=%+v", err, rep)
	}
	for _, d := range rep.Diagnostics {
		if d.Code == "layout_overflow" {
			t.Fatalf("unexpected layout_overflow diagnostic: %+v", d)
		}
	}

	// 反例：不可折行超长行间分式即使晋升横页缩至 6px 仍越界，必须明确拒绝而非放行裁剪成品
	terms := make([]string, 110)
	for i := range terms {
		terms[i] = "A_{term}"
	}
	fracBody := `\frac{` + strings.Join(terms, "+") + `+Z_{\mathrm{ENDZZ}}}{` + strings.Join(terms, "+") + `+Z_{\mathrm{ENDZZ}}}`
	badMD := "# Two-Column Overflow Guard\n\n> | A | B | C |\n> | --- | --- | --- |\n> | START | $$" + fracBody + "$$ | RIGHT99 |\n"
	badIn := filepath.Join(dir, "twocol_bad.md")
	badOut := filepath.Join(dir, "twocol_bad_legacy.pdf")
	_ = os.WriteFile(badIn, []byte(badMD), 0o600)
	badRep, badErr := PrintMarkdown(context.Background(), badIn, dir, badOut, MarkdownOptions{
		Engine: EngineLegacy,
		Render: render.Options{TwoColumn: true},
	}, func(string) {})
	if badErr == nil {
		t.Fatalf("expected layout_overflow rejection on unbreakable wide formula in twocol table, got nil err (rep=%+v)", badRep)
	}
	hasOverflow := false
	for _, d := range badRep.Diagnostics {
		if d.Code == "layout_overflow" && d.Severity == "blocking" {
			hasOverflow = true
		}
	}
	if !hasOverflow {
		t.Fatalf("missing blocking layout_overflow diagnostic: err=%v diag=%+v", badErr, badRep.Diagnostics)
	}
}

func TestSourceDamageDetectsDELAndC1ControlChars(t *testing.T) {
	md := "First line with DEL\x7f and C1\u0083 control chars.\n"
	if !hasPotentialSourceDamage(md) {
		t.Fatal("hasPotentialSourceDamage missed DEL/C1 control chars")
	}
	dmg := inspectUpstreamSourceDamage(md)
	if dmg.CtrlCount != 2 {
		t.Fatalf("CtrlCount = %d, want 2 (samples=%v)", dmg.CtrlCount, dmg.CoordSamples)
	}
	joined := strings.Join(dmg.CoordSamples, "; ")
	if !strings.Contains(joined, "U+007F") || !strings.Contains(joined, "U+0083") {
		t.Fatalf("expected U+007F and U+0083 in samples, got %q", joined)
	}
}

func TestTypstDispFallbackAccounting(t *testing.T) {
	md := "# Title\n\n$$a + b = c$$\n"
	t.Run("disp-fallbacks-counted-in-report", func(t *testing.T) {
		_ = fakeTypstForLandscape(t, nil, typstCmdResult{stdout: "[0,0,[],2]"})
		dir := t.TempDir()
		in := filepath.Join(dir, "disp.md")
		if err := os.WriteFile(in, []byte(md), 0o600); err != nil {
			t.Fatal(err)
		}
		var warns []string
		rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
			Input: in, OutPDF: filepath.Join(dir, "disp.pdf"), WorkDir: dir, Root: filepath.Join(dir, "root"),
			Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti", FormulaFallback: true}},
		}, nil, func(w string) { warns = append(warns, w) }, func(string) {})
		if err != nil {
			t.Fatalf("export failed: %v", err)
		}
		if rep.FormulaErrors != 2 || !rep.FormulaErrorsKnown {
			t.Fatalf("FormulaErrors=%d Known=%v, want 2 true", rep.FormulaErrors, rep.FormulaErrorsKnown)
		}
		if rep.Typst == nil || rep.Typst.FormulaFallbacks != 2 {
			t.Fatalf("Typst.FormulaFallbacks=%+v, want 2", rep.Typst)
		}
		if !strings.Contains(strings.Join(warns, "\n"), "过宽公式降级导出") {
			t.Fatalf("expected overflow fallback warning, got %v", warns)
		}
	})

	t.Run("eval-failure-marks-formula-errors-unknown-under-fallback", func(t *testing.T) {
		_ = fakeTypstForLandscape(t, nil, typstCmdResult{stderr: "eval failed", err: errors.New("exit 1")})
		dir := t.TempDir()
		in := filepath.Join(dir, "disp.md")
		if err := os.WriteFile(in, []byte(md), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
			Input: in, OutPDF: filepath.Join(dir, "disp.pdf"), WorkDir: dir, Root: filepath.Join(dir, "root"),
			Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti", FormulaFallback: true}},
		}, nil, func(string) {}, func(string) {})
		if err != nil {
			t.Fatalf("export failed: %v", err)
		}
		if rep.FormulaErrorsKnown {
			t.Fatalf("expected FormulaErrorsKnown=false when eval fails under FormulaFallback")
		}
	})
}
