package typstconv

import (
	"strings"
	"testing"
)

func TestRequiredMathArgumentRejectsBareScriptMarkers(t *testing.T) {
	for _, s := range []string{`\overset{Y}_i`, `\overset{a}^j`, `\underset{Y}_i`, `\stackrel{a}^j`, `\frac_2`, `\hat^2`, `\sqrt_2`, `\text{_}`, `\text_`, `x^_2`, `x^^2`, `x__2`, `\not_2`, `\not^2`} {
		t.Run(s, func(t *testing.T) {
			r := Formula(s, false)
			if r.Kind != FormulaRed {
				t.Fatalf("malformed argument classification: %q -> %+v", s, r)
			}
		})
	}
	for _, s := range []string{`\overset{a}{Y}_i`, `\underset{b}Y^j`, `\stackrel{a}{=}`, `\overset{}{Y}_i`, `\frac{a}{b}_i`, `\sqrt{x}_2`, `\text{\_}`, `\text\_`, `\overset{a}{\_}`, `\sqrt{\_}`} {
		t.Run(s, func(t *testing.T) {
			r := Formula(s, false)
			if r.Kind != FormulaConverted {
				t.Fatalf("valid argument rejected: %q -> %+v", s, r)
			}
		})
	}
}

func TestRequiredMathArgumentDiagnosticsAcrossContainers(t *testing.T) {
	for _, format := range []string{"Inline %s ending.", "> Quote %s ending.", "| Value |\n| --- |\n| %s |", "<div class=\"mineru-algorithm\">\n\n%s\n\n</div>"} {
		for _, formula := range []string{`$\overset{z}_j$`, `$\underset{q}^k$`, `$\frac_3$`} {
			md := strings.Replace(format, "%s", formula, 1)
			r, err := Convert(md, DocOptions{})
			if err != nil || !r.Stats.FormulaErrorsKnown || r.Stats.FormulaErrors != 1 {
				t.Fatalf("lost diagnostic in %q: %+v %v", md, r.Stats, err)
			}
		}
	}
}

func TestBoldZeroWidthBreakDoesNotFractureRun(t *testing.T) {
	stack := &FontStack{
		Faces: []FontFace{
			{
				Family:        "MockSerif",
				HasBold:       true,
				BoldVerified:  true,
				CoversRegular: func(r rune) bool { return r != '\u200B' },
				CoversBold:    func(r rune) bool { return r != '\u200B' },
			},
		},
	}
	runs := splitBoldRuns("Alpha\u200BBeta", stack)
	if len(runs) != 1 || runs[0].kind != boldRunTrue || runs[0].uncoveredN != 0 || runs[0].text != "Alpha\u200BBeta" {
		t.Fatalf("unexpected bold runs for U+200B: %+v", runs)
	}
}
