package repair

import (
	"strings"
	"testing"
)

func TestScientificSpansCalibration(t *testing.T) {
	const sample = "<table><tr><td>H¨anggi</td></tr></table> <eq>x</eq>"
	for _, raw := range []string{
		"    " + sample, "~~~md\n" + sample, "~~~~\n~~~\n" + sample + "\n~~~~",
		"> ~~~\n> " + sample + "\n> ~~~", "``` " + sample + " ```",
		`\(\text{<eq>x</eq> H¨anggi}\)`, `$$\text{<eq>x</eq> $y$}$$`,
		`\begin{equation}\text{<eq>x</eq> H¨anggi}\end{equation}`,
	} {
		md := "H¨anggi <eq>x</eq>\n\n" + raw
		res, err := Calibrate(md, "Hänggi", Options{Symbols: true, Spelling: true})
		if err != nil || res.Text != "Hänggi $x$\n\n"+raw {
			t.Errorf("%q -> %q (%v)", md, res.Text, err)
		}
	}
}

func TestScientificReferenceRanges(t *testing.T) {
	md := `\ref{fig_a} \\ref{lit} $\eqref{inner}$ \eqref{sec:1-2} ` + "`\\ref{code}`"
	var refs []string
	for _, s := range MarkdownSpans(md) {
		if s.Kind == ReferenceSpan {
			refs = append(refs, md[s.Start:s.End])
		}
	}
	if strings.Join(refs, "|") != `\ref{fig_a}|\eqref{sec:1-2}` {
		t.Fatal(refs)
	}
}
