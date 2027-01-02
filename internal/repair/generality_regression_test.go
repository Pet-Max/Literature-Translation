package repair

import (
	"strings"
	"testing"
)

func TestGeneralityJitterPreservesLocalScientificScripts(t *testing.T) {
	orig := "from efficient algorithm theorem proof. An analysis of rates and states uses a n and rate s and state s."
	noise := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. "
	legal := "An analysis of rates and states uses a<sub>n</sub> and rate<sub>s</sub> and state<sub>s</sub>."
	for _, prefix := range []string{"", noise} {
		res, err := Calibrate(prefix+legal, orig, Options{Spelling: true, Symbols: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("jitter=%v result=%q", prefix != "", res.Text)
		for _, expected := range []string{"a<sub>n</sub>", "rate<sub>s</sub>", "state<sub>s</sub>"} {
			if !strings.Contains(res.Text, expected) {
				t.Errorf("jitter=%v deleted scientific script %q", prefix != "", expected)
			}
		}
	}
}

func TestGeneralityReplacementRejectsOverlappingAmbiguousAnchors(t *testing.T) {
	md := "the parameter \uFFFD is the parameter."
	orig := "the parameter α is the parameter β is the parameter."
	res, err := Calibrate(md, orig, Options{Symbols: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("result=%q", res.Text)
	if res.Text != md {
		t.Errorf("ambiguous overlapping contexts must preserve the missing character")
	}
}

func TestGeneralityReplacementPreservesGreekDistinctions(t *testing.T) {
	cases := []struct {
		glyph string
		tex   string
	}{
		{"ε", "\\varepsilon"},
		{"ϵ", "\\epsilon"},
		{"φ", "\\varphi"},
		{"ϕ", "\\phi"},
		{"ρ", "\\rho"},
		{"ϱ", "\\varrho"},
	}
	for _, tc := range cases {
		t.Run(tc.tex, func(t *testing.T) {
			md := "the parameter $\uFFFD$ is defined here."
			orig := "the parameter " + tc.glyph + " is defined here."
			res, err := Calibrate(md, orig, Options{Symbols: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("glyph=%s result=%q", tc.glyph, res.Text)
			if !strings.Contains(res.Text, "$"+tc.tex+"$") {
				t.Errorf("recovered glyph distinction was lost, expected %s", tc.tex)
			}
		})
	}
}

func TestGeneralityReplacementPreservesAlphabetStyles(t *testing.T) {
	cases := []struct{ glyph, expected string }{
		{"𝖠", `\mathsf{A}`}, {"𝘈", `\mathsfit{A}`},
		{"𝝰", "�"}, {"𝛂", `\mathbf{\alpha}`}, {"𝜶", `\boldsymbol{\alpha}`},
		{"𝛢", "�"}, {"Α", "Α"},
		{"𝛆", `\mathbf{\varepsilon}`}, {"𝛜", `\mathbf{\epsilon}`},
		{"𝛗", `\mathbf{\varphi}`}, {"𝛟", `\mathbf{\phi}`},
		{"𝛒", `\mathbf{\rho}`}, {"𝛠", `\mathbf{\varrho}`},
		{"𝟙", `\mathbb{1}`}, {"𝟣", `\mathsf{1}`}, {"𝟷", `\mathtt{1}`}, {"𝟭", "�"},
	}
	for _, tc := range cases {
		t.Run(tc.glyph, func(t *testing.T) {
			md := "the parameter $�$ is defined here."
			orig := "the parameter " + tc.glyph + " is defined here."
			res, err := Calibrate(md, orig, Options{Symbols: true})
			if err != nil {
				t.Fatal(err)
			}
			want := "the parameter $" + tc.expected + "$ is defined here."
			if res.Text != want {
				t.Errorf("got %q, want %q", res.Text, want)
			}
		})
	}
}

func TestGeneralityReplacementAmbiguityAndFallback(t *testing.T) {
	cases := []struct {
		source string
		ok     bool
	}{
		{"the parameter α is the parameter α is the parameter.", true},
		{"the parameter α is the parameter β is the parameter.", false},
	}
	for _, tc := range cases {
		_, ok := replacementAnchorWithFallback(tc.source, []string{"the", "parameter"}, []string{"is", "the", "parameter"}, 1)
		if ok != tc.ok {
			t.Errorf("source=%q valid=%v, want %v", tc.source, ok, tc.ok)
		}
	}
}

func TestGeneralityReplacementRequiresWordBoundary(t *testing.T) {
	if _, ok := replacementAnchor("xxthe parameter α is the parameter.", []string{"the", "parameter"}, []string{"is", "the", "parameter"}, 1); ok {
		t.Fatal("matched inside a longer word")
	}
}

func TestGeneralityJitterConvergesAfterNeighbourSpelling(t *testing.T) {
	orig := "from efficient algorithm theorem proof. We normally only consider systems. Separate symbols onl y."
	md := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. We normlly onl<sub>y</sub> consider systems."
	res, err := Calibrate(md, orig, Options{Spelling: true, Symbols: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "We normally only consider systems.") {
		t.Fatalf("source-supported word was left unrepaired: %s", res.Text)
	}
	second, err := Calibrate(res.Text, orig, Options{Spelling: true, Symbols: true})
	if err != nil || second.Text != res.Text {
		t.Fatalf("not idempotent: %v\nfirst=%s\nsecond=%s", err, res.Text, second.Text)
	}
}

func TestGeneralityJitterRepeatedSourcePhrase(t *testing.T) {
	orig := "from efficient algorithm theorem proof. We only consider systems. We only consider systems. Separate symbols onl y."
	md := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. We onl<sub>y</sub> consider systems."
	got := unwrapBaselineJitterSupSub(md, orig, BuildVocab(orig), nil, nil)
	if !strings.Contains(got, "We only consider systems.") {
		t.Fatalf("identical source phrases must support the same word: %s", got)
	}
}

func TestGeneralityJitterMidwordRunEndingWithTag(t *testing.T) {
	orig := "from efficient algorithm theorem proof spherical."
	md := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. Sp<sup>h</sup>erica<sup>l</sup> analysis."
	got := unwrapBaselineJitterSupSub(md, orig, BuildVocab(orig), nil, nil)
	if !strings.Contains(got, "Spherical analysis.") {
		t.Fatalf("midword jitter was mistaken for an isolated suffix: %s", got)
	}
}

func TestGeneralityJitterUnambiguousWordBesideMath(t *testing.T) {
	orig := "from efficient algorithm theorem proof. We use red and blue modes with spherical functions."
	md := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. $x$ <sub>an</sub>d $y$ <sub>w</sub>ith $z$."
	got := unwrapBaselineJitterInProse(md, orig, BuildVocab(orig), nil, nil)
	if !strings.Contains(got, "$x$ and $y$ with $z$") {
		t.Fatalf("unambiguous source words beside formulas were left split: %s", got)
	}
}

func TestGeneralityJitterPreservesAmbiguousPrefix(t *testing.T) {
	orig := "from efficient algorithm theorem proof. An asymmetry appears elsewhere. The a symmetry remains."
	md := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. The <sub>a</sub>symmetry remains."
	got := unwrapBaselineJitterSupSub(md, orig, BuildVocab(orig), nil, nil)
	if !strings.Contains(got, "<sub>a</sub>symmetry") {
		t.Fatalf("source-separated scientific prefix was removed: %s", got)
	}
}

func TestGeneralityJitterShortContextBesideMath(t *testing.T) {
	noise := "f<sup>r</sup>om eff<sup>i</sup>cient alg<sub>o</sub>rithm th<sup>e</sup>orem pr<sub>o</sub>of. "
	orig := "from efficient algorithm theorem proof. We act for any formula. Separate symbols f or. A symmetry remains. Elsewhere asymmetry remains."
	for _, tc := range []struct{ input, expected string }{
		{"$x$ <sup>f</sup>or any $y$.", "$x$ for any $y$."},
		{"$x$ <sub>a</sub>symmetry remains $y$.", "$x$ <sub>a</sub>symmetry remains $y$."},
	} {
		got := unwrapBaselineJitterInProse(noise+tc.input, orig, BuildVocab(orig), nil, nil)
		if !strings.Contains(got, tc.expected) {
			t.Errorf("got %q, want suffix %q", got, tc.expected)
		}
	}
}
