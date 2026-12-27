package render

import (
	"context"
	"literature-translation/internal/repair"
	"strings"
	"testing"
)

func TestReview02ContainerOwnership(t *testing.T) {
	for _, prefix := range []string{"- > ", "- Parent\n\n  ", "> - ", "12. > ", "- Parent\n\n  > ", "> - Parent\n>\n>   "} {
		n, _ := repair.NormalizeStructure(prefix + "<table><tr><td>R</td><td>Q</td></tr><tr><td>Z</td><td>N</td></tr></table>Conclusion: $z$.\n\nEnd")
		h, _ := BuildWithStats(n, Options{})
		_, h, _ = strings.Cut(h, "<article class=\"content\">")
		li, _, _ := strings.Cut(h, "</li>")
		if !strings.Contains(li, "<li>") || !strings.Contains(li, "<table>") || strings.Contains(li, "<thead>") || !strings.Contains(li, "Conclusion:") {
			t.Errorf("%q: %s", prefix, n)
		}
	}
}
func TestReview02SparseFormulaOnce(t *testing.T) {
	for _, h := range []string{"$x=999$", "![](cell.png)"} {
		s := "| " + h + strings.Repeat(" | H", 64) + " |\n|" + strings.Repeat("---|", 65) + "\n| v | w |"
		b, st := BuildWithStats(s, Options{})
		if h[0] == '$' && st.Scientific.Formulas != 1 || strings.Contains(b, "!()(cell.png)") {
			t.Errorf("header repeated: %s", h)
		}
	}
}
func TestReview02DistinctBilingualBodies(t *testing.T) {
	for _, pair := range [][2]string{{`\sin h(x)`, `\sinh(x)`}, {`\text{NO RATE}`, `\text{NORATE}`}, {`\alpha b`, `\alphab`}} {
		s := "<!--lit-bilingual:start-->\n\nSee \\eqref{k}.\n\n$$" + pair[0] + "\\tag{3}\\label{k}$$\n\n> $$" + pair[1] + "\\tag{3}\\label{k}$$\n\n<!--lit-bilingual:end-->"
		_, st := BuildWithStats(s, Options{})
		if st.Scientific.Resolved != 0 || st.Scientific.Unresolved == 0 || st.Scientific.DuplicateNumbers == 0 {
			t.Error(pair, st.Scientific)
		}
	}
}

func TestReview02FigureWarningIsNotTableDegradation(t *testing.T) {
	s := strings.Repeat("![](demo.png)\n\n", 33) + "Figure 2. Panels.\n"
	plan, err := BuildPrintPlan(context.Background(), s, Options{}, DefaultPrintLimits())
	if err != nil || len(plan.Stats.FigureWarnings) == 0 || len(plan.Stats.TableAudit.AllWarnings()) != 0 {
		t.Fatal(err, plan.Warnings)
	}
}

func TestReview02MetadataCannotInjectMessagesOrCancelRejection(t *testing.T) {
	base := "| A | B |\n| --- | --- |\n| a | b |\n\n"
	for _, fields := range []string{"w=secret%3A%2F%2Fdata", "rej=0 rej=1", "unknown=abc rej=1"} {
		p, err := BuildPrintPlan(context.Background(), base+"<!-- lit-table: v1 h=1 r=2 c=2 m=- "+fields+" -->", Options{}, DefaultPrintLimits())
		if strings.Contains(fields, "rej=1") {
			if err == nil {
				t.Error("ignored explicit rejection", fields)
			}
			continue
		}
		if err != nil || len(p.Warnings) == 0 || strings.Contains(strings.Join(p.Warnings, " "), "secret") {
			t.Error("unknown metadata text in warnings", p.Warnings, err)
		}
	}
}

func TestReview02OversizeMetadataSpan(t *testing.T) {
	s := "| A | B |\n| --- | --- |\n| a | b |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=1,1:9223372036854775807,1 -->"
	h, st := BuildWithStats(s, Options{})
	if len(st.TableAudit.AllWarnings()) == 0 || strings.Contains(h, "rowspan=") || !strings.Contains(h, "<td>b</td>") {
		t.Error("invalid span accepted or value lost", st.TableAudit)
	}
}
