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
		// 化学同位素、水合物、配合物方括号、条件反应箭头与 \pu 宏
		`\ce{^{14}C}`:                        `{{}^{14}\mathrm{C}}`,
		`\ce{^{235}_{92}U}`:                  `{{}^{235}_{92}\mathrm{U}}`,
		`\ce{CuSO4.5H2O}`:                    `{\mathrm{Cu}\mathrm{S}\mathrm{O}_{4}\cdot 5\,\mathrm{H}_{2}\mathrm{O}}`,
		`\ce{CuSO4*5H2O}`:                    `{\mathrm{Cu}\mathrm{S}\mathrm{O}_{4}\cdot 5\,\mathrm{H}_{2}\mathrm{O}}`,
		`\ce{[Fe(CN)6]^{4-}}`:                `{[\mathrm{Fe}(\mathrm{C}\mathrm{N})_{6}]^{4-}}`,
		`\ce{2H2O2 ->[\Delta] 2H2O + O2}`:    `{2\,\mathrm{H}_{2}\mathrm{O}_{2} \xrightarrow{\Delta} 2\,\mathrm{H}_{2}\mathrm{O} + \mathrm{O}_{2}}`,
		`\ce{H2 + O2 ->[H2O][cat.] H2O}`:     `{\mathrm{H}_{2} + \mathrm{O}_{2} \xrightarrow[\text{cat.}]{\mathrm{H}_{2}\mathrm{O}} \mathrm{H}_{2}\mathrm{O}}`,
		`\ce{N2 + 3H2 <=>[Fe][\Delta] 2NH3}`: `{\mathrm{N}_{2} + 3\,\mathrm{H}_{2} \xrightleftharpoons[\Delta]{\mathrm{Fe}} 2\,\mathrm{N}\mathrm{H}_{3}}`,
		`\pu{123 kJ mol-1}`:                  `{123\,\mathrm{kJ}\,{\mathrm{mol}}^{-1}}`,
		`\pu{1.2e-3 M}`:                      `{1.2\times 10^{-3}\,\mathrm{M}}`,
		// 字面单位白名单、不确定度、数值区间、角度、扩充命令单位与多字符微分变量
		`\SI{50}{MHz}`:             `{50\,\mathrm{MHz}}`,
		`\qty{10}{dBm}`:            `{10\,\mathrm{dBm}}`,
		`\SI{12(3)}{\meter}`:       `{12(3)\,\mathrm{m}}`,
		`\num{1.23(4)e-5}`:         `{1.23(4)\times 10^{-5}}`,
		`\SIrange{10}{20}{\meter}`: `{10\text{--}20\,\mathrm{m}}`,
		`\qtyrange{1.5}{3.0}{GHz}`: `{1.5\text{--}3.0\,\mathrm{GHz}}`,
		`\ang{45}`:                 `{45{}^{\circ}}`,
		`\ang{1;2;3}`:              `{1{}^{\circ}2{}^{\prime}3{}^{\prime\prime}}`,
		`\SI{1.54}{\angstrom}`:     `{1.54\,\text{\AA}}`,
		`\pdv{u_x}{t}`:             `{\frac{\partial{u_x}}{\partial{t}}}`,
		`\dv[3]{T_{eff}}{x_0}`:     `{\frac{\mathrm{d}^{3}{T_{eff}}}{\mathrm{d}{x_0}^{3}}}`,
	}
	for raw, want := range cases {
		got, ok, bad := expandScientific(raw)
		if !ok || bad || got != want {
			t.Errorf("%s → %q (ok=%v bad=%v); want %q", raw, got, ok, bad, want)
		}
		if again, changed, _ := expandScientific(got); changed || again != got {
			t.Error("not idempotent", raw)
		}
	}
}

func TestScientificNoGuess(t *testing.T) {
	for _, s := range []string{
		`\ce{Xx2}`, `\ce{Fe3+}`, `\ce{C-C}`, `\ce{H2 ->[\unknown{x}] H2}`, `\ce{H2 ->[cat. H2}`,
		`\ce{Mg(OH2}`, `\ce{[Fe(CN)6)}`, `\ce{CuSO4..5H2O}`, `\ce{2}`,
		`\SI{12(3a)}{\meter}`, `\SI{12()}{\meter}`, `\SI{3}{\unknown}`, `\si{\kilo}`, `\si{\per\per\meter}`, `\si{\second\per}`,
		`\qty(x)`, `\qty{1}{x}`, `\pu{5 apples}`, `\ang{1;2;3;4}`,
		`\dv{f+g}{x}`, `\pdv{f}{x}{y}`, `\pdv[n]{f}{x}`, `\num{3}+\ce{?}`,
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
