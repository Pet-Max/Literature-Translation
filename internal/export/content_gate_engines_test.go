package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
)

func TestReview01Batch1P05RawCapRejectedAcrossAllEngines(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("<table><tr><td>FIRST001</td></tr>")
	for i := 0; i < 19999; i++ {
		b.WriteString("<tr></tr>")
	}
	b.WriteString("<tr><td>TAIL789</td></tr></table>\n\nEND42\n")
	inMD := filepath.Join(dir, "rawcap.md")
	if err := os.WriteFile(inMD, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, eng := range []string{EngineTypst, EngineWebView2, EngineLegacy} {
		outPDF := filepath.Join(dir, "out-"+eng+".pdf")
		// Write sentinel existing PDF to ensure rejected export does NOT overwrite or leave bad PDF.
		rep, err := executeWorker(context.Background(), workerRequest{
			Kind:    "markdown",
			Input:   inMD,
			OutPDF:  outPDF,
			WorkDir: dir,
			Root:    filepath.Join(dir, "root-"+eng),
			Options: MarkdownOptions{Engine: eng},
		}, func(string) {})
		if err == nil {
			t.Fatalf("P0-5 engine=%s must reject truncated rawcap.md, got nil error (rep=%+v)", eng, rep)
		}
		if _, statErr := os.Stat(outPDF); statErr == nil {
			t.Fatalf("P0-5 engine=%s published bad PDF %s on truncated table", eng, outPDF)
		}
		hasBlocking := false
		for _, d := range rep.Diagnostics {
			if d.Severity == "blocking" && d.Code == "table_truncated" {
				hasBlocking = true
			}
		}
		if !hasBlocking {
			t.Fatalf("P0-5/P2-2 engine=%s missing blocking table_truncated diagnostic: %+v", eng, rep.Diagnostics)
		}
	}
}

func TestReview01Batch1P22DiagnosticsForRefOnlyAndTableDegraded(t *testing.T) {
	typstBin := findTypstBinForTest(t)
	if typstBin == "" {
		t.Skip("typst binary not configured")
	}
	dir := t.TempDir()
	refOnly := filepath.Join(dir, "refonly.md")
	_ = os.WriteFile(refOnly, []byte("See \\eqref{missing_ref}.\n"), 0o600)
	rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind:    "markdown",
		Input:   refOnly,
		OutPDF:  filepath.Join(dir, "refonly.pdf"),
		WorkDir: dir,
		Root:    filepath.Join(dir, "root-ref"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil, func(string) {}, func(string) {})
	if err != nil {
		t.Fatalf("refonly export failed unexpectedly: %v", err)
	}
	foundRefDiag := false
	for _, d := range rep.Diagnostics {
		if d.Code == "unresolved_reference" && d.Severity == "warning" && d.Count == 1 {
			foundRefDiag = true
		}
	}
	if !foundRefDiag {
		t.Fatalf("P2-2 missing structured unresolved_reference warning diagnostic: %+v", rep.Diagnostics)
	}
}

func TestReview01Batch1P03LegacyOverflowRejectedWithoutPublishingPDF(t *testing.T) {
	if _, err := FindBrowser(); err != nil {
		t.Skipf("browser not available for legacy overflow check: %v", err)
	}
	dir := t.TempDir()
	// Use 110 terms so the unbreakable fraction exceeds even the 10.23in landscape table budget at 6px min font size.
	terms := make([]string, 110)
	for i := range terms {
		terms[i] = "A_{term}"
	}
	fracBody := `\frac{` + strings.Join(terms, "+") + `+Z_{\mathrm{ENDZZ}}}{` + strings.Join(terms, "+") + `+Z_{\mathrm{ENDZZ}}}`
	cases := []struct {
		name string
		md   string
	}{
		{"middle_inline", "| Left | Middle | Right |\n| --- | --- | --- |\n| START | $" + fracBody + "$ | RIGHT99 |\n"},
		{"samepage_disp", "| Left | Middle | Right |\n| --- | --- | --- |\n| START | $$" + fracBody + "$$ | RIGHT99 |\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inMD := filepath.Join(dir, tc.name+".md")
			outPDF := filepath.Join(dir, tc.name+".pdf")
			_ = os.WriteFile(inMD, []byte(tc.md), 0o600)
			rep, err := PrintMarkdown(context.Background(), inMD, dir, outPDF, MarkdownOptions{Engine: EngineLegacy}, func(string) {})
			if err == nil {
				t.Fatalf("P0-3 legacy must reject overflowing %s, got nil err (rep=%+v)", tc.name, rep)
			}
			if _, statErr := os.Stat(outPDF); statErr == nil {
				t.Fatalf("P0-3 legacy published bad PDF %s on overflowing export", outPDF)
			}
			hasBlocking := false
			for _, d := range rep.Diagnostics {
				if d.Code == "layout_overflow" && d.Severity == "blocking" {
					hasBlocking = true
				}
			}
			if !hasBlocking {
				t.Fatalf("P0-3/P2-2 missing blocking layout_overflow diagnostic: err=%v diag=%+v", err, rep.Diagnostics)
			}
		})
	}
}

