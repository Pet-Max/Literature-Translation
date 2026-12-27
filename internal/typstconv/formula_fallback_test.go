package typstconv

import (
	"errors"
	"strings"
	"testing"
)

func TestFormulaFallbackOptIn(t *testing.T) {
	raw := `$\def\X{\hdots}\X #panic("not code")$`
	display := "$$\n\\def\\longname{x}\n\\longname\n$$"
	md := "# Heading " + raw + "\n\nBody $x$\n\n" + display + "\n\n| A | B |\n|---|---|\n| " + raw + " | $y$ |\n\nend"
	var ce *ConvertError
	if _, err := Convert(md, DocOptions{}); !errors.As(err, &ce) || ce.Kind != FormulaUnsupported {
		t.Fatalf("strict: %v", err)
	}
	res, err := Convert(md, DocOptions{FormulaFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.FormulaFallbacks != 3 || res.Stats.FormulaErrors != 3 || !strings.Contains(res.Typst, "end") || !strings.Contains(res.Typst, "公式未排版") || strings.Count(res.Typst, typstStringPreserveLF(raw)) < 2 || !strings.Contains(res.Typst, typstStringPreserveLF(display)) || strings.Contains(res.Typst, `#panic("not code")`) {
		t.Fatalf("missing or unsafe source: %+v\n%s", res.Stats, res.Typst)
	}
}

func TestFormulaFallbackDoesNotMaskOtherErrors(t *testing.T) {
	sentinel := errors.New("missing image")
	opt := DocOptions{FormulaFallback: true, ResolveImage: func(string) (ImageResolved, error) { return ImageResolved{}, sentinel }}
	if _, err := Convert(`$\def\x{a}\x$ ![](gone.jpg)`, opt); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	for _, compat := range []bool{false, true} {
		res, err := Convert(`$\obviouslyUnknown{x}$`, DocOptions{FormulaFallback: compat})
		if err != nil || (res.Stats.FormulaFallbacks == 1) != compat || strings.Contains(res.Typst, "公式未排版") != compat || res.Stats.FormulaErrors != 1 {
			t.Fatalf("red: %v %+v", err, res.Stats)
		}
	}
}

func TestScientificFormulaCoverage(t *testing.T) {
	md := `$\operatorname{最大}(x)+\operatorname{Médiane}(y)+\mathcal{A}+\mathscr{B}$

$\href{https://example.invalid}{X}$`
	res, err := Convert(md, DocOptions{FormulaFallback: true})
	if err != nil || res.Stats.FormulaErrors != 0 || res.Stats.RestrictedFormulas != 1 || strings.Contains(res.Typst, "公式未排版") || !strings.Contains(res.Typst, "cal(") || !strings.Contains(res.Typst, "scr(") || strings.Contains(strings.Join(res.Stats.Warnings, ""), "example.invalid") {
		t.Fatalf("%v %+v", err, res.Stats)
	}
}
