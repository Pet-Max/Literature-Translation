package repair

import (
	"fmt"
	"strings"
	"unicode"
)

// SparseBudget bounds generated sparse text independently of the dense grid.
// Reserve most of the allowance for values and coordinates, never header copies.
type SparseBudget struct{ left, labels int }

// NewSparseBudget 按输入字节规模分配可控的稀疏表格输出预算与表头标签配额。
func NewSparseBudget(inputBytes int) *SparseBudget {
	const limit = 32 << 20
	n := min(max(inputBytes, 0), limit/16)
	return &SparseBudget{left: min(limit, 4096+16*n), labels: min(n, 1<<20)}
}

// Take 尝试从剩余稀疏表格字节预算中扣减 n 字节，超限返回 false。
func (b *SparseBudget) Take(n int) bool {
	if n < 0 || n > b.left {
		return false
	}
	b.left -= n
	return true
}

// Header returns a small, inert label. In particular, never replay a frozen
// formula token, image source, code, link, or TeX markup in another cell.
func (b *SparseBudget) Header(text string) string {
	s := strings.TrimSpace(text)
	if len(s) == 0 || len(s) > 24 || len(s)+2 > b.labels || len(s)+2 > b.left/4 {
		return ""
	}
	for _, ch := range s {
		if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && ch != ' ' && ch != '-' {
			return ""
		}
	}
	b.labels -= len(s) + 2
	return "[" + s + "]"
}

// Keep sorted, disjoint, half-open intervals only for live row spans.
// A cell is visited once per spanned row, bounded by maxHTMLCellSpan, not
// once per covered column. Empty physical rows still advance the row index.
func sparseHTMLRows(rows []parsedHTMLRow, budget *SparseBudget, indent int) ([][]string, string) {
	type span struct{ start, end, stop int }
	var active, next []span
	out := make([][]string, 0, len(rows))
	hdr := make(map[int]string)
	heads := detectSemanticHeaderRows(rows)

	for ri, row := range rows {
		if !budget.Take(24 + indent) {
			return nil, warnSparseLimit
		}
		col := 1
		next = next[:0]
		remaining := active
		carry := func() {
			a := remaining[0]
			remaining = remaining[1:]
			if a.stop > ri+1 {
				next = append(next, a)
			}
		}
		var values []string
		for _, c := range row.cells {
			for len(remaining) > 0 && remaining[0].start == col {
				col = remaining[0].end
				carry()
			}
			end, stop := col+max(1, c.colspan), ri+max(1, c.rowspan)
			if stop > len(rows) || rows[stop-1].sectionID != row.sectionID || len(remaining) > 0 && end > remaining[0].start {
				return nil, warnSparsePlacement
			}
			if stop > ri+1 {
				next = append(next, span{col, end, stop})
			}
			val := strings.TrimSpace(c.text)
			if ri < heads && c.scope != "row" && c.scope != "rowgroup" && c.colspan == 1 {
				hdr[col] = val
			}
			if val != "" || stop > ri+1 || end > col+1 {
				label := fmt.Sprintf("C%d", col)
				if ri >= heads {
					label += budget.Header(hdr[col])
				}
				// A space prevents Markdown from turning [title](2x1) into a link.
				if stop > ri+1 || end > col+1 {
					label += fmt.Sprintf(" (%dx%d)", stop-ri, end-col)
				}
				if !budget.Take(len(label)+4) || !budget.Take(len(val)) {
					return nil, warnSparseLimit
				}
				values = append(values, label+"="+val)
			}
			col = end
		}
		for len(remaining) > 0 {
			carry()
		}
		active, next = next, active
		if len(values) == 0 {
			values = []string{"（空行）"}
		}
		out = append(out, values)
	}
	return out, ""
}
