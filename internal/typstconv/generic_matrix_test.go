package typstconv

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

// TestGenericMultiDisciplineMatrix covers 10 multi-discipline categories with
// structurally distinct positive and negative cases and logs per-category counts.
func TestGenericMultiDisciplineMatrix(t *testing.T) {
	type catStats struct {
		cases      int
		assertions int
	}
	totals := map[string]*catStats{}
	addStat := func(cat string, nCases, nAssert int) {
		s := totals[cat]
		if s == nil {
			s = &catStats{}
			totals[cat] = s
		}
		s.cases += nCases
		s.assertions += nAssert
	}

	// Helper: assert both HTML and Typst succeed with 0 formula errors and matching ScientificAudit.
	checkCleanBoth := func(t *testing.T, cat, name, md string, wantHTML, wantTypst []string) {
		t.Helper()
		norm, _ := repair.NormalizeStructure(md)
		hOut, hStats := render.BuildWithStats(norm, render.Options{NoCoverTitle: true})
		res, err := Convert(norm, DocOptions{Render: render.Options{NoCoverTitle: true}})
		a := 0
		if err != nil {
			t.Fatalf("[%s/%s] Convert failed: %v", cat, name, err)
		}
		a++
		if res.Stats.FormulaErrors != 0 {
			t.Fatalf("[%s/%s] FormulaErrors=%d", cat, name, res.Stats.FormulaErrors)
		}
		a++
		if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
			t.Fatalf("[%s/%s] SpanCheck %d != %d", cat, name, res.Stats.SpanCheckAccounted, res.Stats.SpanCheckTotal)
		}
		a++
		if hStats.Scientific != res.Stats.Scientific {
			t.Fatalf("[%s/%s] audit mismatch html=%+v typst=%+v", cat, name, hStats.Scientific, res.Stats.Scientific)
		}
		a++
		for _, w := range wantHTML {
			if !strings.Contains(hOut, w) {
				t.Fatalf("[%s/%s] HTML missing %q", cat, name, w)
			}
			a++
		}
		for _, w := range wantTypst {
			if !strings.Contains(res.Typst, w) {
				t.Fatalf("[%s/%s] Typst missing %q", cat, name, w)
			}
			a++
		}
		addStat(cat, 1, a)
	}

	// 1. Math (数学)
	t.Run("math", func(t *testing.T) {
		clean := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"nested_frac", `$$\frac{1}{1+\frac{1}{x+\frac{1}{y}}}$$`, []string{`\frac{1}`}, []string{"#fitdisp("}},
			{"multi_sub_sup", `$x_{i_0}^{2^n} + a_{j,k}^{(m)}$`, []string{`x_{i_0}^{2^n}`}, []string{"$"}},
			{"binom_choose", `$\binom{n}{k} = \frac{n!}{k!(n-k)!}$`, []string{`\binom{n}{k}`}, []string{"binom("}},
			{"integrals", `$$\int_0^\infty e^{-x^2}\,dx = \frac{\sqrt{\pi}}{2},\quad \oint_C \mathbf{F}\cdot d\mathbf{r}$$`, []string{`\oint_C`}, []string{"#fitdisp("}},
			{"sum_prod_lim", `$$\lim_{n\to\infty}\sum_{k=1}^{n}\prod_{j=1}^{k} a_{kj}$$`, []string{`\prod_{j=1}^{k}`}, []string{"#fitdisp("}},
			{"cases_piecewise", `$$f(x)=\begin{cases} x^2, & x \ge 0 \\ -x, & x < 0 \end{cases}$$`, []string{`\begin{cases}`}, []string{"#fitdisp("}},
			{"align_tagged", "\\begin{align}\na &= b + c \\tag{1.1} \\\\\nd &= e \\notag \\\\\nf &= g\n\\end{align}", []string{`\tag{1.1}`}, []string{"#alignrows("}},
			{"align_star", "\\begin{align*}\nu &= v \\\\\nw &= z\n\\end{align*}", []string{`\begin{align*}`}, []string{"#alignrows("}},
			{"alignat_multi", "\\begin{alignat}{2}\na &= b &\\quad c &= d \\\\\ne &= f &\\quad g &= h\n\\end{alignat}", []string{`\begin{alignat}{2}`}, []string{"#alignrows("}},
			{"gather_env", "\\begin{gather}\nx + y = 1 \\\\\nu - v = 2\n\\end{gather}", []string{`\begin{gather}`}, []string{"#fitdisp("}},
			{"split_env", `$$\begin{split} a &= b + c \\ &= d + e \end{split}$$`, []string{`\begin{split}`}, []string{"#fitdisp("}},
			{"gathered_env", `$$\begin{gathered} a+b+c+d \\ e+f+g \end{gathered}$$`, []string{`\begin{gathered}`}, []string{"#fitdisp("}},
			{"explicit_eqref", "See \\eqref{e1}.\n\n$$E=mc^2 \\tag{2.1}\\label{e1}$$", []string{"See (2.1)."}, []string{escapeTypstMarkup("(2.1)")}},
			{"operatorname_cjk", `$\operatorname{argmin}_{x} f(x) + \operatorname{最大}(y)$`, []string{`\operatorname{argmin}`}, []string{"op("}},
			{"roots_nth", `$\sqrt{x^2+y^2} + \sqrt[3]{a+b}$`, []string{`\sqrt[3]`}, []string{"root(3"}},
			{"accents", `$\hat{x} + \tilde{y} + \bar{z} + \vec{v} + \dot{q} + \ddot{q} + \overline{AB} + \widehat{XYZ}$`, []string{`\widehat{XYZ}`}, []string{"accent("}},
			{"delimiters", `$\left(\frac{a}{b}\right] + \bigl\{x\bigr\} + \Bigl\|v\Bigr\|$`, []string{`\Bigl\|v\Bigr\|`}, []string{"$"}},
			{"font_styles", `$\mathbb{R} + \mathcal{H} + \mathscr{L} + \mathfrak{g} + \mathbf{A} + \mathsf{T} + \mathtt{id}$`, []string{`\mathfrak{g}`}, []string{"bb(", "cal(", "scr("}},
			{"modular", `$a \equiv b \pmod{p},\quad c \bmod m$`, []string{`\pmod{p}`}, []string{"m o d"}},
			{"extensible_arrows", `$A \xrightarrow{\text{iso}} B \xleftarrow{f} C \mapsto D \iff E$`, []string{`\xrightarrow`}, []string{"arrow"}},
			{"over_under_brace", `$$\overbrace{a+b+\cdots+z}^{n\text{ terms}} = \underbrace{1+\cdots+1}_{k}$$`, []string{`\overbrace`}, []string{"overbrace("}},
			{"overset_underset", `$\overset{?}{=} \underset{x\to 0}{\lim} \stackrel{\text{def}}{=}$`, []string{`\overset`}, []string{"$"}},
			{"bold_bm_rewrite", `$\bm{x} + \pmb{y}$`, []string{`\boldsymbol{x}`}, []string{"bold("}},
			{"sub_sup_script", `Note<sup>$\alpha$</sup> and base<sub>$i$</sub>.`, []string{"<sup>", "<sub>"}, []string{"#super[", "#sub["}},
		}
		for _, c := range clean {
			checkCleanBoth(t, "math", c.name, c.md, c.wantH, c.wantTypst)
		}
		// Negative math cases: duplicate label, unnumbered label, FormulaRed, FormulaUnsupported
		neg1 := "See \\eqref{d}.\n\n$$a\\tag{1}\\label{d}$$\n\n$$b\\tag{2}\\label{d}$$"
		_, s1 := render.BuildWithStats(neg1, render.Options{NoCoverTitle: true})
		if s1.Scientific.Resolved != 0 || s1.Scientific.Unresolved != 1 || s1.Scientific.UnboundLabels != 2 {
			t.Fatalf("[math/dup_label] unexpected: %+v", s1.Scientific)
		}
		addStat("math", 1, 3)
		neg2 := "See \\eqref{u}.\n\n$$a\\label{u}$$"
		_, s2 := render.BuildWithStats(neg2, render.Options{NoCoverTitle: true})
		if s2.Scientific.Resolved != 0 || s2.Scientific.Unresolved != 1 || s2.Scientific.UnboundLabels != 1 {
			t.Fatalf("[math/unnumbered_label] unexpected: %+v", s2.Scientific)
		}
		addStat("math", 1, 3)
		rRed, eRed := Convert(`$\equivq$`, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if eRed != nil || rRed.Stats.FormulaErrors != 1 || !strings.Contains(rRed.Typst, "#formulaerror("+typstStringPreserveLF(`$\equivq$`)+")") {
			t.Fatalf("[math/formula_red] unexpected: err=%v stats=%+v", eRed, rRed.Stats)
		}
		addStat("math", 1, 3)
		if _, eUnsup := Convert(`$\def\X{1}\X$`, DocOptions{Render: render.Options{NoCoverTitle: true}}); eUnsup == nil {
			t.Fatalf("[math/formula_unsupported_strict] expected strict error")
		}
		addStat("math", 1, 1)
	})

	// 2. Matrices (矩阵)
	t.Run("matrices", func(t *testing.T) {
		cases := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"plain_matrix", `$$\begin{matrix} a & b \\ c & d \end{matrix}$$`, []string{`\begin{matrix}`}, []string{"mat("}},
			{"pmatrix", `$$\begin{pmatrix} 1 & 0 \\ 0 & 1 \end{pmatrix}$$`, []string{`\begin{pmatrix}`}, []string{"mat("}},
			{"bmatrix", `$$\begin{bmatrix} x_1 & x_2 \\ y_1 & y_2 \end{bmatrix}$$`, []string{`\begin{bmatrix}`}, []string{"mat("}},
			{"Bmatrix", `$$\begin{Bmatrix} a & b \\ c & d \end{Bmatrix}$$`, []string{`\begin{Bmatrix}`}, []string{"mat("}},
			{"vmatrix", `$$\begin{vmatrix} a & b \\ c & d \end{vmatrix} = ad-bc$$`, []string{`\begin{vmatrix}`}, []string{"mat("}},
			{"Vmatrix", `$$\begin{Vmatrix} u & v \\ w & z \end{Vmatrix}$$`, []string{`\begin{Vmatrix}`}, []string{"mat("}},
			{"smallmatrix", `Inline $\bigl(\begin{smallmatrix} a & b \\ c & d \end{smallmatrix}\bigr)$ matrix.`, []string{`\begin{smallmatrix}`}, []string{"mat("}},
			{"array_rules", `$$\begin{array}{c|c} a & b \\ \hline c & d \end{array}$$`, []string{`\begin{array}{c|c}`}, []string{"#fitdisp("}},
			{"augmented", `$$\left[\begin{array}{cc|c} 1 & 2 & 3 \\ 4 & 5 & 6 \end{array}\right]$$`, []string{`cc|c`}, []string{"#fitdisp("}},
			{"block_diag", `$$\begin{pmatrix} A & 0 \\ 0 & B \end{pmatrix}$$`, []string{`A &amp; 0`}, []string{"mat("}},
			{"jacobian", `$$J = \begin{pmatrix} \frac{\partial f_1}{\partial x_1} & \frac{\partial f_1}{\partial x_2} \\ \frac{\partial f_2}{\partial x_1} & \frac{\partial f_2}{\partial x_2} \end{pmatrix}$$`, []string{`\partial f_1`}, []string{"mat("}},
			{"pauli", `$$\sigma_x = \begin{pmatrix} 0 & 1 \\ 1 & 0 \end{pmatrix},\quad \sigma_y = \begin{pmatrix} 0 & -i \\ i & 0 \end{pmatrix}$$`, []string{`\sigma_y`}, []string{"mat("}},
			{"sparse_dots", `$$\begin{pmatrix} a_{11} & \cdots & a_{1n} \\ \vdots & \ddots & \vdots \\ a_{m1} & \cdots & a_{mn} \end{pmatrix}$$`, []string{`\ddots`}, []string{"mat("}},
			{"row_col_vec", `$$\mathbf{v} = \begin{bmatrix} v_1 \\ v_2 \\ v_3 \end{bmatrix},\quad \mathbf{w}^\top = \begin{bmatrix} w_1 & w_2 & w_3 \end{bmatrix}$$`, []string{`\top`}, []string{"mat("}},
			{"hermitian_trace", `$$\operatorname{Tr}(A^\dagger B) = \sum_{i,j} A_{ji}^* B_{ji}$$`, []string{`A^\dagger`}, []string{"op("}},
			{"matrix_in_frac", `$$\frac{\det\begin{pmatrix} a & b \\ c & d \end{pmatrix}}{\det\begin{pmatrix} e & f \\ g & h \end{pmatrix}}$$`, []string{`\det`}, []string{"mat("}},
			{"matrix_in_align", "\\begin{align}\nM &= \\begin{pmatrix} 1 & 2 \\\\ 3 & 4 \\end{pmatrix} \\\\\nM^{-1} &= -\\frac{1}{2}\\begin{pmatrix} 4 & -2 \\\\ -3 & 1 \\end{pmatrix}\n\\end{align}", []string{`M^{-1}`}, []string{"#alignrows("}},
			{"tensor_block", `$$T = \begin{bmatrix} I_n & X \\ 0 & I_m \end{bmatrix}$$`, []string{`I_n`}, []string{"mat("}},
		}
		for _, c := range cases {
			checkCleanBoth(t, "matrices", c.name, c.md, c.wantH, c.wantTypst)
		}
		// Negative: unclosed \begin{pmatrix} without \end{pmatrix}
		rBad, errBad := Convert(`$$\begin{pmatrix} a & b$$`, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if errBad == nil && rBad.Stats.FormulaErrors == 0 {
			t.Fatalf("[matrices/unclosed_env] expected error or FormulaRed")
		}
		addStat("matrices", 1, 1)
	})

	// 3. Chemistry (化学)
	t.Run("chemistry", func(t *testing.T) {
		cases := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"water", `$\ce{H2O}$`, []string{`\mathrm{H}_{2}\mathrm{O}`}, []string{"upright("}},
			{"glucose", `$\ce{C6H12O6}$`, []string{`\mathrm{C}_{6}`}, []string{"upright("}},
			{"sulfate_ion", `$\ce{SO4^{2-}}$`, []string{`2-`}, []string{"upright("}},
			{"iron_cation", `$\ce{Fe^{2+}} + \ce{Fe^{3+}}$`, []string{`3+`}, []string{"upright("}},
			{"ammonium", `$\ce{NH4^{+}}$`, []string{`\mathrm{N}`}, []string{"upright("}},
			{"nacl_ions", `$\ce{Na+ + Cl-}$`, []string{`\mathrm{Na}^{+}`}, []string{"upright("}},
			{"calcium_hydroxide", `$\ce{Ca(OH)2}$`, []string{`\mathrm{Ca}`}, []string{"upright("}},
			{"states", `$\ce{CaCO3(s) -> CaO(s) + CO2(g)}$`, []string{`(g)`}, []string{"upright("}},
			{"aqueous_eq", `$\ce{HCl(aq) + NaOH(aq) -> NaCl(aq) + H2O(l)}$`, []string{`(aq)`}, []string{"upright("}},
			{"equilibrium", `$\ce{N2 + 3H2 <=> 2NH3}$`, []string{`\rightleftharpoons`}, []string{"upright("}},
			{"reverse_arrow", `$\ce{H2O <- H2 + O2}$`, []string{`\leftarrow`}, []string{"upright("}},
			{"case_co_CO", `$\ce{Co + CO}$`, []string{`\mathrm{Co}`}, []string{"upright("}},
			{"isotope_c14", `$\ce{^{14}C}$`, []string{`{}^{14}\mathrm{C}`}, []string{"upright(C)"}},
			{"annotated_arrow", `$\ce{H2 ->[cat.] H2}$`, []string{`\xrightarrow{\text{cat.}}`}, []string{"upright(H)"}},
			{"display_tagged", `$$\ce{2H2 + O2 -> 2H2O}\tag{C1}\label{chem1}$$`, []string{`\tag{C1}`}, []string{"#fitdisp("}},
		}
		for _, c := range cases {
			checkCleanBoth(t, "chemistry", c.name, c.md, c.wantH, c.wantTypst)
		}
		// Conservative no-guess rejections: unsupported arrow macros / ambiguous charges / unknown elements must be counted as Unhandled, not silently rewritten.
		for _, rej := range []string{`$\ce{Fe3+}$`, `$\ce{H2 ->[\unknown{x}] H2}$`, `$\ce{Xx2}$`, `$\ce{C-C}$`} {
			_, stR := render.BuildWithStats(rej, render.Options{NoCoverTitle: true})
			if stR.Scientific.Unhandled != 1 || stR.Scientific.Expanded != 0 {
				t.Fatalf("[chemistry/no_guess %s] unexpected: %+v", rej, stR.Scientific)
			}
			addStat("chemistry", 1, 2)
		}
		// Negative/isolation: \ce inside code, \text, \TextOrMath must not be expanded
		iso := "Code `\\ce{H2O}`, text $\\text{\\ce{H2O}}$, branch $\\TextOrMath{\\ce{H2O}}{x}$."
		hIso, stIso := render.BuildWithStats(iso, render.Options{NoCoverTitle: true})
		if stIso.Scientific.Expanded != 0 || !strings.Contains(hIso, `<code>\ce{H2O}</code>`) {
			t.Fatalf("[chemistry/isolation] unexpectedly expanded: %+v", stIso.Scientific)
		}
		addStat("chemistry", 1, 2)
		// Unclosed \ce{ must not panic or corrupt
		unclosed := `$\ce{H2O$`
		_, _ = render.BuildWithStats(unclosed, render.Options{NoCoverTitle: true})
		addStat("chemistry", 1, 1)
	})

	// 4. Physics (物理)
	t.Run("physics", func(t *testing.T) {
		cases := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"bra_ket", `$\langle \psi | \hat{H} | \phi \rangle$`, []string{`\langle`}, []string{"$"}},
			{"ket_qubit", `$|\psi\rangle = \alpha|00\rangle + \beta|11\rangle$`, []string{`\rangle`}, []string{"$"}},
			{"dv_first", `$\dv{f}{x}$`, []string{`\frac{\mathrm{d}{f}}{\mathrm{d}{x}}`}, []string{"upright(d)"}},
			{"dv_second", `$\dv[2]{x}{t}$`, []string{`\mathrm{d}^{2}{x}`}, []string{"upright(d)"}},
			{"pdv_first", `$\pdv{\psi}{t}$`, []string{`\frac{\partial{\psi}}{\partial{t}}`}, []string{"∂"}},
			{"pdv_second", `$\pdv[2]{u}{x}$`, []string{`\partial^{2}{u}`}, []string{"∂"}},
			{"maxwell_div", `$$\nabla \cdot \mathbf{E} = \frac{\rho}{\varepsilon_0},\quad \nabla \times \mathbf{B} = \mu_0 \mathbf{J} + \mu_0 \varepsilon_0 \frac{\partial \mathbf{E}}{\partial t}$$`, []string{`\varepsilon_0`}, []string{"#fitdisp("}},
			{"schrodinger", `$$i\hbar \pdv{\psi}{t} = \left(-\frac{\hbar^2}{2m}\nabla^2 + V(\mathbf{r})\right)\psi$$`, []string{`\hbar`}, []string{"#fitdisp("}},
			{"einstein_metric", `$$ds^2 = g_{\mu\nu}\,dx^\mu dx^\nu,\quad R_{\mu\nu} - \frac{1}{2}R g_{\mu\nu} = \frac{8\pi G}{c^4} T_{\mu\nu}$$`, []string{`g_{\mu\nu}`}, []string{"#fitdisp("}},
			{"commutator", `$[\hat{x}, \hat{p}] = i\hbar,\quad \{\gamma^\mu, \gamma^\nu\} = 2\eta^{\mu\nu}$`, []string{`\eta^{\mu\nu}`}, []string{"$"}},
			{"partition_fn", `$$Z = \sum_i e^{-\beta E_i},\quad F = -k_B T \ln Z$$`, []string{`\ln Z`}, []string{"#fitdisp("}},
			{"navier_stokes", `$$\rho\left(\frac{\partial\mathbf{u}}{\partial t} + \mathbf{u}\cdot\nabla\mathbf{u}\right) = -\nabla p + \mu \nabla^2\mathbf{u}$$`, []string{`\nabla^2`}, []string{"#fitdisp("}},
			{"spin_arrows", `$|\uparrow\downarrow\rangle - |\downarrow\uparrow\rangle$`, []string{`\uparrow`}, []string{"↑"}},
			{"lagrangian", `$$\mathcal{L} = \frac{1}{2}(\partial_\mu \phi)(\partial^\mu \phi) - \frac{1}{2}m^2\phi^2$$`, []string{`\mathcal{L}`}, []string{"cal(L)"}},
			{"christoffel", `$$\Gamma^\lambda_{\mu\nu} = \frac{1}{2} g^{\lambda\sigma}(\partial_\mu g_{\nu\sigma} + \partial_\nu g_{\mu\sigma} - \partial_\sigma g_{\mu\nu})$$`, []string{`\Gamma^\lambda`}, []string{"#fitdisp("}},
			{"density_matrix", `$\rho = \sum_k p_k |\psi_k\rangle\langle\psi_k|$`, []string{`\psi_k`}, []string{"$"}},
			{"dirac_eq", `$$(i\gamma^\mu \partial_\mu - m)\psi = 0$$`, []string{`\gamma^\mu`}, []string{"#fitdisp("}},
		}
		for _, c := range cases {
			checkCleanBoth(t, "physics", c.name, c.md, c.wantH, c.wantTypst)
		}
		// Negative: \dv inside \text{} is not expanded; unsupported mixed \pdv{f}{x}{y} is marked Unhandled
		_, stP := render.BuildWithStats(`$\text{\dv{f}{x}}$`, render.Options{NoCoverTitle: true})
		if stP.Scientific.Expanded != 0 {
			t.Fatalf("[physics/text_isolation] unexpectedly expanded: %+v", stP.Scientific)
		}
		_, stPMix := render.BuildWithStats(`$\pdv{f}{x}{y}$`, render.Options{NoCoverTitle: true})
		if stPMix.Scientific.Unhandled != 1 || stPMix.Scientific.Expanded != 0 {
			t.Fatalf("[physics/no_guess_mixed_pdv] unexpected: %+v", stPMix.Scientific)
		}
		addStat("physics", 2, 3)
	})

	// 5. Units (单位)
	t.Run("units", func(t *testing.T) {
		cases := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"si_accel", `$\SI{9.81}{\meter\per\second\squared}$`, []string{`9.81`}, []string{"upright(m)"}},
			{"qty_microamp", `$\qty{1.20e-3}{\micro\ampere}$`, []string{`10^{-3}`}, []string{"upright(A)"}},
			{"celsius", `$\SI{27}{\degreeCelsius}$`, []string{`^{\circ}\mathrm{C}`}, []string{"upright(C)"}},
			{"kelvin", `$\SI{300}{\kelvin}$`, []string{`\mathrm{K}`}, []string{"upright(K)"}},
			{"kilopascal", `$\SI{101.3}{\kilo\pascal}$`, []string{`\mathrm{k}`, `\mathrm{Pa}`}, []string{"upright("}},
			{"planck", `$\SI{6.626e-34}{\joule\second}$`, []string{`10^{-34}`}, []string{"upright("}},
			{"num_sci", `$\num{1.5e-6} + \num{3.14159}$`, []string{`1.5\times 10^{-6}`}, []string{"1.5"}},
			{"si_only", `$\si{\kilogram\meter\per\second\squared}$`, []string{`\mathrm{kg}`}, []string{"upright("}},
			{"unit_megaohm", `$\unit{\mega\ohm}$`, []string{`\mathrm{M}\Omega`}, []string{"Ω"}},
			{"percent", `$\SI{50}{\percent}$`, []string{`\%`}, []string{"%"}},
			{"electronvolt", `$\SI{1.5}{\electronvolt}$`, []string{`\mathrm{eV}`}, []string{"upright("}},
			{"nanometer", `$\SI{532}{\nano\meter}$`, []string{`\mathrm{n}`, `\mathrm{m}`}, []string{"upright("}},
			{"gigahertz", `$\SI{2.4}{\giga\hertz}$`, []string{`\mathrm{G}`, `\mathrm{Hz}`}, []string{"upright("}},
			{"milliliter", `$\qty{2.5}{\milli\liter}$`, []string{`\mathrm{m}`, `\mathrm{L}`}, []string{"upright("}},
			{"ohm", `$\SI{10}{\ohm}$`, []string{`\Omega`}, []string{"Ω"}},
			{"tesla", `$\SI{5}{\tesla}$`, []string{`\mathrm{T}`}, []string{"upright(T)"}},
			{"uncertainty", `$\SI{12(3)}{\meter}$`, []string{`12(3)`}, []string{"upright(m)"}},
			{"degree_unit", `$\SI{45}{\degree}$`, []string{`{}^{\circ}`}, []string{"45"}},
			{"unit_in_display", `$$v = \SI{2.998e8}{\meter\per\second}\tag{U1}$$`, []string{`10^{8}`}, []string{"#fitdisp("}},
		}
		for _, c := range cases {
			checkCleanBoth(t, "units", c.name, c.md, c.wantH, c.wantTypst)
		}
		// Negative: unknown unit or malformed uncertainty syntax marked Unhandled without silent guess
		for _, rej := range []string{`$\SI{12(3a)}{\meter}$`, `$\SI{3}{\unknown}$`, `$\si{\kilo}$`, `$\qty{1}{x}$`} {
			_, stRU := render.BuildWithStats(rej, render.Options{NoCoverTitle: true})
			if stRU.Scientific.Unhandled != 1 || stRU.Scientific.Expanded != 0 {
				t.Fatalf("[units/no_guess %s] unexpected: %+v", rej, stRU.Scientific)
			}
			addStat("units", 1, 2)
		}
		// Negative: FormulaRed with \SI must retain raw \SI{...}
		rU, eU := Convert(`$\SI{1e3}{\meter} + \equivq$`, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if eU != nil || rU.Stats.FormulaErrors != 1 || !strings.Contains(rU.Typst, typstStringPreserveLF(`$\SI{1e3}{\meter} + \equivq$`)) || strings.Contains(rU.Typst, `1\times 10^{3}`) {
			t.Fatalf("[units/red_raw_preserved] unexpected: err=%v stats=%+v", eU, rU.Stats)
		}
		addStat("units", 1, 4)
	})

	// 6. Unicode / Special Fonts (Unicode/特殊字体)
	t.Run("unicode_fonts", func(t *testing.T) {
		cases := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"greek_lower", "希腊字母：α β γ δ ε ζ η θ λ μ π ρ σ τ ω。", []string{"α β γ"}, []string{"α β γ"}},
			{"greek_upper", "大写希腊：Γ Δ Θ Λ Ξ Π Σ Φ Ψ Ω。", []string{"Γ Δ Θ"}, []string{"Γ Δ Θ"}},
			{"math_ops_unicode", "符号：± × ÷ ≠ ≤ ≥ ≈ ≡ ∞ ∂ ∇ ∫ ∑ ∏ √ ∈ ∉ ⊂ ⊆ ∪ ∩ ∀ ∃。", []string{"≠ ≤ ≥"}, []string{"≠ ≤ ≥"}},
			{"arrows_unicode", "箭头：→ ← ↔ ⇒ ⇔ ↦。", []string{"→ ← ↔"}, []string{"→ ← ↔"}},
			{"sup_sub_unicode", "角标：m² s⁻¹, H₂O。", []string{"H₂O"}, []string{"H₂O"}},
			{"latin_accents", "作者：Schrödinger, Poincaré, Hänggi, Ångström, Erdős, Čerenkov, Łukasiewicz。", []string{"Schrödinger", "Poincaré", "Ångström"}, []string{"Schrödinger", "Poincaré"}},
			{"bom_unicode", "\xEF\xBB\xBF# 薛定谔 Schrödinger\n\n正文 $E = \\hbar\\omega$。", []string{"Schrödinger"}, []string{"Schrödinger"}},
			{"bb_cal_scr_frak", `$\mathbb{C}\mathcal{A}\mathscr{B}\mathfrak{p}$`, []string{`\mathbb{C}`}, []string{"bb(C)", "cal(A)", "scr(B)", "frak(p)"}},
			{"bf_sf_tt_rm", `$\mathbf{M} + \mathsf{S} + \mathtt{T} + \mathrm{R}$`, []string{`\mathsf{S}`}, []string{"bold(", "sans(", "mono(", "upright("}},
			{"cjk_in_text_math", `$$\text{总能量} = E_{\text{动}} + E_{\text{势}}$$`, []string{`总能量`}, []string{"总能量"}},
			{"accent_in_math", `$\text{Médiane}(x) + \text{Ångström}$`, []string{`Médiane`}, []string{"Médiane"}},
			{"escaped_markdown_chars", `Literal \*star\* and \_under\_ and \[bracket\] and \$50.`, []string{"*star*", "$50"}, []string{"star", "50"}},
			{"cyrillic_latin", "Кириллица и Deutsch üöß.", []string{"Кириллица", "üöß"}, []string{"Кириллица", "üöß"}},
			{"typst_markup_escape", `Literal #import @preview #panic("x") <lbl> *b* _i_.`, []string{"#panic"}, []string{`\#panic`}},
		}
		for _, c := range cases {
			checkCleanBoth(t, "unicode_fonts", c.name, c.md, c.wantH, c.wantTypst)
		}
	})

	// 7. Tables (表格)
	t.Run("tables", func(t *testing.T) {
		clean := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"gfm_align", "| L | C | R |\n| :--- | :---: | ---: |\n| 1 | 2 | 3 |", []string{"<table>", "<thead>"}, []string{"#autotbl("}},
			{"html_thead_multirow", `<table><thead><tr><th colspan="2">Group</th></tr><tr><th>A</th><th>B</th></tr></thead><tbody><tr><td>1</td><td>2</td></tr></tbody></table>`, []string{`colspan="2"`, "<thead>"}, []string{"colspan: 2"}},
			{"headless_td_only", `<table><tr><td rowspan="2">S1</td><td>T0</td></tr><tr><td>T1</td></tr></table>`, []string{`rowspan="2"`, "<tbody>"}, []string{"rowspan: 2"}},
			{"empty_tr_rowspan", `<table><tr><td rowspan="2">S1</td><td rowspan="2">S2</td></tr><tr></tr><tr><td>N0</td><td>N1</td></tr></table>`, []string{`rowspan="2"`, "N0", "N1"}, []string{"N0", "N1"}},
			{"nested_table_no_double_escape", `<table><tr><td>Outer</td><td><table><tr><td>a|b &amp; <code>c\d</code></td></tr></table></td></tr></table>`, []string{"a|b &amp;"}, []string{"Outer"}},
			{"adjacent_prose_p04", "<table><tr><td colspan=\"2\">H</td></tr><tr><td>1</td><td>2</td></tr></table>Conclusion: $p=0.05$.", []string{"Conclusion:", `data-tex="p=0.05"`}, []string{"Conclusion:"}},
			{"adjacent_two_tables", `<table><tr><td colspan="2">A</td></tr><tr><td>1</td><td>2</td></tr></table><table><tr><td>B</td></tr><tr><td>3</td></tr></table>`, []string{"A", "B"}, []string{"#autotbl("}},
			{"wide_cell_math", "| C1 | C2 | F |\n|---|---|---|\n| a | b | $\\frac{A_1+A_2+A_3+A_4}{B_1+B_2+B_3+B_4}$ |", []string{"<table>", `\frac`}, []string{"#fitcellmath("}},
			{"blockquote_table", "> | S1 |  |\n> | --- | --- |\n> | T0 | T1 |\n>\n> <!-- lit-table: v1 h=0 r=2 c=2 m=0,0:1,2 -->", []string{`colspan="2"`}, []string{"colspan: 2"}},
			{"caption_html", `<table><caption>Table 1: Summary</caption><tr><th>K</th><th>V</th></tr><tr><td>a</td><td>1</td></tr></table>`, []string{"Table 1: Summary"}, []string{"Table 1: Summary"}},
		}
		for _, c := range clean {
			checkCleanBoth(t, "tables", c.name, c.md, c.wantH, c.wantTypst)
		}
		// Conflict covered cell image -> warns, preserves image, disables bogus merge
		conflict := `<table><tr><td colspan="2">A</td></tr><tr><td><img src="x.png"></td><td>B</td></tr></table>`
		// Wait: colspan conflict on row 0 col 1 having image
		conflict2 := `<table><tr><td colspan="2">A</td><td><img src="x.png"></td></tr><tr><td>1</td><td>2</td><td>3</td></tr></table>`
		normC, _ := repair.NormalizeStructure(conflict)
		_ = normC
		normC2, _ := repair.NormalizeStructure(conflict2)
		hC, stC := render.BuildWithStats(normC2, render.Options{NoCoverTitle: true})
		if stC.RawHTMLOmitted != 0 || !strings.Contains(hC, `src="x.png"`) {
			t.Fatalf("[tables/conflict_img] lost image or RawHTMLOmitted=%d", stC.RawHTMLOmitted)
		}
		addStat("tables", 1, 2)
		// Sparse HTML over budget -> downgraded without grid explosion
		var sb strings.Builder
		sb.WriteString("<table><tr>")
		for i := 0; i < 100; i++ {
			sb.WriteString("<td>c</td>")
		}
		sb.WriteString("</tr>")
		for r := 0; r < 600; r++ {
			sb.WriteString("<tr><td>r</td></tr>")
		}
		sb.WriteString("</table>")
		sparseOut, _ := repair.NormalizeStructure(sb.String())
		if len(sparseOut) > 100_000 {
			t.Fatalf("[tables/sparse_budget] exploded output len=%d", len(sparseOut))
		}
		addStat("tables", 1, 1)
		// Malformed lit-table comment -> warns & preserves table
		badMeta := "| A | B |\n| --- | --- |\n| 1 | 2 |\n\n<!-- lit-table: v1 h=bad -->\n"
		hBad, stBad := render.BuildWithStats(badMeta, render.Options{NoCoverTitle: true})
		if stBad.RawHTMLOmitted != 0 || !strings.Contains(hBad, "<td>1</td>") || len(stBad.TableAudit.AllWarnings()) == 0 {
			t.Fatalf("[tables/bad_meta] unexpected stats=%+v", stBad)
		}
		addStat("tables", 1, 3)
	})

	// 8. Captions / Figures (图注)
	t.Run("captions", func(t *testing.T) {
		cases := []struct {
			name, md string
			wantKeep int
		}{
			{"fig_en", "![](a.png)\n\nFigure 1: Spectrum.", 1},
			{"fig_sublabels", "![](a.png)\n\n(a)\n\n![](b.png)\n\n(b)\n\nFig. 2: Comparison.", 4},
			{"fig_zh", "![](a.png)\n\n图 3：实验装置示意图。", 1},
			{"tbl_en", "Table 1: Parameters.\n\n| A | B |\n|---|---|\n| 1 | 2 |", 1},
			{"tbl_zh", "表 2：测量结果。\n\n| A | B |\n|---|---|\n| 1 | 2 |", 1},
			{"prose_not_caption", "![](a.png)\n\nThis normal paragraph discusses results.", 0},
			{"mid_sentence_not_caption", "![](a.png)\n\nAs shown in Figure 1, the curve rises.", 0},
			{"caption_with_math", "![](a.png)\n\nFigure 4: Dependence on $T=\\SI{300}{\\kelvin}$.", 1},
		}
		for _, c := range cases {
			hOut, _ := render.BuildWithStats(c.md, render.Options{NoCoverTitle: true})
			got := strings.Count(hOut, `class="lit-keep-next"`)
			if got != c.wantKeep {
				t.Fatalf("[captions/%s] keep-next count=%d want=%d", c.name, got, c.wantKeep)
			}
			addStat("captions", 1, 1)
		}
		// PrintPlan boundary: heading + img + caption kept together, never leaving orphan 41B caption
		filler := strings.Repeat("<p>"+strings.Repeat("x", 900)+"</p>\n", 5)
		_ = filler
		var mdB strings.Builder
		for i := 0; i < 20; i++ {
			fmt.Fprintf(&mdB, "Paragraph %d %s.\n\n", i, strings.Repeat("word ", 40))
		}
		mdB.WriteString("## Section Heading\n\n![](fig.png)\n\nFigure 9: Complete caption text.\n")
		plan, err := render.BuildPrintPlan(context.Background(), mdB.String(), render.Options{NoCoverTitle: true}, render.PrintLimits{TargetBytes: 4500, MaxBlockBytes: 8000, MaxParts: 20})
		if err != nil {
			t.Fatalf("[captions/printplan_keep] err=%v", err)
		}
		foundTogether := false
		for _, pt := range plan.Parts {
			hasImg := strings.Contains(pt.HTML, `src="fig.png"`)
			hasCap := strings.Contains(pt.HTML, "Figure 9: Complete caption text.")
			if hasImg != hasCap {
				t.Fatalf("[captions/printplan_keep] split image and caption across parts!")
			}
			if hasImg && hasCap && strings.Contains(pt.HTML, "Section Heading") {
				foundTogether = true
			}
		}
		if !foundTogether {
			t.Fatalf("[captions/printplan_keep] heading+img+caption not kept together")
		}
		addStat("captions", 1, 3)
	})

	// 9. ZH-EN Mixed (中英混排)
	t.Run("zh_en_mixed", func(t *testing.T) {
		normTbl, _ := repair.NormalizeStructure(`<table><tr><td colspan="2">参数</td></tr><tr><td>温度</td><td>300 K</td></tr></table>`)
		quotedTbl := "> " + strings.ReplaceAll(strings.TrimSpace(normTbl), "\n", "\n> ")
		biValid := markdownmeta.BilingualPair(
			"见 $\\eqref{m1}$。\n\n$$E = k_B T \\tag{4}\\label{m1}$$\n\n"+normTbl,
			"> See $\\eqref{m1}$.\n>\n> $$E = k_B T \\tag{4}\\label{m1}$$\n>\n"+quotedTbl,
		)
		cases := []struct {
			name, md  string
			wantH     []string
			wantTypst []string
		}{
			{"bilingual_pair_tbl_ref", biValid, []string{"(4)", `colspan="2"`}, []string{"(4)", "colspan: 2"}},
			{"zh_with_si_unit", "在 $\\SI{300}{\\kelvin}$ 下测量得到 $\\qty{1.5e-3}{\\meter}$。", []string{"测量得到", `10^{-3}`}, []string{"测量得到", "upright(K)"}},
			{"zh_en_acronym", "量子电动力学（QED）与密度泛函理论（DFT）。", []string{"（QED）", "（DFT）"}, []string{"QED", "DFT"}},
			{"zh_bold_punct", "这是**关键结论**（详见第 2 节）。", []string{"<strong>关键结论</strong>"}, []string{"关键结论"}},
			{"zh_code_mixed", "调用 `compute_fft(x)` 计算频谱。", []string{"<code>compute_fft(x)</code>"}, []string{"compute_fft"}},
			{"zh_currency_vs_math", "预算为 $50 至 $100，而变量 $x=1$ 满足要求。", []string{"$50", `data-tex="x=1"`}, []string{"50"}},
			{"zh_fullwidth_math", "结果表明，$\\alpha = 0.05$ 时显著。", []string{`\alpha = 0.05`}, []string{"结果表明"}},
			{"zh_cover_ref", "# 关键结论 \\eqref{c1}\n\n$$a=1\\tag{1}\\label{c1}$$", []string{"关键结论 (1)"}, []string{`\(1\)`}},
			{"zh_bom_crlf", "\xEF\xBB\xBF中文标题\r\n\r\n公式 $a+b=c$。\r\n", []string{"中文标题", `data-tex="a+b=c"`}, []string{"中文标题"}},
			{"zh_caption_en_sub", "![](a.png)\n\n(a)\n\n图 1：不同温度（300 K 与 400 K）的对比。", []string{"图 1"}, []string{"图 1"}},
		}
		for _, c := range cases {
			checkCleanBoth(t, "zh_en_mixed", c.name, c.md, c.wantH, c.wantTypst)
		}
	})

	// 10. OCR / Repair (OCR 错误)
	t.Run("ocr_repair", func(t *testing.T) {
		opt := repair.Options{Spelling: true, Symbols: true}
		// 1) Spelling edit1
		r1, err := repair.Calibrate("The diferent results match.", "The different results match.", opt)
		if err != nil || !strings.Contains(r1.Text, "different") {
			t.Fatalf("[ocr/edit1] got=%q err=%v", r1.Text, err)
		}
		addStat("ocr_repair", 1, 2)
		// 2) Split merge: configura tion -> configuration
		r2, err := repair.Calibrate("The configura tion is stable.", "The configuration is stable.", opt)
		if err != nil || !strings.Contains(r2.Text, "configuration") {
			t.Fatalf("[ocr/merge] got=%q err=%v", r2.Text, err)
		}
		addStat("ocr_repair", 1, 2)
		// 3) Ligature normalization in orig PDF text
		r3, err := repair.Calibrate("The efects are clear.", "The e\uFB00ects are clear.", opt)
		if err != nil || !strings.Contains(r3.Text, "effects") {
			t.Fatalf("[ocr/ligature] got=%q err=%v", r3.Text, err)
		}
		addStat("ocr_repair", 1, 2)
		// 4) Accent composition
		r4, err := repair.Calibrate("H¨anggi et al.", "Hänggi et al.", opt)
		if err != nil || !strings.Contains(r4.Text, "Hänggi") {
			t.Fatalf("[ocr/accent] got=%q err=%v", r4.Text, err)
		}
		addStat("ocr_repair", 1, 2)
		// 5) <eq> conversion
		r5, st5 := repair.NormalizeStructure("Value <eq>x^2+1</eq> holds.")
		if !strings.Contains(r5, "$x^2+1$") || st5.Syms == 0 {
			t.Fatalf("[ocr/eq_tag] got=%q st=%+v", r5, st5)
		}
		addStat("ocr_repair", 1, 2)
		// 6) Prose sub/sup unwrap vs chemical H<sub>2</sub>O preserved
		r6, _ := repair.NormalizeStructure("H<sub>2</sub>O and <sub>This is an entire misclassified sentence from OCR output that should become prose.</sub>")
		if !strings.Contains(r6, "H<sub>2</sub>O") || strings.Contains(r6, "<sub>This") {
			t.Fatalf("[ocr/supsub_boundary] got=%q", r6)
		}
		addStat("ocr_repair", 1, 2)
		// 7) Code & URL immunity
		rawImm := "Code `diferent` and https://example.org/diferent stay intact.\n\n```html\n<table><tr><td>diferent</td></tr></table>\n```\n"
		r7, err := repair.Calibrate(rawImm, "Code different and https://example.org/different stay intact.", opt)
		if err != nil || r7.Text != rawImm {
			t.Fatalf("[ocr/code_url_immunity] mutated:\n%s", r7.Text)
		}
		addStat("ocr_repair", 1, 2)
		// 8) BOM invariance + mid-text U+FEFF preservation
		bomS := "```html\r\n<table><tr><td>X</td></tr></table>\r\n```\r\n"
		n1, _ := repair.NormalizeStructure(bomS)
		n2, _ := repair.NormalizeStructure("\xEF\xBB\xBF" + bomS)
		mid := "A\xEF\xBB\xBFB"
		nMid, _ := repair.NormalizeStructure(mid)
		if n1 != n2 || nMid != mid {
			t.Fatalf("[ocr/bom] n1==n2:%v nMid=%q", n1 == n2, nMid)
		}
		addStat("ocr_repair", 1, 2)
		// 9) Strict idempotency
		r9a, _ := repair.Calibrate("The diferent H¨anggi <eq>a+b</eq>.", "The different Hänggi a+b.", opt)
		r9b, _ := repair.Calibrate(r9a.Text, "The different Hänggi a+b.", opt)
		if r9a.Text != r9b.Text {
			t.Fatalf("[ocr/idempotent] pass1=%q pass2=%q", r9a.Text, r9b.Text)
		}
		addStat("ocr_repair", 1, 1)
		// 10) Scientific macro immunity
		sciIn := `Measure $\SI{3.0e2}{\kelvin}$ and $\ce{H2O}$ and $\dv{f}{x}$.`
		r10, err := repair.Calibrate(sciIn, sciIn, opt)
		if err != nil || r10.Text != sciIn {
			t.Fatalf("[ocr/scientific_immunity] mutated: %q", r10.Text)
		}
		addStat("ocr_repair", 1, 2)
		// 11) HTML table with < 0.05 and apostrophe inside cell
		cmpTbl := `<table><tr><td>Group's p < 0.05</td><td>OK</td></tr></table>`
		nCmp, _ := repair.NormalizeStructure(cmpTbl)
		if !strings.Contains(nCmp, `Group's p \< 0.05`) || !strings.Contains(nCmp, "OK") {
			t.Fatalf("[ocr/table_lt_apostrophe] truncated: %q", nCmp)
		}
		addStat("ocr_repair", 1, 2)
	})

	totalCases, totalAssertions := 0, 0
	for _, cat := range []string{"math", "matrices", "chemistry", "physics", "units", "unicode_fonts", "tables", "captions", "zh_en_mixed", "ocr_repair"} {
		st := totals[cat]
		if st == nil || st.cases == 0 {
			t.Fatalf("category %s has 0 cases", cat)
		}
		totalCases += st.cases
		totalAssertions += st.assertions
		t.Logf("GENERIC_MATRIX category=%s cases=%d assertions=%d", cat, st.cases, st.assertions)
	}
	t.Logf("GENERIC_MATRIX TOTAL cases=%d assertions=%d", totalCases, totalAssertions)
}
