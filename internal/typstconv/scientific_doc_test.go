package typstconv

import (
	"literature-translation/internal/render"
	"strings"
	"testing"
)

func TestScientificDocumentReferences(t *testing.T) {
	const md = `# See \eqref{eq:one}

As in \ref{eq:one} and $x=\eqref{eq:one}$, not \ref{missing}.

$$a=b\label{eq:one}\tag{2.7}$$

~~~tex
$$x\tag{7}\label{eq:one}$$
\eqref{eq:one}
~~~`
	h, hs := render.BuildWithStats(md, render.Options{})
	d, err := Convert(md, DocOptions{})
	if err != nil || d.Stats.FormulaErrors != 0 {
		t.Fatalf("%v %+v", err, d.Stats)
	}
	if hs.Scientific != d.Stats.Scientific || hs.Scientific.Resolved != 3 || hs.Scientific.Unresolved != 1 || hs.Scientific.Formulas != 2 || len(d.Stats.Warnings) == 0 {
		t.Fatalf("html %+v / typst %+v", hs.Scientific, d.Stats)
	}
	for _, s := range []string{"See (2.7)", "As in 2.7", `\ref{missing}`, `\eqref{eq:one}`, `x={\text{(2.7)}}`} {
		if !strings.Contains(h, s) {
			t.Errorf("missing %q", s)
		}
	}
	if !strings.Contains(d.Typst, escapeTypstMarkup("As in 2.7")) || !strings.Contains(d.Typst, "missing") {
		t.Error("missing reference text")
	}
}

func TestScientificAmbiguousReference(t *testing.T) {
	for _, eq := range []string{
		`$$a\label{k}$$`, `$$x\tag{1}\label{k}$$ and $$y\tag{2}\label{k}$$`,
		`$$x\tag{1}\\y\label{k}$$`, `$$x\tag*{1}\label{k}$$`, `$$\text{\label{k}}\tag{1}$$`,
		`$$x\tag{1}\verb|\label{k}|$$`, `$$\def\X{\label{k}}x\tag{1}$$`,
		`$$x\tag{1}\url{\label{k}}$$`, `$$x\tag{1}\TextOrMath{\label{k}}{a}$$`,
		`$$x\tag{1}% \label{k}
$$`,
	} {
		md := `See \eqref{k}.` + "\n\n" + eq
		h, s := render.BuildWithStats(md, render.Options{})
		if s.Scientific.Unresolved != 1 || s.Scientific.Resolved != 0 || !strings.Contains(h, `See \eqref{k}.`) {
			t.Errorf("%s -> %+v", eq, s.Scientific)
		}
	}
}

func TestScientificBothRoutes(t *testing.T) {
	cases := []string{
		`\SI{9.81}{\meter\per\second\squared}`, `\qty{1.20e-3}{\micro\ampere}`, `\num{-1.00E+6}`,
		`\si{\kilogram\meter\per\second\squared}`, `\unit{\mega\ohm}`, `\SI{27}{\degreeCelsius}`,
		`\dv{f}{x}`, `\pdv[2]{\psi}{x}`, `\ce{2H2 + O2 -> 2H2O}`, `\ce{SO4^{2-}(aq)}`,
		`\ce{Ca(OH)2}`, `\ce{Co + CO}`, `\ce{Na+ + Cl-}`, `\ce{H2O <=> H+ + OH-}`,
	}
	for _, s := range cases {
		md := "Value $" + s + "$."
		h, hs := render.BuildWithStats(md, render.Options{})
		d, err := Convert(md, DocOptions{})
		if err != nil || d.Stats.FormulaErrors != 0 || hs.Scientific != d.Stats.Scientific || hs.Scientific.Expanded != 1 || strings.Contains(h, s) {
			t.Errorf("%s: %v / %+v / %+v", s, err, d.Stats.Scientific, hs.Scientific)
		}
	}
	const raw = `$\num{3}+\ce{Xx2}$`
	d, err := Convert(raw, DocOptions{FormulaFallback: true})
	if err != nil || d.Stats.FormulaFallbacks != 1 || d.Stats.Scientific.Unhandled != 1 || !strings.Contains(d.Typst, typstStringPreserveLF(raw)) {
		t.Errorf("fallback lost: %v %+v", err, d.Stats)
	}
}

func TestScientificAlignedRows(t *testing.T) {
	const md = `\begin{align}
x &= 1000000000000\tag{12.23} \\
abcdefgh &= y\notag \\
k &= \frac{1}{2}
\end{align}

\begin{alignat*}{2}
a &= b & \qquad c &= d \\
x+y+z &= t & \qquad u+v+w &= z
\end{alignat*}`
	d, err := Convert(md, DocOptions{})
	if err != nil || d.Stats.FormulaErrors != 0 || d.Stats.AutoNumberedFormulas != 1 || d.Stats.TaggedFormulas != 1 || strings.Count(d.Typst, "#alignrows((") != 2 || !strings.Contains(d.Typst, "), 1em)") || !strings.Contains(d.Typst, "), 0em)") {
		t.Fatalf("err %v, stats %+v, end %s", err, d.Stats, d.Typst[max(0, len(d.Typst)-1280):])
	}
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" {
		compileTypstMustPass(t, typstBin, d.Typst, t.TempDir()+"/aligned.pdf")
	}
}
