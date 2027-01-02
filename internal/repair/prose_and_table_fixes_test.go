package repair

import (
	"strings"
	"testing"
)

func TestSupSubUnwrappingAndGeneralityGuards(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "numeric_degree_sub_chain",
			in:   `α = 90◦<sub>, β = 90</sub>◦<sub>, γ = 90</sub>◦<sub>.</sub> and 66.5∘<sub>–90</sub>∘<sub>N) (dark colours) and</sub>`,
			want: `α = 90◦, β = 90◦, γ = 90◦. and 66.5∘–90∘N) (dark colours) and`,
		},
		{
			name: "standard_state_degree_sub_preserved",
			in:   `Thermodynamics: ΔG°<sub>f</sub>, E°<sub>cell</sub>, K°<sub>eq</sub>, H°<sub>m</sub>.`,
			want: `Thermodynamics: ΔG°<sub>f</sub>, E°<sub>cell</sub>, K°<sub>eq</sub>, H°<sub>m</sub>.`,
		},
		{
			name: "short_prose_clauses_unwrapped",
			in:   `$x$ -<sub>, where</sub> $N$ is norm. Tool®<sub>. The</sub> code <sub>as the same</sub> and <sub>represents the open-boundary</sub> and <sub>; the temperature gradient</sub>.`,
			want: `$x$ -, where $N$ is norm. Tool®. The code as the same and represents the open-boundary and ; the temperature gradient.`,
		},
		{
			name: "two_word_scientific_subscripts_preserved",
			in:   `Measure c<sub>in vivo</sub>, k<sub>in vitro</sub>, E<sub>in situ</sub>, T<sub>in air</sub>, F<sub>at rest</sub>, d<sub>on axis</sub>, σ<sub>as cast</sub>, M<sub>by mass</sub>.`,
			want: `Measure c<sub>in vivo</sub>, k<sub>in vitro</sub>, E<sub>in situ</sub>, T<sub>in air</sub>, F<sub>at rest</sub>, d<sub>on axis</sub>, σ<sub>as cast</sub>, M<sub>by mass</sub>.`,
		},
		{
			name: "word_chain_sup_preserves_trailing_footnote",
			in:   `T<sup>he</sup> <sup>faster</sup> <sup>warming</sup> <sup>rate</sup> <sup>in</sup> <sup>the</sup> <sup>region</sup> <sup>1</sup>.`,
			want: `The faster warming rate in the region <sup>1</sup>.`,
		},
		{
			name: "space_standalone_word_sub_and_symbol_guards",
			in:   `calibrated using <sub>ToolName</sub>’s method for <sub>Solver</sub>® and deformation <sub>case Solver</sub>®; keep $T$ <sub>crit</sub>, Re <sub>crit</sub>, Fe <sub>bulk</sub>, C <sub>v v v v</sub>.`,
			want: `calibrated using ToolName’s method for Solver® and deformation case Solver®; keep $T$ <sub>crit</sub>, Re <sub>crit</sub>, Fe <sub>bulk</sub>, C <sub>v v v v</sub>.`,
		},
		{
			name: "scientific_and_footnote_guards_spared",
			in:   `H<sub>2</sub>O, C <sub>v v v v</sub>, ProtA<sup>mut</sup>, DM<sub>long</sub>, β<sub>X(H</sub> <sub>and</sub> <sub>D)</sub>, Ref<sup>1,</sup> <sup>2,</sup> <sup>∗</sup>.`,
			want: `H<sub>2</sub>O, C <sub>v v v v</sub>, ProtA<sup>mut</sup>, DM<sub>long</sub>, β<sub>X(H</sub> <sub>and</sub> <sub>D)</sub>, Ref<sup>1,</sup> <sup>2,</sup> <sup>∗</sup>.`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var st Stats
			got := unwrapProseSupSub(tc.in, &st)
			if got != tc.want {
				t.Errorf("unwrapProseSupSub:\n  in: %q\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestBaselineJitterSupSubUnwrapAndSafetyGuards(t *testing.T) {
	t.Run("positive-jitter-doc-unwraps-and-preserves-guards", func(t *testing.T) {
		orig := "from efficient algorithm theorem proof different of in maxi ProtA mut Department C op x_i max min sum top part"
		md := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of " +
			"Di<sup>f</sup>erent o<sub>f</sub> i<sub>n</sub> " +
			"max<sub>i</sub> ProtA<sup>mut</sup> <sup>a</sup>Department C<sup>op</sup> x<sub>i</sub> m<sub>ax</sub> m<sub>in</sub> s<sub>um</sub> t<sub>op</sub> p<sub>art</sub>"
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		for _, want := range []string{"from", "efficient", "algorithm", "theorem", "proof", "Different", " of ", " in "} {
			if !strings.Contains(res.Text, want) {
				t.Fatalf("expected %q unwrapped/repaired, got: %s", want, res.Text)
			}
		}
		for _, keep := range []string{
			"max<sub>i</sub>", "ProtA<sup>mut</sup>", "<sup>a</sup>Department", "C<sup>op</sup>",
			"x<sub>i</sub>", "m<sub>ax</sub>", "m<sub>in</sub>", "s<sub>um</sub>", "t<sub>op</sub>", "p<sub>art</sub>",
		} {
			if !strings.Contains(res.Text, keep) {
				t.Fatalf("expected protected token %q preserved even in jitter doc, got: %s", keep, res.Text)
			}
		}
		res2, err := Calibrate(res.Text, orig, Options{Spelling: true, Symbols: true})
		if err != nil || res2.Text != res.Text {
			t.Fatalf("not idempotent:\nfirst:  %s\nsecond: %s", res.Text, res2.Text)
		}
	})

	t.Run("negative-normal-doc-untouched", func(t *testing.T) {
		orig := "We study ProtAmut and maxi and maxt and maxh with aDepartment and Cop."
		md := "We study ProtA<sup>mut</sup> and max<sub>i</sub> and max<sub>t</sub> and max<sub>h</sub> with <sup>a</sup>Department and C<sup>op</sup>."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		if res.Text != md {
			t.Fatalf("normal doc must not unwrap sup/sub:\nwant: %s\ngot:  %s", md, res.Text)
		}
	})
}

func TestSpellingRule2bAndContextGuards(t *testing.T) {
	t.Run("rule2b-blocks-function-words-and-prefers-edit1-abnormal", func(t *testing.T) {
		orig := "Footnote e the note and e and label. Also a normal distribution and abnormal behavior. In the x direction with n points, we write the matrix and vector."
		md := "Footnote e the note and e and label. Also a normal distribution and anormal behavior. In the xdirection with npoints, we write ethe matrix eand vector."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		if !strings.Contains(res.Text, "x direction") || !strings.Contains(res.Text, "n points") {
			t.Fatalf("expected valid content-word splits, got: %s", res.Text)
		}
		if !strings.Contains(res.Text, "abnormal behavior") {
			t.Fatalf("expected anormal -> abnormal (not 'a normal'), got: %s", res.Text)
		}
		if strings.Contains(res.Text, "write e the") || strings.Contains(res.Text, "matrix e and") {
			t.Fatalf("expected function-word splits blocked, got: %s", res.Text)
		}
		if !strings.Contains(res.Text, "write the matrix and vector") {
			t.Fatalf("expected ethe->the and eand->and, got: %s", res.Text)
		}
	})

	t.Run("doubled-ligature-and-paren-formula-arg", func(t *testing.T) {
		orig := "A graph is bipartite iff it has no odd cycles. The staff (f, g) bound holds for staff (F) classes. We evaluate valxmy in the system."
		md := "A graph is bipartite if it has no odd cycles. The staf $(f, g)$ bound holds for staf $(\\mathcal{F})$ classes. We evaluate valx $M^*\\to_\\beta$ in the system."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		if !strings.Contains(res.Text, "bipartite iff it") || strings.Count(res.Text, "staff") != 2 {
			t.Fatalf("expected if->iff and staf->staff, got: %s", res.Text)
		}
		if strings.Contains(res.Text, "valxmy") {
			t.Fatalf("expected valx before $M^*$ NOT to glue into valxmy, got: %s", res.Text)
		}
	})

	t.Run("short-token-edit2-and-consonant-guards", func(t *testing.T) {
		orig := "Matrix indices hiji and mina and mapc and Uid appear here. Also hps and qri appear in blocks. The err term is full now."
		md := "Matrix indices ij and mi and ma and Snd appear here. Also ps and qr appear in blocks. The er term is ful now."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		for _, bad := range []string{"hiji", "mina", "mapc", "Uid", "hps", "qri"} {
			if strings.Contains(res.Text, bad) {
				t.Fatalf("unexpected short-token false positive %q in: %s", bad, res.Text)
			}
		}
		if !strings.Contains(res.Text, "err term is full") {
			t.Fatalf("expected genuine short-token edit1, got: %s", res.Text)
		}
	})

	t.Run("unicode-letter-boundary-and-zero-whitespace-supsub", func(t *testing.T) {
		md := "The résumé and naïve théorie of variété with com<sub>p</sub>lexit<sub>y</sub> and <sup>a</sup>Department and map<sub>D</sub> has diferent tools."
		orig := "The rresume and nnaive therie of varietda with complexity and aDepartment and mapd has different tools."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, keep := range []string{"résumé", "naïve", "théorie", "variété", "com<sub>p</sub>lexit<sub>y</sub>", "<sup>a</sup>Department", "map<sub>D</sub>"} {
			if !strings.Contains(res.Text, keep) {
				t.Fatalf("protected token %q altered: %q", keep, res.Text)
			}
		}
		if !strings.Contains(res.Text, "different tools.") {
			t.Fatalf("expected ordinary typo repaired: %q", res.Text)
		}
	})

	t.Run("adjacent-tag-affix-skips-nested-frozen-slots", func(t *testing.T) {
		protect := map[string]string{
			"\x00P1\x00": "<sub>",
			"\x00P2\x00": "$x$",
			"\x00P3\x00": "</sub>",
		}
		text := "map\x00P1\x00\x00P2\x00d\x00P3\x00"
		if adjacentTagAffixHasLetters(text, 3, +1, protect, "p") {
			t.Fatalf("adjacentTagAffixHasLetters falsely read 'P' from nested frozen slot")
		}
		if !adjacentTagAffixHasLetters(text, 3, +1, protect, "d") {
			t.Fatalf("adjacentTagAffixHasLetters failed to read 'd' after skipping nested slot")
		}
	})
}

func TestLayeredLinksMathArtifactsAndHTMLTables(t *testing.T) {
	t.Run("layered-url-relative-file-links-doi-arxiv-and-math-freeze", func(t *testing.T) {
		md := "See [n] below.\n$$a + b = c$$\nThen (1) holds. " +
			"We define $T[f](x) \\ : = y$ and visit https://exampel.org/?x=$1&y=$2, " +
			"[see $\\alpha$ diferent](https://exampel.org/doc), [report](apendix.pdf), " +
			"doi:10.5555/example/sty1802. and arXiv:2401.00001v1, for diferent details."
		orig := "See n below.\na + b = c\nThen 1 holds. " +
			"We define T[f](x) = y and visit https://example.org/?x=1&y=2, " +
			"see alpha different, report appendix.pdf, " +
			"doi:10.5555/example/stv1802. and arXiv:2401.00001v1, for different details."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`$T[f](x) \: = y$`,
			"https://exampel.org/?x=$1&y=$2",
			"(https://exampel.org/doc)",
			"[report](apendix.pdf)",
			"doi:10.5555/example/sty1802.",
			"arXiv:2401.00001v1,",
			"for different details.",
		} {
			if !strings.Contains(res.Text, want) {
				t.Fatalf("missing %q in:\n%s", want, res.Text)
			}
		}
		res2, err := Calibrate(res.Text, orig, Options{Spelling: true, Symbols: true})
		if err != nil || res2.Text != res.Text {
			t.Fatalf("not idempotent: %v", err)
		}
	})

	t.Run("nested-accent-font-and-guards", func(t *testing.T) {
		for _, tc := range []struct{ in, want string }{
			{`$\widehat \boldsymbol{\mathcal{F}}$`, `$\widehat{\boldsymbol{\mathcal{F}}}$`},
			{`$\dddot \mathrm{x}$`, `$\dddot{\mathrm{x}}$`},
			{`$\hat \boldsymbol{\tilde \mathrm{x}}$`, `$\hat{\boldsymbol{\tilde{\mathrm{x}}}}$`},
			{`$\widehat \Gamma + \dddot \nu$`, `$\widehat \Gamma + \dddot \nu$`},
			{`$$a \\hat \mathrm{x}$$`, `$$a \\hat \mathrm{x}$$`},
		} {
			var st Stats
			got := fixMathArtifacts(tc.in, &st)
			if got != tc.want {
				t.Errorf("fixMathArtifacts(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("mixed-accents-bogus-sup-eqref-and-split-casing", func(t *testing.T) {
		md := "Poincar´e studied Ho¨rmander. See $^{\\mathrm{f}\\prime,}$ and $^{4 \\mathrm{V},}$ here. From $\\operatorname{Eq.}$ . Journal ofPhilosophy."
		orig := "Poincaré studied Hörmander. See f', and 4 V, here. From Eq. Journal of Philosophy."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Poincaré", "Hörmander", `$^{\mathrm{f}\prime,}$`, "4 V,", "From Eq. Journal", "of Philosophy"} {
			if !strings.Contains(res.Text, want) {
				t.Fatalf("missing %q in: %q", want, res.Text)
			}
		}
		res2, err := Calibrate(res.Text, orig, Options{Spelling: true, Symbols: true})
		if err != nil || res2.Text != res.Text {
			t.Fatalf("not idempotent:\npass1: %q\npass2: %q", res.Text, res2.Text)
		}
	})

	t.Run("html-table-unclosed-currency-and-double-dollar-and-lt-tr-guard", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<tr><td>Header</td><td>Obs</td><td>Beta</td></tr>",
			`<tr><td>Amount out (SIZE, $billion)</td><td>1,181,362</td><td>$\alpha$</td></tr>`,
			`<tr><td>Unclosed double $$label</td><td>$x <tr + 1$</td><td>$\gamma$</td></tr>`,
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if len(st.RejectedTables) > 0 {
			t.Fatalf("unexpected rejected tables: %+v", st.RejectedTables)
		}
		if strings.Contains(out, "<td>") || strings.Contains(out, "<tr>") || strings.Contains(out, "</td>") {
			t.Fatalf("raw HTML table tags leaked:\n%s", out)
		}
		for _, want := range []string{
			`Amount out (SIZE, \$billion)`,
			`Unclosed double \$\$label`,
			`$x <tr + 1$`,
			`$\alpha$`,
			`$\gamma$`,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in converted table:\n%s", want, out)
			}
		}
		if out2, _ := NormalizeStructure(out); out2 != out {
			t.Fatalf("NormalizeStructure not idempotent:\npass1:\n%s\npass2:\n%s", out, out2)
		}
	})

	t.Run("pua-counter-non-blocking", func(t *testing.T) {
		res, err := Calibrate("Text with PUA a\uF603b and c\uE730d.", "", Options{Spelling: false, Symbols: true})
		if err != nil {
			t.Fatalf("Calibrate failed: %v", err)
		}
		if res.Stats.PUAChars != 2 || res.Stats.BlockingError() != nil {
			t.Fatalf("PUAChars=%d err=%v, want 2 nil", res.Stats.PUAChars, res.Stats.BlockingError())
		}
	})

	t.Run("html-table-cross-cell-display-math-and-blank-line-inline-dollar", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<tr><td>ColA</td><td>ColB</td></tr>",
			"<tr><td>Revenue $$total</td><td>Cost $$net</td></tr>",
			"<tr><td>\\[unclosed</td><td>done</td></tr>",
			"<tr><td>$50",
			"",
			"notes $100</td><td>ok</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if len(st.RejectedTables) > 0 {
			t.Fatalf("unexpected rejected tables: %+v", st.RejectedTables)
		}
		if strings.Contains(out, "<td>") || strings.Contains(out, "<tr>") {
			t.Fatalf("raw HTML table tags leaked:\n%s", out)
		}
		if !strings.Contains(out, `Revenue \$\$total`) || !strings.Contains(out, `Cost \$\$net`) {
			t.Fatalf("unclosed $$ crossed table cells:\n%s", out)
		}
		if out2, _ := NormalizeStructure(out); out2 != out {
			t.Fatalf("NormalizeStructure not idempotent:\npass1:\n%s\npass2:\n%s", out, out2)
		}
	})

	t.Run("urlre-stops-before-latex-brace-in-href", func(t *testing.T) {
		md := `See $\href{https://example.org/item}{\alpha}$ and \doi:10.1000/abc.1} tail.`
		res, err := Calibrate(md, md, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, `$\href{https://example.org/item}{\alpha}$`) {
			t.Fatalf("href formula mangled: %q", res.Text)
		}
	})

	t.Run("jitter-prefix-suffix-phrase-abbrev-and-identifier-guards", func(t *testing.T) {
		orig := "We study different efficient systems from theory. " +
			"At time t and for DNA bound x center of mass and q min. val. remain intact."
		md := "We study dif<sup>f</sup>erent eff<sup>i</sup>cient s<sup>y</sup>stems f<sup>r</sup>om t<sup>h</sup>eory. " +
			"At time<sub>t</sub> and <sup>a</sup>for DNA <sub>bound</sub> " +
			"x<sub>center of mass</sub> and q<sub>min. val.</sub> remain intact."
		res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"different", "efficient", "systems", "from", "theory",
			"time<sub>t</sub>",
			"<sup>a</sup>for",
			"DNA <sub>bound</sub>",
			"x<sub>center of mass</sub>",
			"q<sub>min. val.</sub>",
		} {
			if !strings.Contains(res.Text, want) {
				t.Fatalf("missing %q in %q", want, res.Text)
			}
		}
	})
}
