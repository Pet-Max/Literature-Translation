package repair

import (
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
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

func TestFreezeMarkdownBilingualMarkerBoundaries(t *testing.T) {
	run := func(md string) (string, map[string]string) {
		n := 0
		pairKeys := map[string]string{}
		freeze := func(s string) string {
			n++
			return fmt.Sprintf("⟦P%d⟧", n)
		}
		out := FreezeMarkdown(md, freeze, freeze, pairKeys)
		return out, pairKeys
	}

	// 合法边界：0–3 前导空格、尾部空格/Tab 与 CRLF 均应识别为双语标记
	out, pairs := run("   " + markdownmeta.BilingualStart + " \t\r\n正文\r\n\t" + markdownmeta.BilingualEnd + "\r\n")
	if len(pairs) != 1 || pairs["⟦P1⟧"] != markdownmeta.BilingualStart {
		t.Fatalf("expected only start marker frozen (leading tab is 4-col indented code), got pairs=%v out=%q", pairs, out)
	}
	out2, pairs2 := run("  " + markdownmeta.BilingualStart + " \t\r\n\n " + markdownmeta.BilingualEnd + "   \r\n")
	if len(pairs2) != 2 || !strings.Contains(out2, "⟦P1⟧") || !strings.Contains(out2, "⟦P2⟧") {
		t.Fatalf("expected both start and end markers frozen, got pairs=%v out=%q", pairs2, out2)
	}

	// 非法边界：4 空格缩进代码、引用块内、尾随非 ASCII 空白（NBSP）均不得按双语标记冻结
	for _, raw := range []string{
		"    " + markdownmeta.BilingualStart + "\n",
		"> " + markdownmeta.BilingualStart + "\n",
		markdownmeta.BilingualStart + "\u00a0\n",
	} {
		got, p := run(raw)
		if len(p) != 0 || got != raw {
			t.Errorf("non-marker line %q falsely frozen: pairs=%v out=%q", raw, p, got)
		}
	}
}
