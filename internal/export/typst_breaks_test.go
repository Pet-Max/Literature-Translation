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
	"literature-translation/internal/typstconv"
)

const breaksLongToken = "AlphaBetaGammaDeltaEpsilonZetaEtaThetaIotaKappaLambdaMuNuXiOmicronPiRhoSigmaTau"

// breaksEvery 与 typstconv 的约定一致：每 BreakEveryChars 个字符插入一个 U+200B。
func breaksEvery(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i += typstconv.BreakEveryChars {
		if i > 0 {
			b.WriteString("\u200B")
		}
		end := i + typstconv.BreakEveryChars
		if end > len(s) {
			end = len(s)
		}
		b.WriteString(s[i:end])
	}
	return b.String()
}

// 只有 AST 纯文本节点里的独立长串被补换行机会；DOI、邮箱、路径、裸域名、十六进制摘要、
// 数学公式、行内代码、代码块、链接目标与更长记号的一部分均保持原样，且不受正文中的 $、"、` 干扰。
func TestTypstASTBreakOpportunities(t *testing.T) {
	mathTok := strings.Repeat("a", 36)
	rawTok := strings.Repeat("b", 36)
	linkDestTok := strings.Repeat("c", 36)
	fenceTok := strings.Repeat("d", 36)
	doi := "10.1234/" + strings.Repeat("f", 30)
	mail := strings.Repeat("g", 30) + "@example.org"
	bareDomain := "sub." + strings.Repeat("m", 24) + ".org"
	uncPath := `\\server\` + strings.Repeat("n", 24)
	hexHash := "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4"

	md := "Price is \\$50 and 12\" wafer with \\` tick.\n\n" +
		"Label3." + breaksLongToken + " END1\n\n" +
		"**" + breaksLongToken + "**\n\n" +
		"DOI " + doi + "\n\nMail " + mail + "\n\n" +
		"Domain " + bareDomain + "\n\nPath " + uncPath + "\n\nHash " + hexHash + "\n\n" +
		"$ x + " + mathTok + " $\n\n" +
		"`" + rawTok + "`\n\n" +
		"[k](https://example.org/" + linkDestTok + ")\n\n" +
		"```txt\n" + fenceTok + "\n```\n\n" +
		"Prefix" + breaksLongToken + "Suffix " + breaksLongToken + " short" + breaksLongToken + "\n"

	breakTokens := typstconv.CollectBreakTokens([]string{
		breaksLongToken, doi, mail, bareDomain, uncPath, hexHash,
		mathTok, rawTok, linkDestTok, fenceTok,
		"https://" + strings.Repeat("h", 30),
		"WWW." + strings.Repeat("i", 30),
		"(www." + strings.Repeat("j", 30) + ".org).",
		"(" + bareDomain + "),",
		"shorttoken",
	})
	if breakTokens[bareDomain] || breakTokens[hexHash] || breakTokens[strings.Repeat("i", 30)] || breakTokens[strings.Repeat("j", 30)] || breakTokens[strings.Repeat("n", 24)] {
		t.Fatalf("应排除裸域名、十六进制摘要、WWW.、带括号标点域名与反斜杠路径: %+v", breakTokens)
	}

	res, err := typstconv.Convert(md, typstconv.DocOptions{
		Render:      render.Options{NoCoverTitle: true},
		BreakTokens: breakTokens,
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	// 三处独立纯文本长串（普通段落、加粗段落、混合行中独立词）被改写；
	// 嵌在更长记号里、以及数学/代码/链接目标中的长串保持原样。
	if res.Stats.BreakOpportunitiesInserted != 3 {
		t.Fatalf("插入 %d 处，应为 3 处:\n%s", res.Stats.BreakOpportunitiesInserted, res.Typst)
	}
	broken := breaksEvery(breaksLongToken)
	if got := strings.Count(res.Typst, broken); got != 3 {
		t.Fatalf("改写后长串出现 %d 次，应为 3 次", got)
	}
	for _, untouched := range []string{mathTok, rawTok, linkDestTok, fenceTok, hexHash} {
		if strings.Contains(res.Typst, breaksEvery(untouched)) {
			t.Fatalf("非纯文本或排除类记号 %q 不应被插入零宽字符", untouched)
		}
	}
	if !strings.Contains(res.Typst, "Prefix"+breaksLongToken+"Suffix") || !strings.Contains(res.Typst, "short"+breaksLongToken) {
		t.Fatalf("更长字母数字串的一部分不应被拆分")
	}
}

// fakeTypstForBreaks 用替身替换 Typst 子进程与两处门禁：compile 写出最小 PDF 并记录
// 参数与当时的 main.typ；typstCheckTextBounds 由 gate 决定每次调用的结论；
// typstOverflowRuns 返回 runs。返回 compile 调用记录的访问器。
func fakeTypstForBreaks(t *testing.T, gate func(call int) error, runs []pdftext.OverflowRun, compileRes func(call int) (typstCmdResult, bool)) func() [][]string {
	t.Helper()
	origRun, origPages, origVerify, origBounds, origRuns := typstRunCmdFn, typstPageCount, typstVerifyFn, typstCheckTextBounds, typstOverflowRuns
	t.Cleanup(func() {
		typstRunCmdFn, typstPageCount, typstVerifyFn, typstCheckTextBounds, typstOverflowRuns = origRun, origPages, origVerify, origBounds, origRuns
	})
	fakeBin := filepath.Join(t.TempDir(), "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	typstPageCount = func(context.Context, string) (int, error) { return 1, nil }
	typstOverflowRuns = func(context.Context, string) ([]pdftext.OverflowRun, error) { return runs, nil }
	gateCalls := 0
	typstCheckTextBounds = func(_ context.Context, _ string) error {
		gateCalls++
		return gate(gateCalls)
	}
	var records [][]string
	typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
		if len(args) == 0 {
			return typstCmdResult{}
		}
		switch args[0] {
		case "fonts":
			return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
		case "compile":
			rec := append([]string(nil), args...)
			if b, err := os.ReadFile(args[len(args)-2]); err == nil {
				rec = append(rec, string(b))
			}
			records = append(records, rec)
			if compileRes != nil {
				if res, override := compileRes(len(records)); override {
					if res.err == nil {
						_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
					}
					return res
				}
			}
			_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
			return typstCmdResult{}
		case "eval":
			return typstCmdResult{stdout: "[0,0,[],0]"}
		}
		return typstCmdResult{}
	}
	return func() [][]string { return records }
}

func runBreaksExport(t *testing.T, md string) (ExportReport, []string, error) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "doc.md")
	if err := os.WriteFile(in, []byte(md), 0o600); err != nil {
		t.Fatal(err)
	}
	var warns []string
	rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
		Input: in, OutPDF: filepath.Join(dir, "doc.pdf"), WorkDir: dir, Root: filepath.Join(dir, "root"),
		Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
	}, nil, func(msg string) { warns = append(warns, msg) }, func(string) {})
	return rep, warns, err
}

