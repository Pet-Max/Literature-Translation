package repair

import (
	"strings"
	"testing"
)

// 回归：HTML 表格内部“空行 + 4 空格/Tab 缩进的 <tr>”不得被误判为缩进代码块并整行冻结，
// 否则表格转换只能看到冻结之前的行，后续行会被静默丢弃。
// 已打开的顶层 <table> 内部、以表格结构标签开头的缩进行必须按表格内容处理。
func TestHTMLTableBlankLineThenIndentedRowsAreKept(t *testing.T) {
	cases := []struct {
		name  string
		table string
	}{
		{"blank_then_four_spaces", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <tr><td>gamma</td><td>delta</td></tr>\n</table>"},
		{"blank_then_tab", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n\t<tr><td>gamma</td><td>delta</td></tr>\n</table>"},
		{"blank_then_four_spaces_in_tbody", "<table>\n<tbody>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <tr><td>gamma</td><td>delta</td></tr>\n</tbody>\n</table>"},
		{"blank_then_two_indented_rows", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <tr><td>gamma</td><td>delta</td></tr>\n    <tr><td>epsilon</td><td>zeta</td></tr>\n</table>"},
		{"blank_then_indented_row_split_over_lines", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <tr>\n        <td>gamma</td>\n        <td>delta</td>\n    </tr>\n</table>"},
		{"blank_then_indented_closing_row_group", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <tr><td>gamma</td><td>delta</td></tr>\n\n    </tbody>\n</table>"},
		// 标签名不分大小写（与 tablesToMarkdown 的找表口径一致），大写/混写标签的缩进行同样保留。
		{"upper_table_upper_rows", "<TABLE>\n<TR><TD>alpha</TD><TD>beta</TD></TR>\n\n    <TR><TD>gamma</TD><TD>delta</TD></TR>\n</TABLE>"},
		{"lower_table_upper_indented_row", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <TR><TD>gamma</TD><TD>delta</TD></TR>\n</table>"},
		{"mixed_case_indented_row", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <Tr><Td>gamma</Td><Td>delta</Td></Tr>\n</table>"},
		{"blank_then_indented_cells_inside_row", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n<tr>\n\n    <td>gamma</td>\n\n    <td>delta</td>\n</tr>\n</table>"},
		{"blank_then_comment_and_row_on_one_line", "<table>\n<tr><td>alpha</td><td>beta</td></tr>\n\n    <!-- second row --><tr><td>gamma</td><td>delta</td></tr>\n</table>"},
		{"crlf_blank_then_indented_upper_row", "<table>\r\n<tr><td>alpha</td><td>beta</td></tr>\r\n\r\n    <TR><TD>gamma</TD><TD>delta</TD></TR>\r\n</table>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := "Intro paragraph.\n\n" + tc.table + "\n\nAfter paragraph AFTER99.\n"
			out, st := NormalizeStructure(in)
			if st.Tables != 1 || len(st.RejectedTables) > 0 {
				t.Fatalf("expected a clean 1-table conversion, got stats=%+v out=%q", st, out)
			}
			for _, cell := range []string{"alpha", "beta", "gamma", "delta", "AFTER99"} {
				if !strings.Contains(out, cell) {
					t.Fatalf("cell/text %q was silently dropped:\n%s", cell, out)
				}
			}
			for _, row := range []string{"| alpha | beta |", "| gamma | delta |"} {
				if !strings.Contains(out, row) {
					t.Fatalf("converted table is missing row %q:\n%s", row, out)
				}
			}
			if strings.Contains(out, "\x00") {
				t.Fatalf("a frozen placeholder leaked into the output:\n%q", out)
			}
		})
	}
}

// 反向护栏：顶层以 4 空格起头的真正代码块（哪怕里面是完整的 <table> 文本）不得被当成表格转换。
func TestHTMLTableIndentedCodeBlockStaysCodeAroundBlankLines(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantTables int
		code       string
		cell       string
	}{
		{
			name:       "single_line_unclosed",
			in:         "Intro.\n\n    <table>\n    <tr><td>notatable</td></tr>\n\nAfter CODE99.\n",
			wantTables: 0,
			code:       "    <table>\n    <tr><td>notatable</td></tr>",
			cell:       "notatable",
		},
		{
			name:       "multi_line_closed",
			in:         "Intro.\n\n    <table>\n        <tr><td>notatable</td></tr>\n    </table>\n\nAfter CODE99.\n",
			wantTables: 0,
			code:       "    <table>\n        <tr><td>notatable</td></tr>\n    </table>",
			cell:       "notatable",
		},
		{
			name:       "code_after_a_real_table",
			in:         "<table>\n<tr><td>alpha</td></tr>\n</table>\n\n    <table>\n        <tr><td>sample</td></tr>\n    </table>\n\nAfter CODE99.\n",
			wantTables: 1,
			code:       "    <table>\n        <tr><td>sample</td></tr>\n    </table>",
			cell:       "sample",
		},
		// 大写标签的缩进代码块同样是代码块（放行规则不分大小写，位置判断也必须不分大小写）。
		{
			name:       "upper_code_block_stays_code",
			in:         "Intro.\n\n    <TABLE>\n    <TR><TD>notatable</TD></TR>\n\nAfter CODE99.\n",
			wantTables: 0,
			code:       "    <TABLE>\n    <TR><TD>notatable</TD></TR>",
			cell:       "notatable",
		},
		{
			name:       "upper_code_after_a_real_table",
			in:         "<table>\n<tr><td>alpha</td></tr>\n</table>\n\n    <TABLE>\n        <TR><TD>sample</TD></TR>\n    </TABLE>\n\nAfter CODE99.\n",
			wantTables: 1,
			code:       "    <TABLE>\n        <TR><TD>sample</TD></TR>\n    </TABLE>",
			cell:       "sample",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, st := NormalizeStructure(tc.in)
			if st.Tables != tc.wantTables {
				t.Fatalf("expected %d converted table(s), got stats=%+v out=%q", tc.wantTables, st, out)
			}
			if !strings.Contains(out, tc.code) {
				t.Fatalf("indented code sample was not kept verbatim; want %q in:\n%q", tc.code, out)
			}
			if strings.Contains(out, "| "+tc.cell) {
				t.Fatalf("indented code sample was rewritten as a table row:\n%q", out)
			}
			if !strings.Contains(out, "After CODE99.") {
				t.Fatalf("text after the code sample was lost:\n%q", out)
			}
		})
	}
}
