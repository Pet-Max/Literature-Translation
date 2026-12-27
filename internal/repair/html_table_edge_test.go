package repair

import (
	"strings"
	"testing"
)

func TestHTMLTableCommentsQuotesAndComparisonEdges(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantCell string
	}{
		{
			name:     "comment_with_apostrophe",
			input:    "<table><!-- author's note --><thead><tr><th>K</th><th>V</th></tr></thead><tbody><tr><td>alpha</td><td>ok</td></tr></tbody></table>",
			wantCell: "alpha",
		},
		{
			name:     "cell_less_than_comparison",
			input:    "<table><thead><tr><th>Expr</th><th>Status</th></tr></thead><tbody><tr><td>x<y</td><td>ok</td></tr></tbody></table>",
			wantCell: "x\\<y",
		},
		{
			name:     "cell_less_than_with_apostrophe",
			input:    "<table><thead><tr><th>Expr</th><th>Status</th></tr></thead><tbody><tr><td>x<y's</td><td>ok</td></tr></tbody></table>",
			wantCell: "x\\<y's",
		},
		{
			name:     "cell_nested_math_less_than_prime",
			input:    "<table><thead><tr><th>Expr</th><th>Status</th></tr></thead><tbody><tr><td>$t<t'$</td><td>ok</td></tr></tbody></table>",
			wantCell: "$t<t'$",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, st := NormalizeStructure(tc.input)
			if st.Tables != 1 || len(st.RejectedTables) > 0 {
				t.Fatalf("expected clean 1-table conversion, got stats=%+v out=%q", st, out)
			}
			if !strings.Contains(out, "|") || !strings.Contains(out, tc.wantCell) {
				t.Fatalf("converted table missing %q:\n%s", tc.wantCell, out)
			}
		})
	}
}

func TestHTMLTableIndentedCodeBlockNotTreatedAsTable(t *testing.T) {
	codeSample := "Intro prose.\n\n    <table><tr><td>CODE</td></tr></table>\n\nEnd prose."
	out, st := NormalizeStructure(codeSample)
	if st.Tables != 0 || !strings.Contains(out, "    <table><tr><td>CODE</td></tr></table>") {
		t.Fatalf("4-space indented code block was falsely rewritten as table: stats=%+v out=%q", st, out)
	}

	realIndentedRows := "<table>\n    <tr><th>A</th><th>B</th></tr>\n    <tr><td>1</td><td>2</td></tr>\n</table>"
	out2, st2 := NormalizeStructure(realIndentedRows)
	if st2.Tables != 1 || !strings.Contains(out2, "| A | B |") {
		t.Fatalf("real HTML table with 4-space indented tr rows failed to convert: stats=%+v out=%q", st2, out2)
	}
}

func TestHTMLTableCleanCellMultilineBacktickAndEntity96(t *testing.T) {
	in := "<table><thead><tr><th>Expr</th><th>Note</th></tr></thead><tbody><tr><td>`a\nb` and `&#96;` and a&#96;b</td><td>done</td></tr></tbody></table>"
	out, st := NormalizeStructure(in)
	if st.Tables != 1 {
		t.Fatalf("expected 1 table, got %+v", st)
	}
	for _, ln := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		if !strings.HasPrefix(ln, "|") || !strings.HasSuffix(ln, "|") {
			t.Fatalf("multiline backtick cell broke GFM row alignment: %q in\n%s", ln, out)
		}
	}
	if strings.Contains(out, "a\nb") {
		t.Fatalf("literal newline leaked inside GFM table row:\n%s", out)
	}
}
