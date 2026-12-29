package typstconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestKatexCharOKMatchesKaTeX01622Boundaries(t *testing.T) {
	// U+2018..U+2027 均被内嵌 KaTeX 0.16.22 词法器接受，不得误判为 FormulaRed。
	for r := rune(0x2018); r <= 0x2027; r++ {
		tex := "8.43^" + string(r)
		got := Formula(tex, false)
		if got.Kind != FormulaConverted {
			t.Errorf("U+%04X (%q) Formula(%q) = %v (%s), want FormulaConverted", r, string(r), tex, got.Kind, got.Reason)
		}
	}
	// U+2028 (Line Separator) 与 U+2029 (Paragraph Separator) 被 KaTeX 拒绝，必须继续判红。
	for _, r := range []rune{0x2028, 0x2029} {
		tex := "x^" + string(r)
		got := Formula(tex, false)
		if got.Kind != FormulaRed {
			t.Errorf("U+%04X Formula(%q) = %v, want FormulaRed", r, tex, got.Kind)
		}
	}
}

func TestEmbeddedMathFallbackClearsLegitSymbolsKeepsDirtyChars(t *testing.T) {
	md := "Symbols: ∗ ∼ ∀ ∃ ∅ ⋆ ∇ ⋮ and arrows → ⇒ ↔ and daggers † ‡ • … and checks ✓ ✗ ✔ ✘\n"
	res, err := Convert(md, DocOptions{
		Render:    render.Options{Title: "MathFallback", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !strings.Contains(res.Typst, `"New Computer Modern Math"`) || !strings.Contains(res.Typst, `"DejaVu Sans Mono"`) {
		t.Fatalf("preamble missing embedded New Computer Modern Math / DejaVu Sans Mono fallback")
	}
	if res.Stats.MissingGlyphCount != 0 {
		t.Fatalf("expected 0 missing glyphs for embedded math/check symbols, got %d (%v)", res.Stats.MissingGlyphCount, res.Stats.MissingGlyphSamples)
	}

	// 上游脏字符（☯ / U+FFFD / PUA）仍必须诚实计入缺字告警
	dirtyMD := "Dirty: ☯ \uFFFD \uF8E7\n"
	dirtyRes, err := Convert(dirtyMD, DocOptions{
		Render:    render.Options{Title: "DirtyFallback", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert dirty failed: %v", err)
	}
	if dirtyRes.Stats.MissingGlyphCount < 3 {
		t.Fatalf("expected >=3 missing glyphs for dirty chars, got %d (%v)", dirtyRes.Stats.MissingGlyphCount, dirtyRes.Stats.MissingGlyphSamples)
	}
}

func TestFitCodeSoftWrapVsUnbreakableOverflow(t *testing.T) {
	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" || !requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		t.Skip("Typst or required fonts unavailable")
	}
	// 长多词算法伪代码与纯中文无空格长注释（>120 字）：应按可折行字符类实测最宽不可折断词并软折行编译通过，不误触 LIT-CODE-OVERFLOW
	longPseudo := "```txt\n" +
		"12: In each iteration, compute residual r_k = b - A x_k in R^n, update search direction p_k = r_k + beta_k p_{k-1}, evaluate step size alpha_k = (r_k^T r_k) / (p_k^T A p_k), and write x_{k+1} = x_k + alpha_k p_k back to memory. 中文注释长短词混排检验。\n" +
		"// " + strings.Repeat("这是一段不含空格的中文算法注释，用于验证自动换行与标点混排不会误判溢出。", 5) + "\n" +
		"```\n"
	res, err := Convert(longPseudo, DocOptions{
		Render:    render.Options{Title: "LongPseudo", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert long pseudocode: %v", err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "pseudo.typ")
	out := filepath.Join(dir, "pseudo.pdf")
	if err := os.WriteFile(src, []byte(res.Typst), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(typstBin, "compile", src, out)
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("long multi-token pseudocode should compile cleanly, got err=%v\n%s", err, string(outBytes))
	}

	// 不可拆分的 300 连续无空格 ASCII 与 300 连续全角标点（Typst 不折行）：均须精确触发 LIT-CODE-OVERFLOW 且归属 #let fitcode(
	for _, tc := range []struct {
		name string
		line string
	}{
		{"ascii_unbreakable", strings.Repeat("A", 300)},
		{"fullwidth_punct_unbreakable", strings.Repeat("，", 300)},
	} {
		unbreakable := "```text\n" + tc.line + "\n```\n"
		badRes, err := Convert(unbreakable, DocOptions{
			Render:    render.Options{Title: tc.name, NoCoverTitle: true},
			FontStack: testFontStackForBold(),
		})
		if err != nil {
			t.Fatalf("Convert %s: %v", tc.name, err)
		}
		assertTypstPanicAtHelper(t, typstBin, badRes.Typst, "LIT-CODE-OVERFLOW", "#let fitcode(")
	}
}

func TestOperatornameWithMathFontCommands(t *testing.T) {
	cases := []struct {
		tex      string
		display  bool
		wantPart string
	}{
		{`\operatorname{\mathbb{E}} X = 0`, false, `op(upright(bb(E)))`},
		{`\operatorname*{\mathbb{E}}_{x \sim D} f(x)`, true, `limits(op(upright(bb(E))))`},
		{`\operatorname{\mathcal{L}}(x) + \operatorname{\mathbf{P}}(A)`, false, `cal(L)`},
		{`\operatorname{Var}(Z) = \operatorname{\mathbb{E}}(Z-\mu)^2`, false, `op("Var")`},
	}
	for _, tc := range cases {
		res := Formula(tc.tex, tc.display)
		if res.Kind != FormulaConverted {
			t.Errorf("Formula(%q) = %v (%s), want FormulaConverted", tc.tex, res.Kind, res.Reason)
			continue
		}
		if !strings.Contains(res.Code, tc.wantPart) {
			t.Errorf("Formula(%q).Code = %q, want substring %q", tc.tex, res.Code, tc.wantPart)
		}
	}
	// Real Typst compilation smoke check for op(upright(bb(E)))
	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		md := "Inline $\\operatorname{\\mathbb{E}} X = 0$ and display:\n\n$$\\operatorname*{\\mathbb{E}}_{x \\sim D} f(x) = \\operatorname{\\mathcal{L}}(x)$$\n"
		res, err := Convert(md, DocOptions{
			Render:    render.Options{Title: "OpMathFont", NoCoverTitle: true},
			FontStack: testFontStackForBold(),
		})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		dir := t.TempDir()
		src := filepath.Join(dir, "op.typ")
		out := filepath.Join(dir, "op.pdf")
		if err := os.WriteFile(src, []byte(res.Typst), 0o600); err != nil {
			t.Fatal(err)
		}
		if outBytes, err := exec.Command(typstBin, "compile", src, out).CombinedOutput(); err != nil {
			t.Fatalf("typst compile op(upright(bb(E))) failed: %v\n%s", err, string(outBytes))
		}
	}
}

func TestQendAndTextModeSuperscriptTypstConversion(t *testing.T) {
	piecewise := `f (A ^ {k}, B ^ {i}) = \left\{ \begin{array}{l l} 2 & B ^ {i} \text {is symmetric and A^{k} is positive} \\ 1 & \text {otherwise} \end{array} \right.\tag{A1}`
	qend := `\begin{array}{l} a + b \qquad \qend{array}\tag{5.16}`
	for _, tex := range []string{piecewise, qend} {
		md := "$$\n" + tex + "\n$$\n"
		res, err := Convert(md, DocOptions{Render: render.Options{Title: "TexRules", NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("Convert(%q) error: %v", tex, err)
		}
		if res.Stats.FormulaErrors != 0 || res.Stats.DisplayFormulas != 1 {
			t.Fatalf("Convert(%q) unexpected formula status: stats=%+v\ntypst:\n%s",
				tex, res.Stats, res.Typst)
		}
	}
	// 确认含下划线的文本/变量严格保原（escaped \_ 正常通过；未转义 model_v1 保原且不触发文本上标注入）
	escRes, err := Convert(`$\text{model\_v1} + x^{2}$`, DocOptions{Render: render.Options{Title: "KeepEsc", NoCoverTitle: true}})
	if err != nil || escRes.Stats.FormulaErrors != 0 || !strings.Contains(escRes.Typst, "model") {
		t.Fatalf("escaped model\\_v1 failed: err=%v stats=%+v typst=%s", err, escRes.Stats, escRes.Typst)
	}
	keepRes, err := Convert(`$\text{model_v1} + x^{2}$`, DocOptions{Render: render.Options{Title: "Keep", NoCoverTitle: true}})
	if err != nil || len(keepRes.Stats.TexFixes) != 0 || !strings.Contains(keepRes.Typst, "model_v1") {
		t.Fatalf("unescaped model_v1 was unexpectedly rewritten: err=%v stats=%+v typst=%s", err, keepRes.Stats, keepRes.Typst)
	}
}
