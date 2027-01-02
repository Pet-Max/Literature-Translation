package typstconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestTypstBarsScriptsOperatornameAndSuperTerminator(t *testing.T) {
	t.Run("bars_non_rel_vs_rel", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			tex     string
			wantSub string
			banSub  string
		}{
			{"pipe_ord", `|x|_2`, `#math.class("normal", $ \| $)`, `∣`},
			{"vert_ord", `\vert x \vert^2`, `#math.class("normal", $ \| $)`, `∣`},
			{"lvert_rvert", `\lvert x \rvert_2`, `#math.class("closing", $ \| $)_`, `∣`},
			{"double_pipe_ord", `\|x\|_2^2`, `#math.class("normal", $ \‖ $)`, `∥`},
			{"Vert_ord", `\Vert x \Vert_2`, `#math.class("normal", $ \‖ $)`, `∥`},
			{"lVert_rVert", `\lVert x \rVert^2`, `#math.class("closing", $ \‖ $)^`, `∥`},
			{"mid_keeps_rel", `x \mid y`, `#math.class("relation", $ ∣ $)`, `\|`},
			{"parallel_keeps_rel", `x \parallel y`, `#math.class("relation", $ ∥ $)`, `\‖`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := Formula(tc.tex, false)
				if res.Kind != FormulaConverted {
					t.Fatalf("Formula(%q) failed: kind=%v reason=%s", tc.tex, res.Kind, res.Reason)
				}
				if !strings.Contains(res.Code, tc.wantSub) {
					t.Errorf("Formula(%q) = %q, want substring %q", tc.tex, res.Code, tc.wantSub)
				}
				if tc.banSub != "" && strings.Contains(res.Code, tc.banSub) {
					t.Errorf("Formula(%q) = %q, must not contain %q", tc.tex, res.Code, tc.banSub)
				}
			})
		}
	})

	t.Run("relation_and_attach_scripts", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			tex     string
			wantSub string
		}{
			{"rel_eq_scripts", `x =_a^b y`, `scripts(#math.class("relation", $ = $))^(b)_(a)`},
			{"rel_to_scripts", `A \to_f B`, `scripts(#math.class("relation", $ → $))_(f)`},
			{"overset_limits", `\overset{a}{X}`, `attach(limits(X), t: a)`},
			{"underset_limits", `\underset{x \to 0}{X}`, `attach(limits(X), b:`},
			{"stackrel_outer_sub", `\stackrel{\nabla}{\boldsymbol{\sigma}}_e`, `scripts(#math.class("relation", $ attach(limits(`},
			{"overset_outer_scripts", `\overset{a}{X}_i^j`, `scripts(attach(limits(X), t: a))^(j)_(i)`},
			{"overbrace_limits", `\overbrace{a+b}^{n}`, `limits(overbrace(`},
			{"underbrace_limits", `\underbrace{a+b}_{n}`, `limits(underbrace(`},
			{"non_atom_tr_br", `{a+b}_i^2`, `tr: 2, br: i`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := Formula(tc.tex, true)
				if res.Kind != FormulaConverted {
					t.Fatalf("Formula(%q) failed: kind=%v reason=%s", tc.tex, res.Kind, res.Reason)
				}
				if !strings.Contains(res.Code, tc.wantSub) {
					t.Errorf("Formula(%q) = %q, want substring %q", tc.tex, res.Code, tc.wantSub)
				}
			})
		}
		if res := Formula(`\overbrace{x}\limits^n`, true); res.Kind == FormulaConverted {
			t.Errorf(`\overbrace{x}\limits^n should fail to match KaTeX, got %q`, res.Code)
		}
	})

	t.Run("operatorname_generalized_and_scripts", func(t *testing.T) {
		for _, tex := range []string{
			`\operatorname{\color{red} Tr}(A)`,
			`\operatorname{I{\dot{\operatorname{f}}}}`,
			`\operatorname{\hat{L}}`,
			`\operatorname{\tilde{T}}`,
			`\operatorname{\mathrm{^b_i}}_{\hat{\mathrm{^{p}_{i}}}}`,
			`\operatorname{a_b}`,
			`\operatorname{a^b}`,
			`\operatorname{\overset{\cdot}{A}}`,
			`\operatorname{\underset{*}{B}}`,
			`\operatorname{\mathring{\mathrm{A}}}`,
		} {
			fr := Formula(tex, false)
			if fr.Kind != FormulaConverted || !strings.Contains(fr.Code, "op(upright(") {
				t.Errorf("Formula(%q) = (%v, %q, %q), want FormulaConverted op(upright(...))", tex, fr.Kind, fr.Code, fr.Reason)
			}
		}
		if fr := Formula(`\operatorname{\mathrm{Hom}}`, false); fr.Kind != FormulaConverted || fr.Code != `op("Hom")` {
			t.Errorf("expected fast path op(\"Hom\"), got %+v", fr)
		}
		if operatornameHasMathStyle(`a\_b`) || operatornameHasMathStyle(`a\^b`) {
			t.Errorf("escaped script chars inside operatorname must not trigger math subParse")
		}
		if fr := Formula(`\operatorname{\undefinedcmd}`, false); fr.Kind == FormulaConverted {
			t.Errorf("undefined command inside operatorname must still be rejected")
		}
	})

	t.Run("super_sub_statement_terminator", func(t *testing.T) {
		res, err := Convert("Different space, <sup>i</sup>.e., and H<sub>2</sub>.O.\n", DocOptions{
			Render: render.Options{NoCoverTitle: true},
		})
		if err != nil {
			t.Fatalf("Convert failed: %v", err)
		}
		if !strings.Contains(res.Typst, "#super[i];.e.,") || !strings.Contains(res.Typst, "#sub[2];.O.") {
			t.Fatalf("expected statement terminator after #super/#sub, got:\n%s", res.Typst)
		}
	})
}

