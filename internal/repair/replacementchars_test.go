package repair

import (
	"strings"
	"testing"
)

// replacementAnchor 是 replacementAnchorStatus 的两值简化形态，仅供测试断言锚定结果。
func replacementAnchor(orig string, before, after []string, wantRunes int) (string, bool) {
	mid, ok, _ := replacementAnchorStatus(orig, before, after, wantRunes)
	return mid, ok
}

// 恢复结果落在 GFM 管道表格行内（含表头、多行数据行、引用块表格与单列表格）时，
// 正文中的 | 写成 \|，行内数学区中的 | 写成 \vert；表格之外的原样写回不受影响。
func TestReplacementCharsPipeInsideTableRow(t *testing.T) {
	orig := "alpha beta gamma | delta epsilon"
	table := "| alpha beta | gamma \uFFFD delta epsilon |\n|---|---|\n| row1 | v1 |\n| alpha beta | gamma \uFFFD delta epsilon |\n"
	res, err := Calibrate(table, orig, Options{Spelling: false, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	wantTable := "| alpha beta | gamma \\| delta epsilon |\n|---|---|\n| row1 | v1 |\n| alpha beta | gamma \\| delta epsilon |\n"
	if res.Text != wantTable {
		t.Fatalf("table after recovery = %q, want %q", res.Text, wantTable)
	}
	// 引用块内表格 + 单列表格 + 行内数学区中的 | → \vert（避免 \| 在 KaTeX/Typst 中渲染为双竖线范数）
	quoted := "> | Col |\n> | --- |\n> | row1 |\n> | alpha beta $gamma \uFFFD delta$ epsilon |\n"
	qRes, err := Calibrate(quoted, orig, Options{Spelling: false, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate(quoted) failed: %v", err)
	}
	wantQuoted := "> | Col |\n> | --- |\n> | row1 |\n> | alpha beta $gamma \\vert delta$ epsilon |\n"
	if qRes.Text != wantQuoted {
		t.Fatalf("quoted table math after recovery = %q, want %q", qRes.Text, wantQuoted)
	}
	plain, err := Calibrate("alpha beta gamma \uFFFD delta epsilon", orig, Options{Spelling: false, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate(plain) failed: %v", err)
	}
	if want := "alpha beta gamma | delta epsilon"; !strings.Contains(plain.Text, want) {
		t.Fatalf("plain text = %q, want %q", plain.Text, want)
	}
}

func TestReplacementCharsPDFAnchoredRecovery(t *testing.T) {
	// 正例：PDF 文本层有明确数学符号，强上下文唯一锚定恢复
	orig := "where 𝑐 is the concentration, 𝑡 is the time, 𝐷 is the diffusion coefficient. " +
		"Consists of a mechanical part, 𝑭 and a thermal part. Here 𝜆 is the feedback parameter. " +
		"And 𝜕𝛺 is the boundary with outward normal."
	md := "where \uFFFD is the concentration, \uFFFD is the time, \uFFFD is the diffusion coefficient. " +
		"Consists of a mechanical part, \uFFFD and a thermal part. Here \uFFFD is the feedback parameter. " +
		"And \uFFFD\uFFFD is the boundary with outward normal.\n\n" +
		"```\nkeep \uFFFD in code\n```\n"
	res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	for _, want := range []string{
		"where $c$ is the concentration",
		"$t$ is the time",
		"$D$ is the diffusion",
		"part, $\\boldsymbol{F}$ and a thermal",
		"Here $\\lambda$ is the feedback",
		"And $\\partial \\mathit{\\Omega}$ is the boundary",
		"keep \uFFFD in code",
	} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("missing %q in:\n%s", want, res.Text)
		}
	}
	res2, err := Calibrate(res.Text, orig, Options{Spelling: true, Symbols: true})
	if err != nil || res2.Text != res.Text {
		t.Fatalf("not idempotent: err=%v\npass1=%s\npass2=%s", err, res.Text, res2.Text)
	}

	// 正例 2：跨词级修复与相邻公式边界单趟收敛
	jitterOrig := "A clause containing a marker 𝛼 is valid iff 𝛼 is governed by a constituent. " +
		"Moreover, continuously defined 𝑓 without loss of generality and information of parameter; whereas X2× and 𝜆 have increased on average."
	jitterMD := "A clause containing a marker \uFFFD is valid if \uFFFD is governed by a con<sup>s</sup>tituent. " +
		"Moreover, continuously defined \uFFFD wit<sup>h</sup>out loss of gene<sup>r</sup>ality and in<sup>f</sup>ormation of par<sup>a</sup>meter; whereas $\\mathrm{X}_{2\\times}$ and \uFFFD have increased on average."
	resJ1, err := Calibrate(jitterMD, jitterOrig, Options{Spelling: true, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate jitter failed: %v", err)
	}
	for _, want := range []string{
		"marker $\\alpha$ is valid iff $\\alpha$ is governed",
		"continuously defined $f$ without loss",
		"and $\\lambda$ have increased on average",
	} {
		if !strings.Contains(resJ1.Text, want) {
			t.Fatalf("single-pass jitter+math boundary recovery missed %q:\n%s", want, resJ1.Text)
		}
	}
	resJ2, err := Calibrate(resJ1.Text, jitterOrig, Options{Spelling: true, Symbols: true})
	if err != nil || resJ2.Text != resJ1.Text {
		t.Fatalf("jitter+math boundary not idempotent:\npass1=%s\npass2=%s", resJ1.Text, resJ2.Text)
	}

	// 反例：原 PDF 缺失（\uFFFD/PUA）、上下文冲突、双影字符均保守不改
	badOrig := "where \uFFFD is the parameter; pixel 𝑖𝑖 belonged to class. When first x is the rate. Also class. When first y is the rate; bad \uF603 here."
	badMD := "where \uFFFD is the parameter; pixel \uFFFD belonged to class. When first \uFFFD is the rate; bad \uFFFD here."
	resBad, err := Calibrate(badMD, badOrig, Options{Spelling: true, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	if strings.Count(resBad.Text, "\uFFFD") != 4 {
		t.Fatalf("expected all 4 unrecoverable/ambiguous U+FFFD preserved untouched, got:\n%s", resBad.Text)
	}
}

func TestReplacementCharsEdgeCasesAndMathSafety(t *testing.T) {
	t.Run("inline-math-trailing-space-before-ascii-letter", func(t *testing.T) {
		orig := "where factor α x denotes the term"
		md := "where factor $\uFFFDx$ denotes the term"
		var st Stats
		got := fixReplacementChars(md, orig, &st)
		if got != `where factor $\alpha x$ denotes the term` {
			t.Fatalf("got %q, want space between \\alpha and x", got)
		}
	})

	t.Run("inline-math-tex-command-does-not-leak-as-prose-anchor", func(t *testing.T) {
		// 原文中含 "in β space"，但 MD 行内公式是 $\in \uFFFD$，\in 不得作为散文锚词 "in" 误命中
		orig := "values in β space are bounded"
		md := "other $\\in \uFFFD$ space are bounded"
		var st Stats
		got := fixReplacementChars(md, orig, &st)
		if got != md {
			t.Fatalf("LaTeX command \\in leaked as prose anchor: got %q", got)
		}
	})

	t.Run("math-digits-recovered-via-isSafeRecoveredRune", func(t *testing.T) {
		// U+1D7CE = 数学粗体数字零（𝟎）
		orig := "the vector 𝟎 denotes the zero element"
		md := "the vector \uFFFD denotes the zero element"
		var st Stats
		got := fixReplacementChars(md, orig, &st)
		if got != `the vector $\mathbf{0}$ denotes the zero element` {
			t.Fatalf("math bold digit recovery failed: got %q", got)
		}
	})

	t.Run("fallback-and-helpers", func(t *testing.T) {
		orig := "foo-bar alpha beta 𝑐 gamma baz-qux"
		md := "foobar alpha beta \uFFFD gamma bazqux"
		var st Stats
		got := fixReplacementChars(md, orig, &st)
		if !strings.Contains(got, "$c$") {
			t.Fatalf("2+1 fallback recovery = %q, want $c$", got)
		}
		if tex, ok := mathAlnumToTeX(0x1D56C); !ok || tex != `\boldsymbol{\mathfrak{A}}` {
			t.Errorf("Bold Fraktur A = %q (%v)", tex, ok)
		}
		if tex, ok := mathAlnumToTeX(0x211C); !ok || tex != `\mathfrak{R}` {
			t.Errorf("BMP Fraktur R = %q (%v)", tex, ok)
		}
		if rep, ok := formatRecoveredSymbol("x\u0302", false); !ok || rep != `$\hat{x}$` {
			t.Errorf("combining hat = %q (%v)", rep, ok)
		}
		// 不支持的组合附加符号（如 U+0301 acute）由 replacementAnchor 与 formatRecoveredSymbol 一致拒绝
		if _, ok := replacementAnchor("the term x\u0301 is fixed", []string{"the", "term"}, []string{"is", "fixed"}, 1); ok {
			t.Errorf("unsupported combining mark U+0301 should be rejected by replacementAnchor")
		}
	})

	t.Run("replacement-chars-counted-non-blocking", func(t *testing.T) {
		res, err := Calibrate("Broken glyph \uFFFD and another \uFFFD here.", "Some clean reference text.", Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		if res.Stats.ReplacementChars != 2 {
			t.Fatalf("expected ReplacementChars=2, got %d", res.Stats.ReplacementChars)
		}
	})
}

func TestControlCharsRecoveryDELC1AndSymbolAmbiguity(t *testing.T) {
	t.Run("case-and-punctuation-anchor", func(t *testing.T) {
		md := "An \x0f-stationary point and any \x0f, where convergence holds."
		orig := "An ϵ-stationary point and any ϵ, where convergence holds."
		res, err := Calibrate(md, orig, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.Text != orig {
			t.Fatalf("got %q, want %q", res.Text, orig)
		}
	})

	t.Run("math-symbol-between-anchors-warns-instead-of-silent-empty", func(t *testing.T) {
		orig := "where x ∞ is bounded and y ≤ z holds"
		mid, n := controlAnchor(orig, []string{"where", "x"}, []string{"is", "bounded"})
		if mid != "" || n != 2 {
			t.Fatalf("controlAnchor over math symbol ∞ = (%q, %d), want (\"\", 2)", mid, n)
		}
		md := "where x \x0f is bounded and y \x0f z holds"
		res, err := Calibrate(md, orig, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(res.Stats.Details, "\n")
		if !strings.Contains(joined, "PDF 字符映射缺失") {
			t.Fatalf("expected missing-symbol warning for control char over ∞/≤, got details: %v", res.Stats.Details)
		}
	})

	t.Run("del-and-c1-utf8-diagnostics", func(t *testing.T) {
		orig := "The alpha beta gamma delta sequence is clean."
		md := "The alpha\x7f beta gamma\u0083 delta sequence is clean."
		res, err := Calibrate(md, orig, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		if strings.ContainsRune(res.Text, '\x7f') || strings.ContainsRune(res.Text, '\u0083') {
			t.Fatalf("expected DEL and C1 U+0083 removed, got: %q", res.Text)
		}
		joined := strings.Join(res.Stats.Details, "\n")
		if !strings.Contains(joined, "U+007F") || !strings.Contains(joined, "U+0083") {
			t.Fatalf("expected exact U+007F and U+0083 diagnostics, got:\n%s", joined)
		}
		if strings.Contains(joined, "U+00C2") {
			t.Fatalf("C1 UTF-8 leading byte U+00C2 logged instead of decoded rune:\n%s", joined)
		}
	})

	t.Run("digit-and-word-boundary-in-control-anchor", func(t *testing.T) {
		orig := "In section 1 follows ion transport on grid."
		midDigit, nDigit := controlAnchor(orig, []string{"In", "section"}, []string{"follows", "ion"})
		if midDigit != "" || nDigit != -1 {
			t.Fatalf("controlAnchor over digit 1 = (%q, %d), want (\"\", -1)", midDigit, nDigit)
		}
		midBnd, nBnd := controlAnchor(orig, []string{"follows"}, []string{"on", "grid"})
		if midBnd != "" || nBnd != -1 {
			t.Fatalf("controlAnchor matched inside 'ion' without word boundary: (%q, %d)", midBnd, nBnd)
		}
		res, err := Calibrate("In section \x0f follows ion transport on grid.", orig, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(res.Stats.Details, "\n")
		if !strings.Contains(joined, "PDF 字符映射缺失") {
			t.Fatalf("expected missing-symbol warning for control char over digit 1, got: %v", res.Stats.Details)
		}
	})
}

func TestCalibrateReplacementIdempotentPromotionAndArrows(t *testing.T) {
	md := strings.Join([]string{
		"First statement holds.",
		"",
		"$a \uFFFD bb cc$",
		"",
		"where condition \uFFFD and transition $i  f$ holds.",
	}, "\n")
	origFull := "First statement holds.\n\na \u210B bb cc\n\nwhere condition α and transition i \u2192 f holds."
	for _, spelling := range []bool{false, true} {
		opt := Options{Spelling: spelling, Symbols: true}
		pass1, err := Calibrate(md, origFull, opt)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(pass1.Text, "$$\na \\mathcal{H} bb cc\n$$") {
			t.Fatalf("spelling=%v: recovered >=15 rune standalone formula was not promoted on pass 1:\n%s", spelling, pass1.Text)
		}
		if !strings.Contains(pass1.Text, `\to`) {
			t.Fatalf("spelling=%v: arrow after recovered U+FFFD was not fixed on pass 1:\n%s", spelling, pass1.Text)
		}
		pass2, err := Calibrate(pass1.Text, origFull, opt)
		if err != nil {
			t.Fatal(err)
		}
		if pass2.Text != pass1.Text {
			t.Fatalf("spelling=%v not idempotent:\npass1:\n%s\npass2:\n%s", spelling, pass1.Text, pass2.Text)
		}
	}
}

func TestReplacementCharsMultiCharRuns(t *testing.T) {
	// 正例：3 字符与 4 字符连续数学符号替换段应整体锚定恢复，不再被切片为 2+1 导致两侧互阻。
	orig := "The weight 𝑤𝐸𝑢 denotes the edge cost and sequence 𝑡𝑟𝑎 marks the trace, while block 𝑎𝑏𝑐𝑑 spans four symbols."
	md := "The weight \uFFFD\uFFFD\uFFFD denotes the edge cost and sequence \uFFFD\uFFFD\uFFFD marks the trace, while block \uFFFD\uFFFD\uFFFD\uFFFD spans four symbols."
	res, err := Calibrate(md, orig, Options{Spelling: false, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	for _, want := range []string{
		"The weight $w E u$ denotes",
		"sequence $t r a$ marks",
		"block $a b c d$ spans",
	} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("missing %q in:\n%s", want, res.Text)
		}
	}
	if strings.ContainsRune(res.Text, '\uFFFD') {
		t.Fatalf("unexpected remaining U+FFFD in:\n%s", res.Text)
	}

	// 反例：>4 连续替换符与多义 3 字符替换段均须保守保留。
	badOrig := "Long token 𝑎𝑏𝑐𝑑𝑒 exceeds limit. Ambiguous key 𝑤𝐸𝑢 appears here. Also exceeds limit. Ambiguous key 𝑤𝐸𝑣 appears here."
	badMD := "Long token \uFFFD\uFFFD\uFFFD\uFFFD\uFFFD exceeds limit. Ambiguous key \uFFFD\uFFFD\uFFFD appears here."
	resBad, err := Calibrate(badMD, badOrig, Options{Spelling: false, Symbols: true})
	if err != nil {
		t.Fatalf("Calibrate(bad) failed: %v", err)
	}
	if resBad.Text != badMD {
		t.Fatalf("expected >4 run and ambiguous 3-char run untouched:\ngot:  %q\nwant: %q", resBad.Text, badMD)
	}
}

func TestRepairPreUploadAuditRegressions(t *testing.T) {
	t.Run("replacement-anchor-does-not-swallow-fffd-or-symbols", func(t *testing.T) {
		orig := "where x = \uFFFD denotes the value and y = \uF603 marks the state"
		md := "where x = \uFFFD denotes the value and y = \uFFFD marks the state"
		res, err := Calibrate(md, orig, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.Text != md {
			t.Fatalf("should not recover '=' when U+FFFD/PUA remains in orig:\ngot:  %q\nwant: %q", res.Text, md)
		}
	})

	t.Run("safe-recovered-rune-rejects-dollar-and-backtick", func(t *testing.T) {
		if isSafeRecoveredRune('$') || isSafeRecoveredRune('`') {
			t.Fatalf("expected '$' and '`' to be rejected by isSafeRecoveredRune")
		}
	})

	t.Run("pipe-table-prose-math-wrap-and-ctrlword-space", func(t *testing.T) {
		orig := "alpha beta |𝑐 delta epsilon"
		table := "| Col |\n| --- |\n| alpha beta \uFFFD\uFFFD delta epsilon |\n"
		res, err := Calibrate(table, orig, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, `$\vert c$`) {
			t.Fatalf("expected pipe inside wrapped math in table to use \\vert, got:\n%s", res.Text)
		}

		orig2 := "alpha beta |αz delta epsilon"
		table2 := "| Col |\n| --- |\n| alpha beta $\uFFFD\uFFFDz$ delta epsilon |\n"
		res2, err := Calibrate(table2, orig2, Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res2.Text, `$\vert \alpha z$`) {
			t.Fatalf("expected space between \\alpha and z in table math, got:\n%s", res2.Text)
		}
	})

	t.Run("freeze-protects-inline-math-containing-url-or-doi", func(t *testing.T) {
		orig := "See the abnormal value and reference."
		md := `See $\href{https://example.org/item}{anormal}$ and $\text{doi:10.1000/abc anormal}$ and <user@domain.edu> abnormal.`
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, `$\href{https://example.org/item}{anormal}$`) {
			t.Fatalf("inline math with URL was not protected:\n%s", res.Text)
		}
		if !strings.Contains(res.Text, `$\text{doi:10.1000/abc anormal}$`) {
			t.Fatalf("inline math with DOI was not protected:\n%s", res.Text)
		}
		if !strings.Contains(res.Text, `<user@domain.edu>`) {
			t.Fatalf("email autolink was modified:\n%s", res.Text)
		}
	})

	t.Run("rule-2b-does-not-split-when-same-or-longer-edit1-exists", func(t *testing.T) {
		orig := "We observe a normal baseline and an abnormal spike."
		md := "The anormal behavior persists."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: false})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.Text, "a normal") {
			t.Fatalf("anormal should not be split into 'a normal' when 'abnormal' is in vocab:\n%s", res.Text)
		}
	})

	t.Run("jitter-multi-tag-scientific-tokens-preserved", func(t *testing.T) {
		orig := "from efficient different method system can top model Department"
		md := "f<sup>r</sup>om eff<sup>i</sup>cient dif<sup>f</sup>erent met<sup>h</sup>od sys<sup>t</sup>em C<sup>a</sup><sub>n</sub> T<sup>o</sup><sub>p</sub> mod<sup>e</sup><sub>l</sub> <sup>a</sup><sub>b</sub>Department"
		vocab := BuildVocab(orig)
		var st Stats
		got := unwrapBaselineJitterInProse(md, orig, vocab, &st, nil)
		for _, want := range []string{
			"from", "efficient", "different", "method", "system",
			"C<sup>a</sup><sub>n</sub>",
			"T<sup>o</sup><sub>p</sub>",
			"mod<sup>e</sup><sub>l</sub>",
			"<sup>a</sup><sub>b</sub>Department",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("expected %q in jitter output, got:\n%s", want, got)
			}
		}
	})

	t.Run("control-anchor-doc-start-and-empty-vs-nonempty-ambiguity", func(t *testing.T) {
		if mid, n := controlAnchor("Λ system is stable", nil, []string{"system", "is"}); n != 1 || mid != "Λ" {
			t.Fatalf("doc-start controlAnchor = (%q, %d), want (\"Λ\", 1)", mid, n)
		}
		if mid, n := controlAnchor("alpha beta and alpha Λ beta", []string{"alpha"}, []string{"beta"}); n != 2 {
			t.Fatalf("ambiguous empty-vs-letter controlAnchor = (%q, %d), want n=2", mid, n)
		}
	})

	t.Run("unwrap-prose-supsub-nil-stats-safe", func(t *testing.T) {
		got := unwrapProseSupSub("See <sup>this is a long prose span</sup> here.", nil)
		if got != "See this is a long prose span here." {
			t.Fatalf("unexpected unwrapProseSupSub(nil) = %q", got)
		}
	})
}
