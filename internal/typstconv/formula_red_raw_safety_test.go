package typstconv

import (
	"errors"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestBatchDP21FormulaRedShowsOriginalRawSafely(t *testing.T) {
	longMacro := `\` + strings.Repeat("unknownLongToken", 8)
	inlineRaw := `$\SI{1e3}{\meter} + \equivq + #panic("boom") + ` + longMacro + `$`
	dispRaw := "$$\n\\num{2.5e-4} + \\equivq + #panic(\"disp\")\n$$"
	bracketRaw := `\[\ce{H2O} + \equivq\]`
	md := "Inline: " + inlineRaw + "\n\n" + dispRaw + "\n\n" + bracketRaw + "\n"

	// 1. 默认严格模式下，FormulaRed 继续导出，但必须展示用户原始冻结公式（含定界符），
	// 绝不能把内部展开后的 1\times 10^{3} / \mathrm{H_2O} 冒充原文，且防执行与支持折行。
	res, err := Convert(md, DocOptions{Render: render.Options{NoCoverTitle: true}})
	if err != nil {
		t.Fatalf("FormulaRed should not abort doc: %v", err)
	}
	if !res.Stats.FormulaErrorsKnown || res.Stats.FormulaErrors != 3 || res.Stats.FormulaFallbacks != 0 {
		t.Fatalf("unexpected FormulaRed stats: %+v", res.Stats)
	}
	if !strings.Contains(res.Typst, "#let formulaerror(src)") || !strings.Contains(res.Typst, "clusters()") {
		t.Fatalf("expected wrapping non-executable #formulaerror helper in Typst output")
	}
	for _, wantRaw := range []string{inlineRaw, dispRaw, bracketRaw} {
		if !strings.Contains(res.Typst, "#formulaerror("+typstStringPreserveLF(wantRaw)+")") {
			t.Fatalf("FormulaRed did not preserve original frozen raw %q in Typst output:\n%s", wantRaw, res.Typst)
		}
	}
	for _, forbidden := range []string{`1\times 10^{3}`, `2.5\times 10^{-4}`, `\mathrm{H_2O}`, `#panic("boom")`, `#panic("disp")`} {
		if strings.Contains(res.Typst, forbidden) {
			t.Fatalf("FormulaRed leaked expanded TeX or unescaped executable payload %q:\n%s", forbidden, res.Typst)
		}
	}

	// 2. FormulaUnsupported 默认严格模式仍拒导；仅显式开启 FormulaFallback 才局部回退，
	// 且 FormulaFallbacks 为 FormulaErrors 的子集（不重复加总）。
	mixedMD := inlineRaw + "\n\n" + `$\def\X{1}\X$`
	var ce *ConvertError
	if _, strictErr := Convert(mixedMD, DocOptions{Render: render.Options{NoCoverTitle: true}}); !errors.As(strictErr, &ce) || ce.Kind != FormulaUnsupported {
		t.Fatalf("strict mode must still reject FormulaUnsupported, got: %v", strictErr)
	}
	fbRes, fbErr := Convert(mixedMD, DocOptions{FormulaFallback: true, Render: render.Options{NoCoverTitle: true}})
	if fbErr != nil {
		t.Fatalf("FormulaFallback=true failed: %v", fbErr)
	}
	if fbRes.Stats.FormulaErrors != 2 || fbRes.Stats.FormulaFallbacks != 2 || fbRes.Stats.FormulaFallbacks > fbRes.Stats.FormulaErrors {
		t.Fatalf("FormulaFallbacks must be subset of FormulaErrors (want 2/2), got %+v", fbRes.Stats)
	}
}