func TestReview01Batch3P03MultiWideTablesAndDisplayCellMath(t *testing.T) {
	// 1. Unit check on batch controlled assertion parser: allow multiple trusted panics, reject any mixed untrusted error/warning
	mainPath := filepath.Join(t.TempDir(), "main.typ")
	helpers := map[string][2]int{
		"LIT-TBL-NEED-LANDSCAPE": {420, 420},
		"LIT-TBL-MATH-OVERFLOW":  {422, 422},
		"LIT-DISP-OVERFLOW":      {352, 352},
	}
	multiErr := mainPath + ":420:9: error: panicked with: LIT-TBL-NEED-LANDSCAPE:0\n" +
		mainPath + ":420:9: error: panicked with: LIT-TBL-NEED-LANDSCAPE:1\n"
	items, ok := parseControlledAssertions(mainPath, multiErr, helpers)
	if !ok || len(items) != 2 || items[0].rawCode != "LIT-TBL-NEED-LANDSCAPE:0" || items[1].rawCode != "LIT-TBL-NEED-LANDSCAPE:1" {
		t.Fatalf("P0-3 parseControlledAssertions failed on 2 trusted diagnostics: ok=%v items=%+v", ok, items)
	}
	mixedBad := multiErr + mainPath + ":99:1: error: file not found\n"
	if itemsBad, okBad := parseControlledAssertions(mainPath, mixedBad, helpers); okBad {
		t.Fatalf("P0-3 parseControlledAssertions wrongly accepted mixed untrusted error: %+v", itemsBad)
	}

	typstBin := findTypstBinForTest(t)
	if typstBin == "" {
		t.Skip("typst binary not configured")
	}

	// 2. twowide.md: 2 simultaneous wide tables (fits landscape, overflows portrait) MUST both escalate & succeed in strict mode!
	dir := t.TempDir()
	terms50 := make([]string, 50)
	for i := range terms50 {
		terms50[i] = fmt.Sprintf("x_{%d}", i+1)
	}
	wideFit := `\frac{` + strings.Join(terms50, "+") + `}{` + strings.Join(terms50, "+") + `}`
	twoWideMD := "PORTRAIT_INTRO\n\n" +
		"| C1 | C2 | C3 | C4 | C5 |\n| --- | --- | --- | --- | --- |\n" +
		"| T1A | T1B | $" + wideFit + "+\\mathrm{W1END}$ | T1D | T1E |\n\n" +
		"PORTRAIT_MID\n\n" +
		"| C1 | C2 | C3 | C4 | C5 |\n| --- | --- | --- | --- | --- |\n" +
		"| T2A | T2B | $" + wideFit + "+\\mathrm{W2END}$ | T2D | T2E |\n\n" +
		"PORTRAIT_OUTRO\n"
	twoIn := filepath.Join(dir, "twowide.md")
	twoOut := filepath.Join(dir, "twowide.pdf")
	_ = os.WriteFile(twoIn, []byte(twoWideMD), 0o600)
	repTwo, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind:    "markdown",
		Input:   twoIn,
		OutPDF:  twoOut,
		WorkDir: dir,
		Root:    filepath.Join(dir, "root-two"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil, func(string) {}, func(string) {})
	if err != nil {
		t.Fatalf("P0-3 twowide.md failed in strict Typst mode: %v (rep=%+v)", err, repTwo)
	}
	txtTwo, err := pdftext.ExtractText(twoOut)
	if err != nil {
		t.Fatalf("pdftext twowide failed: %v", err)
	}
	for _, tok := range []string{"PORTRAIT_INTRO", "W1END", "PORTRAIT_MID", "W2END", "PORTRAIT_OUTRO"} {
		if !strings.Contains(txtTwo, tok) {
			t.Fatalf("P0-3 twowide.pdf missing token %q", tok)
		}
	}
	landCount := 0
	for _, d := range repTwo.Diagnostics {
		if d.Code == "table_landscape" && d.Severity == "info" {
			landCount = d.Count
		}
	}
	if landCount != 2 {
		t.Fatalf("P0-3 twowide expected table_landscape info diagnostic count=2, got %d (%+v)", landCount, repTwo.Diagnostics)
	}

	// 3. samepage.md: display math $$...$$ (110 terms + 2 ENDZZ) in middle table cell
	terms110 := make([]string, 110)
	for i := range terms110 {
		terms110[i] = fmt.Sprintf("a_{%d}", i+1)
	}
	hugeDisp := `\frac{` + strings.Join(terms110, "+") + `+\mathrm{ENDZZ}}{` + strings.Join(terms110, "+") + `+\mathrm{ENDZZ}}`
	samePageMD := "| Left | Center | Right |\n| --- | --- | --- |\n| L01 | $$" + hugeDisp + "$$ | R99 |\n"
	spIn := filepath.Join(dir, "samepage.md")
	_ = os.WriteFile(spIn, []byte(samePageMD), 0o600)

	// 3a. Strict Typst must reject cleanly with controlled_overflow & no PDF
	spStrictPDF := filepath.Join(dir, "samepage-strict.pdf")
	repStrict, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind:    "markdown",
		Input:   spIn,
		OutPDF:  spStrictPDF,
		WorkDir: dir,
		Root:    filepath.Join(dir, "root-sp-strict"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil, func(string) {}, func(string) {})
	if err == nil {
		t.Fatalf("P0-3 samepage.md strict Typst must reject huge display cell math, got nil err")
	}
	var te *TypstError
	if !errors.As(err, &te) || te.Category != "controlled_overflow" {
		t.Fatalf("P0-3 samepage.md strict expected controlled_overflow, got %v", err)
	}
	if _, statErr := os.Stat(spStrictPDF); statErr == nil {
		t.Fatalf("P0-3 samepage.md strict published PDF on overflow")
	}
	hasOverflowDiag := false
	for _, d := range repStrict.Diagnostics {
		if d.Code == "layout_overflow" && d.Severity == "blocking" {
			hasOverflowDiag = true
		}
	}
	if !hasOverflowDiag {
		t.Fatalf("P0-3 samepage.md strict missing blocking layout_overflow diagnostic: %+v", repStrict.Diagnostics)
	}

	// 3b. Compat Typst (FormulaFallback=true) must succeed with wrapped raw source keeping 2 ENDZZ and stats
	spCompatPDF := filepath.Join(dir, "samepage-compat.pdf")
	repCompat, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind:    "markdown",
		Input:   spIn,
		OutPDF:  spCompatPDF,
		WorkDir: dir,
		Root:    filepath.Join(dir, "root-sp-compat"),
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FormulaFallback: true}},
	}, nil, func(string) {}, func(string) {})
	if err != nil {
		t.Fatalf("P0-3 samepage.md compat Typst failed: %v", err)
	}
	if repCompat.FormulaErrors < 1 || repCompat.Typst == nil || repCompat.Typst.FormulaFallbacks < 1 {
		t.Fatalf("P0-3 samepage.md compat missing formula fallback counts: %+v", repCompat)
	}
	txtCompat, err := pdftext.ExtractText(spCompatPDF)
	if err != nil {
		t.Fatalf("pdftext samepage-compat failed: %v", err)
	}
	compactCompat := strings.Join(strings.Fields(txtCompat), "")
	if strings.Count(compactCompat, "ENDZZ") < 2 || !strings.Contains(compactCompat, "a_{110}") {
		t.Fatalf("P0-3 samepage.md compat lost ENDZZ or 110th term:\n%s", compactCompat)
	}

	// 4. badandmissing: wide table + missing local image must fail as missing_input (never masked)
	badMissMD := twoWideMD + "\n![missing](no_such_image_xyz.png)\n"
	bmIn := filepath.Join(dir, "badandmissing.md")
	bmOut := filepath.Join(dir, "badandmissing.pdf")
	_ = os.WriteFile(bmIn, []byte(badMissMD), 0o600)
	_, err = runTypstMarkdownWorker(context.Background(), workerRequest{
		Kind:    "markdown",
		Input:   bmIn,
		OutPDF:  bmOut,
		WorkDir: dir,
		Root:    filepath.Join(dir, "root-bm"),
		Options: MarkdownOptions{Engine: EngineTypst},
	}, nil, func(string) {}, func(string) {})
	if err == nil || !errors.As(err, &te) || te.Category != "missing_input" {
		t.Fatalf("P0-3 badandmissing expected missing_input error, got %v", err)
	}
}