func TestPUARejectedByFontCoverageAndIsolatedInTypst(t *testing.T) {
	face := FontFace{
		Family:        "MockSymbol",
		BoldVerified:  true,
		HasBold:       false,
		CoversRegular: func(r rune) bool { return true },
		CoversBold:    func(r rune) bool { return true },
	}
	stack := &FontStack{Faces: []FontFace{face}}
	if face.coversRegular('\uF603') || face.coversBold('\uE730') || stack.CoversRune('\uF603') {
		t.Fatal("PUA runes must never be reported as covered by FontFace or FontStack")
	}
	if got := escapeTypstMarkup("a\uF603b\uE730c"); got != "a□b□c" {
		t.Errorf("escapeTypstMarkup PUA = %q, want %q", got, "a□b□c")
	}
	res, err := Convert("Test PUA glyph a\uF603b and **\uE730** in prose.\n", DocOptions{
		Render:    render.Options{NoCoverTitle: true},
		FontStack: stack,
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if strings.ContainsRune(res.Typst, '\uF603') || strings.ContainsRune(res.Typst, '\uE730') {
		t.Errorf("Typst output still contains raw PUA runes")
	}
	if !strings.Contains(res.Typst, "a□b") {
		t.Errorf("Typst output missing neutral □ replacement")
	}
	if res.Stats.MissingGlyphCount < 2 {
		t.Errorf("MissingGlyphCount = %d, want >= 2 for PUA runes", res.Stats.MissingGlyphCount)
	}
	if strings.Contains(res.Typst, "#bstroke[□]") {
		t.Errorf("bold PUA rune must not be stroked via #bstroke[□]")
	}
}

func TestFitdispFallbackChunksAndMultiRowBlockFallback(t *testing.T) {
	md := strings.Join([]string{
		"$$",
		"a + b + c",
		"+ d + e",
		"$$",
		"",
		`$$\begin{align}`,
		`x_1 &= ` + strings.Repeat("a + ", 90) + `b \\`,
		`x_2 &= c + d`,
		`\end{align}$$`,
		"",
		`$$\begin{gather}`,
		strings.Repeat("p + ", 90) + `q \\`,
		`r + s`,
		`\end{gather}$$`,
		"",
	}, "\n")
	res, err := Convert(md, DocOptions{
		FormulaFallback: true,
		Render:          render.Options{NoCoverTitle: true},
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !strings.Contains(res.Typst, `line.clusters().chunks(6).map(ch => box(text(ch.join()))).join()`) {
		t.Fatalf("expected shared #litrawsrc helper to use chunks(6)")
	}
	if strings.Contains(res.Typst, `chunks(24)`) {
		t.Fatalf("unexpected oversized chunks(24) remaining in preamble")
	}
	if !strings.Contains(res.Typst, `<lit-disp-fallback>`) {
		t.Fatalf("expected dedicated <lit-disp-fallback> metadata in preamble")
	}
	wantRaw := typstStringPreserveLF("$$\na + b + c\n+ d + e\n$$")
	if !strings.Contains(res.Typst, ", raw: "+wantRaw+")") {
		t.Fatalf("expected #fitdisp raw argument to preserve LF:\nwant: %s", wantRaw)
	}

	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" {
		dir := t.TempDir()
		inPath := filepath.Join(dir, "fallback.typ")
		outPath := filepath.Join(dir, "fallback.pdf")
		if err := os.WriteFile(inPath, []byte(res.Typst), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(typstBin, "compile", inPath, outPath).CombinedOutput(); err != nil {
			t.Fatalf("typst compile failed for multi-row overflow fallback: %v\n%s", err, string(out))
		}
		// 验证两类超宽公式块（align 与 gather）各自精确输出 1 个 <lit-disp-fallback>（总计 2 个）
		evalOut, err := exec.Command(typstBin, "eval", "--format", "json", "query(<lit-disp-fallback>).len()", "--in", inPath).CombinedOutput()
		if err != nil {
			t.Fatalf("typst eval failed: %v\n%s", err, string(evalOut))
		}
		if strings.TrimSpace(string(evalOut)) != "2" {
			t.Fatalf("query(<lit-disp-fallback>).len() = %q, want 2 (1 per multi-row block)", strings.TrimSpace(string(evalOut)))
		}
	}
}

func TestTypstConvNotBarHlineFallbackAndOperatorNameText(t *testing.T) {
	// 1. \not | / \vert / \| / \Vert -> ∤ / ∦；普通范数 |x|_2 不得误套 scripts(...)
	for _, tc := range []struct {
		tex     string
		want    string
		notWant string
	}{
		{`\not |`, `∤`, ""},
		{`\not \vert`, `∤`, ""},
		{`\not \|`, `∦`, ""},
		{`\not \Vert`, `∦`, ""},
		{`|x|_2`, `_(2)`, `scripts(`},
	} {
		out := Formula(tc.tex, false).Code
		if !strings.Contains(out, tc.want) {
			t.Errorf("Formula(%q) = %q, want containing %q", tc.tex, out, tc.want)
		}
		if tc.notWant != "" && strings.Contains(out, tc.notWant) {
			t.Errorf("Formula(%q) = %q, unexpected %q", tc.tex, out, tc.notWant)
		}
	}

	// 2. \operatorname{\text{\textendash}} 与经过 texfix 归一后的 \operatorname{non\text{–}zero}
	// 均必须保留 op(upright(...)) 而不触发扩展字符或降级
	for _, tex := range []string{
		`\operatorname{\text{\textendash}}`,
		`\operatorname{non\text{–}zero}`,
	} {
		opRes := Formula(tex, false)
		if opRes.Kind != FormulaConverted || !strings.Contains(opRes.Code, `op(`) || !strings.Contains(opRes.Code, `–`) {
			t.Fatalf("Formula(%q) = %+v, want converted op(... – ...)", tex, opRes)
		}
	}

	// 3. 单行/多行环境下带前后 \hline 开启 FormulaFallback 时，\hline 必须全部收进 #alignrows / #fitdisprows 内部
	md := strings.Join([]string{
		`$$\begin{align}`,
		`\hline`,
		`a &= ` + strings.Repeat("x + ", 90) + `y \\`,
		`b &= z \\`,
		`\hline`,
		`\end{align}$$`,
		"",
		`$$\begin{gather}`,
		`\hline`,
		strings.Repeat("m + ", 90) + `n \\`,
		`\hline`,
		`\end{gather}$$`,
		"",
	}, "\n")
	res, err := Convert(md, DocOptions{
		FormulaFallback: true,
		Render:          render.Options{NoCoverTitle: true},
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	for _, line := range strings.Split(res.Typst, "\n") {
		if strings.HasPrefix(line, "#block(width: 100%, above: 0.15em") {
			t.Fatalf("trailing or leading \\hline leaked outside fallback box: %s", line)
		}
	}
	if !strings.Contains(res.Typst, "#alignrows((") || !strings.Contains(res.Typst, "#fitdisprows((") {
		t.Fatalf("expected both #alignrows and #fitdisprows wrapping \\hline environments")
	}

	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" {
		dir := t.TempDir()
		inPath := filepath.Join(dir, "hline_fallback.typ")
		outPath := filepath.Join(dir, "hline_fallback.pdf")
		if err := os.WriteFile(inPath, []byte(res.Typst), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(typstBin, "compile", inPath, outPath).CombinedOutput(); err != nil {
			t.Fatalf("typst compile failed for hline fallback: %v\n%s", err, string(out))
		}
		evalOut, err := exec.Command(typstBin, "eval", "--format", "json", "query(<lit-disp-fallback>).len()", "--in", inPath).CombinedOutput()
		if err != nil {
			t.Fatalf("typst eval failed: %v\n%s", err, string(evalOut))
		}
		if strings.TrimSpace(string(evalOut)) != "2" {
			t.Fatalf("query(<lit-disp-fallback>).len() = %q, want 2", strings.TrimSpace(string(evalOut)))
		}
	}
}