var errBoundsGeneric = errors.New("generic bounds failure")

func TestTypstSecondPassWithStubs(t *testing.T) {
	overflow := &pdftext.TextBoundsError{Page: 1, Overflow: 5.22}
	eligible := []pdftext.OverflowRun{{Tokens: []string{breaksLongToken}}}
	md := "Label3." + breaksLongToken + " END42.\n\n正文继续。\n"
	cases := []struct {
		name       string
		gate       func(call int) error
		runs       []pdftext.OverflowRun
		compileRes func(call int) (typstCmdResult, bool)
		wantOK     bool
		wantComp   int
		wantBreaks int
		wantCat    string
	}{
		{"refused-then-passes", func(c int) error {
			if c == 1 {
				return overflow
			}
			return nil
		}, eligible, nil, true, 2, 1, ""},
		{"no-eligible-token", func(c int) error {
			if c == 1 {
				return overflow
			}
			return nil
		}, []pdftext.OverflowRun{{Tokens: []string{"x", "+", "shortwordtoken"}}}, nil, false, 1, 0, "controlled_overflow"},
		{"no-runs", func(c int) error {
			if c == 1 {
				return overflow
			}
			return nil
		}, nil, nil, false, 1, 0, "controlled_overflow"},
		{"second-pass-still-refused", func(c int) error { return overflow }, eligible, nil, false, 2, 0, "controlled_overflow"},
		{"second-compile-fails", func(c int) error {
			if c == 1 {
				return overflow
			}
			return nil
		}, eligible, func(c int) (typstCmdResult, bool) {
			if c == 2 {
				return typstCmdResult{stderr: "error: simulated", err: errors.New("exit 1")}, true
			}
			return typstCmdResult{}, false
		}, false, 2, 0, "controlled_overflow"},
		{"second-compile-stderr-warning", func(c int) error {
			if c == 1 {
				return overflow
			}
			return nil
		}, eligible, func(c int) (typstCmdResult, bool) {
			if c == 2 {
				return typstCmdResult{stderr: "warning: font fallback used"}, true
			}
			return typstCmdResult{}, false
		}, false, 2, 0, "controlled_overflow"},
		{"second-compile-unknown-font-stdout", func(c int) error {
			if c == 1 {
				return overflow
			}
			return nil
		}, eligible, func(c int) (typstCmdResult, bool) {
			if c == 2 {
				return typstCmdResult{stdout: "warning: unknown font family: MissingFont"}, true
			}
			return typstCmdResult{}, false
		}, false, 2, 0, "controlled_overflow"},
		{"non-overflow-refusal-not-retried", func(c int) error { return errBoundsGeneric }, eligible, nil, false, 1, 0, "compile_crash_or_bad_pdf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			records := fakeTypstForBreaks(t, tc.gate, tc.runs, tc.compileRes)
			rep, warns, err := runBreaksExport(t, md)
			if (err == nil) != tc.wantOK {
				t.Fatalf("err = %v, want ok=%v (diag=%+v)", err, tc.wantOK, rep.Diagnostics)
			}
			if len(records()) != tc.wantComp {
				t.Fatalf("compile 调用 %d 次，应为 %d 次", len(records()), tc.wantComp)
			}
			if tc.wantComp == 2 {
				a, b := records()[0], records()[1]
				if len(a) < 2 || len(b) < 2 || strings.Join(a[:len(a)-1], " ") != strings.Join(b[:len(b)-1], " ") {
					t.Fatalf("第二次编译命令应与第一次完全相同:\n%v\n%v", a, b)
				}
				src1, src2 := a[len(a)-1], b[len(b)-1]
				if !strings.Contains(src1, breaksLongToken) || strings.Contains(src1, "\u200B") {
					t.Fatalf("首轮源码应仍含原串且无零宽字符")
				}
				if !strings.Contains(src2, breaksEvery(breaksLongToken)) {
					t.Fatalf("第二轮源码应含补了换行机会的串:\n%q", src2)
				}
			}
			d := findDiagnostic(rep, "layout_break_opportunities")
			if tc.wantBreaks == 0 && d != nil {
				t.Fatalf("不应有 layout_break_opportunities 诊断: %+v", d)
			}
			if tc.wantBreaks > 0 {
				if d == nil || d.Count != tc.wantBreaks || d.Severity != "info" {
					t.Fatalf("应有一条 info 级 layout_break_opportunities: %+v", rep.Diagnostics)
				}
				if !strings.Contains(strings.Join(warns, "\n"), "补换行机会") {
					t.Fatalf("两遍法重排通过时应同步记录日志提示: warns=%v", warns)
				}
			}
			if tc.wantCat != "" {
				var te *TypstError
				if !errors.As(err, &te) || te.Category != tc.wantCat {
					t.Fatalf("错误类别 = %v，应为 %s", err, tc.wantCat)
				}
			}
		})
	}
}

