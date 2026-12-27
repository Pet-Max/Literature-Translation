package render

import (
	"testing"
)

func TestScientificGrammar(t *testing.T) {
	cases := map[string]string{
		`\SI{9.81}{\meter\per\second\squared}`:    `{9.81\,\mathrm{m}\,{\mathrm{s}}^{-2}}`,
		`\qty{1.20e-3}{\micro\ampere}`:            `{1.20\times 10^{-3}\,\mu\mathrm{A}}`,
		`\num{-1.00E+6}`:                          `{-1.00\times 10^{+6}}`,
		`\si{\kilogram\meter\per\second\squared}`: `{\mathrm{kg}\,\mathrm{m}\,{\mathrm{s}}^{-2}}`,
		`\unit{\mega\ohm}`:                        `{\mathrm{M}\Omega}`,
		`\dv{f}{x}`:                               `{\frac{\mathrm{d}{f}}{\mathrm{d}{x}}}`,
		`\pdv[2]{\psi}{x}`:                        `{\frac{\partial^{2}{\psi}}{\partial{x}^{2}}}`,
		`\ce{2H2 + O2 -> 2H2O}`:                   `{2\,\mathrm{H}_{2} + \mathrm{O}_{2} \rightarrow 2\,\mathrm{H}_{2}\mathrm{O}}`,
		`\ce{SO4^{2-}(aq)}`:                       `{\mathrm{S}\mathrm{O}_{4}^{2-}\mathrm{(aq)}}`,
		`\ce{Ca(OH)2}`:                            `{\mathrm{Ca}(\mathrm{O}\mathrm{H})_{2}}`,
		`\ce{Co + CO}`:                            `{\mathrm{Co} + \mathrm{C}\mathrm{O}}`,
		`\ce{Na+ + Cl-}`:                          `{\mathrm{Na}^{+} + \mathrm{Cl}^{-}}`,
	}
	for raw, want := range cases {
		got, ok, bad := expandScientific(raw)
		if !ok || bad || got != want {
			t.Errorf("%s → %q; want %q", raw, got, want)
		}
		if again, changed, _ := expandScientific(got); changed || again != got {
			t.Error("not idempotent", raw)
		}
	}
}

func TestScientificNoGuess(t *testing.T) {
	for _, s := range []string{
		`\ce{Xx2}`, `\ce{Fe3+}`, `\ce{C-C}`, `\ce{H2 ->[cat.] H2}`, `\ce{Mg(OH2}`, `\ce{2}`,
		`\SI{12(3)}{\meter}`, `\SI{3}{\unknown}`, `\si{\kilo}`, `\si{\per\per\meter}`, `\si{\second\per}`,
		`\qty(x)`, `\qty{1}{x}`, `\dv{f+g}{x}`, `\pdv{f}{x}{y}`, `\pdv[n]{f}{x}`, `\num{3}+\ce{?}`,
		`\newcommand{\ce}[1]{#1}\ce{H2O}`, `\ce{\num{3}}`, `\ce{H2O`,
	} {
		if v, changed, bad := expandScientific(s); v != s || changed || !bad {
			t.Errorf("unsafe or silent: %s → %s", s, v)
		}
	}
	for _, s := range []string{
		`\text{\ce{H2O}}`, `\verb|\ce{H2O}|`, `\url{\ce{H2O}}`, `\TextOrMath{\ce{H2O}}{b}`, `x%\ce{H2O}`,
		`\\ce{H2O}`, `\centerline{a}`, `\num@{2}`, `\tag{\num{2}}`,
	} {
		if v, changed, bad := expandScientific(s); v != s || changed || bad {
			t.Errorf("not literal: %s → %s", s, v)
		}
	}
}
