package export

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

// 文字边界门禁：公式内文字越界没有可补换行机会的纯文本长串，维持受控拒绝；
// 纯文本里的无空白长串（如 OCR 丢失空格的标签）由两遍法补换行机会后重排导出。
func TestTypstRejectsClippedText(t *testing.T) {
	requireTypstTestBin(t)
	longWord := strings.Repeat("ConcatenatedLabel", 45)
	for _, tc := range []struct {
		name     string
		md       string
		fallback bool
		rescued  bool // 两遍法可救：导出成功并带 info 诊断
	}{
		{"unbroken-word", "> " + longWord + "\n", false, true},
		{"inline-math-text", "> Start $x + \\text{" + strings.Repeat("extended explanatory label ", 18) + "} = y$ end.\n", false, false},
		{"inline-math-text-with-formula-fallback", "> Start $x + \\text{" + strings.Repeat("extended explanatory label ", 18) + "} = y$ end.\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			input, output := filepath.Join(dir, "input.md"), filepath.Join(dir, "output.pdf")
			if err := os.WriteFile(input, []byte(tc.md), 0o600); err != nil {
				t.Fatal(err)
			}
			rep, err := PrintMarkdown(context.Background(), input, dir, output, MarkdownOptions{
				Engine: EngineTypst, Render: render.Options{TOC: false}, Typst: &TypstOptions{FormulaFallback: tc.fallback},
			}, nil)
			if tc.rescued {
				if err != nil || hasBlocking(rep) {
					t.Fatalf("纯文本长串补换行机会后应导出成功: report=%+v error=%v", rep, err)
				}
				if d := findDiagnostic(rep, "layout_break_opportunities"); d == nil || d.Severity != "info" {
					t.Fatalf("应有一条 info 级 layout_break_opportunities: %+v", rep.Diagnostics)
				}
				text, e := pdftext.ExtractText(output)
				// 文字层在换行处有零宽字符与换行符，去掉后应仍是完整长串
				squashed := strings.Map(func(r rune) rune {
					if r == '\u200B' || r == '\n' || r == '\r' || r == ' ' {
						return -1
					}
					return r
				}, text)
				if e != nil || !strings.Contains(squashed, longWord) {
					t.Fatalf("成品文字层应保留完整长串: %v %q", e, text)
				}
				return
			}
			var te *TypstError
			if !errors.As(err, &te) || te.Category != "controlled_overflow" || !te.AllowManualRetry {
				t.Fatalf("clipped text must be rejected with manual retry available, report=%+v error=%v", rep, err)
			}
			found := false
			for _, d := range rep.Diagnostics {
				found = found || d.Code == "layout_overflow" && d.Severity == "blocking"
			}
			if !found || rep.FormulaErrorsKnown {
				t.Fatalf("rejection must retain blocking diagnostic and unknown final formula count, report=%+v", rep)
			}
			if _, statErr := os.Stat(output); !os.IsNotExist(statErr) {
				t.Fatalf("clipped staging PDF must be removed, stat error=%v", statErr)
			}
		})
	}
}

func TestTypstTextBoundsFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		name, category string
		failure        error
		retry          bool
		cancelParent   bool
	}{
		{"overflow", "controlled_overflow", &pdftext.TextBoundsError{Page: 2, Overflow: 4}, true, false},
		{"unreadable", "compile_crash_or_bad_pdf", errors.New("synthetic PDF inspection failure"), true, false},
		{"canceled", "canceled_or_guard", context.Canceled, false, false},
		{"deadline", "compile_timeout", context.DeadlineExceeded, true, false},
		{"parent-canceled", "canceled_or_guard", errors.New("inspection interrupted"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeTypstForLandscape(t, nil, typstCmdResult{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			typstCheckTextBounds = func(context.Context, string) error {
				if tc.cancelParent {
					cancel()
				}
				return tc.failure
			}
			dir := t.TempDir()
			input, output := filepath.Join(dir, "input.md"), filepath.Join(dir, "output.pdf")
			if err := os.WriteFile(input, []byte("Synthetic ordinary prose."), 0o600); err != nil {
				t.Fatal(err)
			}
			var rep ExportReport
			_, err := runTypstMarkdownWorker(ctx, workerRequest{
				Kind: "markdown", Input: input, OutPDF: output, Root: dir, WorkDir: dir,
				Options: MarkdownOptions{Engine: EngineTypst},
			}, &rep, func(string) {}, func(string) {})
			var te *TypstError
			cause := tc.failure
			if tc.cancelParent {
				cause = context.Canceled
			}
			if !errors.As(err, &te) || te.Category != tc.category || te.AllowManualRetry != tc.retry || !errors.Is(err, cause) {
				t.Fatalf("unexpected error classification, %v", err)
			}
			if _, statErr := os.Stat(output); !os.IsNotExist(statErr) {
				t.Fatalf("failed inspection must remove staging PDF, %v", statErr)
			}
		})
	}
}

func TestTypstAcceptsWrappedProseAndScientificNotation(t *testing.T) {
	requireTypstTestBin(t)
	dir := t.TempDir()
	input, output := filepath.Join(dir, "input.md"), filepath.Join(dir, "output.pdf")
	md := "# Synthetic document\n\n> " + strings.Repeat("Ordinary prose can wrap across lines. ", 45) +
		"\n\nScientific notation $r_s$, $\\Omega$, $\\frac{x^2}{y_1}$ and $\\text{short label}$.\n\nEND-OF-SYNTHETIC-DOCUMENT\n"
	if err := os.WriteFile(input, []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrintMarkdown(context.Background(), input, dir, output, MarkdownOptions{Engine: EngineTypst}, nil); err != nil {
		t.Fatalf("wrapped prose and valid notation must still export, %v", err)
	}
}
