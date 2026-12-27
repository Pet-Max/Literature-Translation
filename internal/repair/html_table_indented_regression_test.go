package repair

import (
	"strings"
	"testing"
)

func TestHTMLTableIndentedAndNestedRegressions(t *testing.T) {
	t.Run("fenced_close_does_not_truncate_table_interior_delta", func(t *testing.T) {
		md := strings.Join([]string{
			"<table><tr><td>alpha</td></tr>",
			"",
			"    <tr><td>gamma</td></tr>",
			"",
			"<tr><td>`</table>` literal</td></tr>",
			"",
			"    <tr><td>delta</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 converted table, got %d:\n%s", st.Tables, out)
		}
		for _, want := range []string{"| alpha |", "| gamma |", "| `</table>` literal |", "| delta |"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in normalized output:\n%s", want, out)
			}
		}

		mdFencedMid := strings.Join([]string{
			"<table><tr><td>alpha</td></tr>",
			"",
			"    <tr><td>gamma</td></tr>",
			"",
			"```md",
			"</table>",
			"```",
			"",
			"    <tr><td>delta</td></tr>",
			"</table>",
		}, "\n")
		outF, stF := NormalizeStructure(mdFencedMid)
		if stF.Tables != 1 || !strings.Contains(outF, "| delta |") {
			t.Fatalf("fenced </table> mid-table truncated table interior delta: st=%d\n%s", stF.Tables, outF)
		}
	})

	t.Run("unclosed_table_with_fenced_close_keeps_indented_eq_code", func(t *testing.T) {
		md := strings.Join([]string{
			"<table><tr><td>alpha</td></tr>",
			"",
			"    <eq>x<y</eq>",
			"",
			"```md",
			"</table>",
			"```",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 0 {
			t.Fatalf("unclosed table must not convert, got st.Tables=%d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "    <eq>x<y</eq>") {
			t.Fatalf("indented <eq> inside unclosed table + fenced close was corrupted:\n%s", out)
		}
	})

	t.Run("indented_table_row_keeps_inline_code_protection", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<tr><th>Col</th></tr>",
			"",
			"    <tr><td>`<eq>z</eq>` and `<sup>2</sup>`</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 table, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "`<eq>z</eq>`") || !strings.Contains(out, "`<sup>2</sup>`") {
			t.Fatalf("inline code inside 4-space indented <tr> lost protection:\n%s", out)
		}
	})

	t.Run("multiline_td_blank_plus_indented_continuation", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<tr><th>H</th></tr>",
			"<tr><td>para 1",
			"",
			"    para 2</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 converted table, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "para 1") || !strings.Contains(out, "para 2") || strings.Contains(out, "</table>") {
			t.Fatalf("multi-line <td> blank+indented continuation broke table conversion:\n%s", out)
		}
	})

	t.Run("multiline_caption_blank_plus_indented_continuation", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<caption>Title line 1",
			"",
			"    Title line 2</caption>",
			"<tr><td>V</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 converted table, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "Title line 1") || !strings.Contains(out, "Title line 2") || strings.Contains(out, "</table>") {
			t.Fatalf("multi-line <caption> blank+indented continuation broke table conversion:\n%s", out)
		}
	})

	t.Run("inline_code_table_tag_in_td_is_not_nested_table", func(t *testing.T) {
		md := "<table><tr><th>H</th></tr><tr><td>`<table>`</td></tr></table>\n"
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 converted table, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "| `<table>` |") {
			t.Fatalf("backtick `<table>` inside <td> was falsely treated as nested table:\n%s", out)
		}
	})

	t.Run("multiline_comment_with_indented_close_before_row", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<!-- start",
			"",
			"    comment end -->",
			"<tr><td>V</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 || !strings.Contains(out, "| V |") {
			t.Fatalf("multi-line comment with indented close broke table conversion:\n%s", out)
		}
	})

	t.Run("stray_backtick_in_indented_code_before_table", func(t *testing.T) {
		md := strings.Join([]string{
			"    code with stray `",
			"<table>",
			"<tr><td>$a<b$ k1z</td></tr>",
			"</table>",
			"",
			"prose `tail`",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 table after indented stray backtick, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "    code with stray `") || !strings.Contains(out, "| $a<b$ k1z |") {
			t.Fatalf("stray backtick in indented code broke table or code block:\n%s", out)
		}
	})

	t.Run("indented_table_with_unindented_close_emits_unindented_GFM", func(t *testing.T) {
		md := strings.Join([]string{
			"    <table>",
			"    <tr><td>$a<b$ k1z</td></tr>",
			"",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 table, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "| $a<b$ k1z |\n| --- |") {
			t.Fatalf("indented table with unindented close must emit unindented GFM pipe table, got:\n%q", out)
		}
		if strings.Contains(out, "    |") {
			t.Fatalf("leaked 4-space indented GFM table:\n%q", out)
		}
	})

	t.Run("blockquote_tab_table_emits_blockquote_GFM_without_tab", func(t *testing.T) {
		md := strings.Join([]string{
			"> \t<table>",
			"> \t<tr><td>$a<b$ k1z</td></tr>",
			">",
			"> </table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 table, got %d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "> | $a<b$ k1z |\n> | --- |") {
			t.Fatalf("blockquote tab table must emit '> | ...' without tab indent, got:\n%q", out)
		}
	})

	t.Run("unclosed_indented_table_prose_close_preserved_as_code", func(t *testing.T) {
		md := strings.Join([]string{
			"Intro.",
			"",
			"    <table>",
			"    <tr><td>CODE</td></tr>",
			"",
			"Prose mentions </table> here.",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 0 {
			t.Fatalf("must not convert unclosed indented code example + prose close, got st.Tables=%d:\n%s", st.Tables, out)
		}
		if !strings.Contains(out, "    <table>") {
			t.Fatalf("altered indented code example:\n%s", out)
		}
	})

	t.Run("complete_indented_code_block_preserved", func(t *testing.T) {
		md := strings.Join([]string{
			"    <table>",
			"    <tr><td>CODE</td></tr>",
			"    </table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 0 {
			t.Fatalf("complete 4-space indented HTML code block must remain code, got st.Tables=%d:\n%s", st.Tables, out)
		}
	})

	t.Run("List_excess_indent_table_clamped_and_ordered_4col_preserved", func(t *testing.T) {
		ordered4 := strings.Join([]string{
			"10. item",
			"",
			"    <table>",
			"    <tr><td>O4</td></tr>",
			"    </table>",
		}, "\n")
		outO4, stO4 := NormalizeStructure(ordered4)
		if stO4.Tables != 1 || !strings.Contains(outO4, "\n\n    | O4 |\n    | --- |") {
			t.Fatalf("10. ordered list 4-space continuation should stay indented at 4 cols:\n%q", outO4)
		}

		markerExcess := strings.Join([]string{
			"-     <table>",
			"      <tr><td>EX</td></tr>",
			"</table>",
		}, "\n")
		outEx, stEx := NormalizeStructure(markerExcess)
		if stEx.Tables != 1 {
			t.Fatalf("marker excess indent expected 1 table, got %d:\n%s", stEx.Tables, outEx)
		}
		if strings.Contains(outEx, "-     |") || strings.Contains(outEx, "\n      |") {
			t.Fatalf("marker excess indent leaked >=5 spaces after '-' into GFM table:\n%q", outEx)
		}
	})

	t.Run("code_table_tag_variants_preserved", func(t *testing.T) {
		for _, md := range []string{
			"Use ``<table>`` literally.",
			"Use `<table>` literally.",
			"Use <code><table></code> literally.",
		} {
			out, st := NormalizeStructure(md)
			if st.Tables != 0 || !strings.Contains(out, "<table>") {
				t.Fatalf("code-wrapped table tag %q was altered or converted: st=%d out=%q", md, st.Tables, out)
			}
		}
	})

	t.Run("multiline_td_with_eq_and_following_row", func(t *testing.T) {
		md := strings.Join([]string{
			"<table>",
			"<tr><th>H</th></tr>",
			"<tr><td>para 1",
			"",
			"    para 2 <eq>x+y</eq></td></tr>",
			"<tr><td>next</td></tr>",
			"</table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 {
			t.Fatalf("expected 1 table, got %d:\n%s", st.Tables, out)
		}
		for _, want := range []string{"para 1", "para 2 $x+y$", "| next |"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in normalized output:\n%s", want, out)
			}
		}
	})

	t.Run("real_nested_table_containing_backtick_table", func(t *testing.T) {
		md := "<table><tr><th>H</th></tr><tr><td><table><tr><td>`<table>`</td></tr></table></td></tr></table>\n"
		out, st := NormalizeStructure(md)
		if st.Tables != 1 || !strings.Contains(out, "`<table>`") {
			t.Fatalf("nested table corrupted backtick `<table>`: st=%d out=%q", st.Tables, out)
		}
	})

	t.Run("nested_blockquote_tab_table", func(t *testing.T) {
		md := strings.Join([]string{
			"> > \t<table>",
			"> > \t<tr><td>Q2</td></tr>",
			"> >",
			"> > </table>",
		}, "\n")
		out, st := NormalizeStructure(md)
		if st.Tables != 1 || !strings.Contains(out, "> > | Q2 |\n> > | --- |") {
			t.Fatalf("nested blockquote tab table failed: st=%d out=%q", st.Tables, out)
		}
	})
}