// 真实 Typst：无空格长串表题首轮越界被拒，补换行机会后重编译通过，文字层仅多出零宽字符；
// 代码跨度里的长串按结构规则不补换行机会，维持受控拒绝；行内公式越界没有可补的纯文本，维持受控拒绝。
func TestTypstTwoPassBreakOpportunitiesReal(t *testing.T) {
	requireRealTypstSongti(t)
	squash := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == 0x200B {
				return -1
			}
			return r
		}, s)
	}
	export := func(t *testing.T, name, md string) (ExportReport, string, error) {
		t.Helper()
		dir := t.TempDir()
		in, out := filepath.Join(dir, name+".md"), filepath.Join(dir, name+".pdf")
		if err := os.WriteFile(in, []byte(md), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := PrintMarkdown(context.Background(), in, dir, out, MarkdownOptions{
			Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}, Render: render.Options{},
		}, nil)
		if errors.Is(err, ErrMemoryGuard) {
			t.Skipf("host low on commit memory, worker guard aborted: %v", err)
		}
		return rep, out, err
	}
	glued := breaksLongToken + breaksLongToken

	t.Run("glued-caption", func(t *testing.T) {
		rep, out, err := export(t, "glued", "# 标题\n\nPrice is \\$50 and 12\" wafer.\n\nTable3."+glued+" END42.\n\n正文继续 END43。\n")
		if err != nil {
			t.Fatalf("补换行机会后应导出成功: %v (diag=%+v)", err, rep.Diagnostics)
		}
		if d := findDiagnostic(rep, "layout_break_opportunities"); d == nil || d.Count != 1 || d.Severity != "info" || hasBlocking(rep) {
			t.Fatalf("应恰有一条 info 级 layout_break_opportunities 且无 blocking: %+v", rep.Diagnostics)
		}
		text, err := pdftext.ExtractText(out)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(squash(text), "Table3."+glued+"END42") || !strings.Contains(squash(text), "正文继续END43") {
			t.Fatalf("成品文字层应保留全部字符: %q", text)
		}
		if !strings.Contains(text, "\u200B") {
			t.Fatalf("成品文字层应含零宽换行机会: %q", text)
		}
	})

	t.Run("code-span-still-refused", func(t *testing.T) {
		// 代码跨度属于原始文本：长串不可见地拆开会改变代码含义，两遍法按结构规则排除，维持原有拒绝。
		rep, out, err := export(t, "code", "# 标题\n\nTable3. `"+glued+"` END42.\n\n正文继续 END43。\n")
		var te *TypstError
		if !errors.As(err, &te) || te.Category != "controlled_overflow" {
			t.Fatalf("代码跨度内的长串不补换行机会，应维持受控拒绝: %v (diag=%+v)", err, rep.Diagnostics)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Fatalf("受控越界不得留下成品: %v", statErr)
		}
	})

	t.Run("formula-overflow-still-refused", func(t *testing.T) {
		terms := strings.Repeat("A_{term}+", 34) + "A_{term}+\\mathrm{ENDZZ}"
		source := "> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | $$\\frac{" + terms + "}{" + terms + "}$$ | RIGHTOVERFLOW |\n>\n> After quote END42\n"
		rep, out, err := export(t, "formula", source)
		var te *TypstError
		if !errors.As(err, &te) || te.Category != "controlled_overflow" {
			t.Fatalf("公式字形越界没有可补的纯文本长串，应维持受控拒绝: %v (diag=%+v)", err, rep.Diagnostics)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Fatalf("受控越界不得留下成品: %v", statErr)
		}
		if findDiagnostic(rep, "layout_break_opportunities") != nil {
			t.Fatalf("公式越界无可补的长串，不应记录诊断: %+v", rep.Diagnostics)
		}
	})
}
