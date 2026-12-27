package repair

import (
	"os"
	"strings"
	"testing"
)

func TestReview02NestedBudgetPropagation(t *testing.T) {
	const open = "<table><tr><td>"
	const close = "</td></tr></table>"
	for _, depth := range []int{0, 1, 3} {
		for _, n := range []int{maxHTMLTableRawRows - 1, maxHTMLTableRawRows, maxHTMLTableRawRows + 1} {
			s := strings.Repeat(open, depth) + "<table>" + strings.Repeat("<tr></tr>", n-1) + "<tr><td>tail</td></tr></table>" + strings.Repeat(close, depth)
			out, st := NormalizeStructure(s)
			bad := n > maxHTMLTableRawRows
			if (st.BlockingError() != nil) != bad || strings.Contains(out, "rej=1") != bad || !bad && !strings.Contains(out, "tail") {
				t.Errorf("depth=%d n=%d rejected=%v", depth, n, st.BlockingError())
			}
		}
	}
}
func TestReview02SparseOccupancyAndLabels(t *testing.T) {
	head := "<table><tr><th>Group</th><th>Value</th>" + strings.Repeat("<th>X</th>", 63) + "</tr>"
	out, st := NormalizeStructure(head + `<tr><td rowspan="3">a</td><td>b</td></tr><tr></tr><tr><td>c</td></tr></table>`)
	if st.BlockingError() != nil || !strings.Contains(out, "R4: C2[Value]=c") || !strings.Contains(out, "3x1") || strings.Contains(out, "](3x1)") {
		t.Error(out)
	}
	for _, h := range []string{"<td>OBS77</td>", "<th>" + strings.Repeat("X", 2048) + "</th>", "<th>$x=7$</th>"} {
		out, _ = NormalizeStructure("<table><tr>" + h + strings.Repeat("<th>Y</th>", 64) + "</tr>" + strings.Repeat("<tr><td>data</td></tr>", 75) + "</table>")
		if strings.Count(out, h[4:len(h)-5]) != 1 {
			t.Error("reused source value as a label")
		}
	}
}
func TestReview02NestedFragments(t *testing.T) {
	wrap := func(s string) string {
		n, _ := NormalizeStructure("<table><tr><td><table><tr><td>" + s + "</td></tr></table></td></tr></table>")
		return n
	}
	if out := wrap("<code>a</code><code>b</code>"); !strings.Contains(out, "\x60ab\x60") {
		t.Error(out)
	}
	if wrap("x</td></tr><tr><td></td></tr><tr><td>y") == wrap("x</td></tr><tr><td>y") {
		t.Error("discarded an empty row")
	}
}

func TestReview02RejectedCalibrationKeepsOriginal(t *testing.T) {
	p := t.TempDir() + "/source.md"
	s := "<table>" + strings.Repeat("<tr></tr>", 20001) + "</table>"
	if err := os.WriteFile(p, []byte(s), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := Apply(p, "Source text", Options{Symbols: true})
	if err == nil || len(st.RejectedTables) == 0 {
		t.Fatal("rejected table must block write", err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != s {
		t.Fatal("original was overwritten", err)
	}
}

func TestReview02SparseInvalidPlacement(t *testing.T) {
	wide := "<table><tr>" + strings.Repeat("<th>H</th>", 65) + "</tr>"
	for _, rows := range []string{
		`<tr><td colspan="999">a</td><td>next</td></tr>`,
		`<tr><td>a</td><td rowspan="2">b</td></tr><tr><td colspan="2">next</td></tr>`,
		`<tr><td rowspan="2">next</td></tr>`,
	} {
		out, st := NormalizeStructure(wide + rows + "</table>")
		if st.BlockingError() == nil || !strings.Contains(out, "rej=1") {
			t.Error("no unique coordinate", out)
		}
	}
}
