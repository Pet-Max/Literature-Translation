package render

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

// Goldmark truncates data rows to the width of the header. Only touch actual
// parsed tables, after TeX has been frozen. Never split a fenced code sample.
type TableAudit struct {
	Widened    int
	Incomplete bool
	Warnings   []string
}

// AddWarning 记录一条去重后的表格结构告警文案。
func (a *TableAudit) AddWarning(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	for _, w := range a.Warnings {
		if w == msg {
			return
		}
	}
	a.Warnings = append(a.Warnings, msg)
}

// AllWarnings 按不完整拒导、超宽补齐与自定义明细的顺序返回全部表格结构告警。
func (a TableAudit) AllWarnings() []string {
	var out []string
	if a.Incomplete {
		if len(a.Warnings) == 0 {
			out = append(out, "表格数据列超出表头且无法安全补齐，请检查原文表头或转义竖线")
		}
	} else if a.Widened > 0 {
		out = append(out, fmt.Sprintf("%d 张表的数据列超出表头，已补空表头以保留尾列，请核对列对应关系", a.Widened))
	}
	out = append(out, a.Warnings...)
	return out
}

// Warning 将 AllWarnings 拼接为单条以中文分号分隔的摘要；无告警时返回空串。
func (a TableAudit) Warning() string {
	ws := a.AllWarnings()
	if len(ws) == 0 {
		return ""
	}
	return strings.Join(ws, "；")
}

// 与 internal/repair/tables.go 保持同一表格网格上限（单表 50,000 / 全文 150,000 格），
// 避免 repair 已通过校验的稠密表在 render 阶段被再次稀疏化并丢失原有结构告警。
const (
	maxMDTableCols      = 64
	maxMDTableGridCells = 50_000
	maxMDDocGridCells   = 150_000
	maxMDTableRawCells  = 100_000
)

func safeMulInt(a, b int) (int, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a == 0 || b == 0 {
		return 0, true
	}
	const maxInt = int(^uint(0) >> 1)
	if a > maxInt/b {
		return 0, false
	}
	return a * b, true
}

func splitBQPrefix(line []byte) (prefix, inner []byte) {
	i := 0
	for i < len(line) {
		j := i
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if j < len(line) && line[j] == '>' {
			j++
			if j < len(line) && line[j] == ' ' {
				j++
			}
			i = j
			continue
		}
		break
	}
	return line[:i], line[i:]
}

func isGFMDelimiterLine(line []byte) (cols int, ok bool) {
	s := bytes.TrimSpace(line)
	if len(s) == 0 || !bytes.ContainsRune(s, '-') {
		return 0, false
	}
	hasPipe := bytes.ContainsRune(s, '|')
	if !hasPipe && !bytes.ContainsRune(s, ':') {
		// Pure "---" without pipes could be Setext/thematic break unless table header has pipes.
		for _, ch := range s {
			if ch != '-' && ch != ' ' && ch != '\t' {
				hasPipe = true
				break
			}
		}
	}
	s = bytes.TrimPrefix(s, []byte("|"))
	s = bytes.TrimSuffix(s, []byte("|"))
	if len(s) == 0 {
		return 0, false
	}
	parts := bytes.Split(s, []byte("|"))
	for _, p := range parts {
		cell := bytes.TrimSpace(p)
		if len(cell) == 0 {
			return 0, false
		}
		cell = bytes.TrimPrefix(cell, []byte(":"))
		cell = bytes.TrimSuffix(cell, []byte(":"))
		if len(cell) == 0 {
			return 0, false
		}
		for _, ch := range cell {
			if ch != '-' {
				return 0, false
			}
		}
		cols++
	}
	return cols, cols > 0
}

type indexedMDCell struct {
	col  int
	text string
}

func isUnescapedPipeAt(b []byte, idx int) bool {
	if idx < 0 || idx >= len(b) || b[idx] != '|' {
		return false
	}
	bs := 0
	for k := idx - 1; k >= 0 && b[k] == '\\'; k-- {
		bs++
	}
	return bs%2 == 0
}

// tableRowPipeSplits 返回一行 GFM 表格中真正拆格的竖线字节下标：
//   - 反引号行内代码片段外沿用 CommonMark 奇偶反斜杠规则（偶数个反斜杠后的 | 拆格）；
//   - 反引号代码片段内对齐 goldmark extension/table 规则：只要 | 前紧邻 \ 即视为已转义不拆格，
//     避免 `a\\|b`（Goldmark 还原为单格 `a\|b`）被误判为多列而触发错误拓宽。
func tableRowPipeSplits(b []byte) []int {
	var splits []int
	inCode := false
	codeTicks := 0
	for i := 0; i < len(b); {
		if b[i] == '`' {
			j := i
			for j < len(b) && b[j] == '`' {
				j++
			}
			n := j - i
			if !inCode {
				// 仅在同行存在等长闭合反引号串时进入代码片段。
				if hasMatchingBackticks(b, j, n) {
					inCode = true
					codeTicks = n
				}
			} else if n == codeTicks {
				inCode = false
				codeTicks = 0
			}
			i = j
			continue
		}
		if b[i] == '|' {
			if inCode {
				if i == 0 || b[i-1] != '\\' {
					splits = append(splits, i)
				}
			} else if isUnescapedPipeAt(b, i) {
				splits = append(splits, i)
			}
		}
		i++
	}
	return splits
}

func hasMatchingBackticks(b []byte, from, n int) bool {
	for i := from; i < len(b); {
		if b[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(b) && b[j] == '`' {
			j++
		}
		if j-i == n {
			return true
		}
		i = j
	}
	return false
}

func isIndentedCodeLine(inner []byte) bool {
	cols := 0
	for _, ch := range inner {
		switch ch {
		case ' ':
			cols++
		case '\t':
			cols += 4 - (cols % 4)
		default:
			return cols >= 4
		}
		if cols >= 4 {
			return true
		}
	}
	return false
}

func rowIndexedCellsAndCount(line []byte) (nonEmpty []indexedMDCell, cols int) {
	trimmed := bytes.TrimSpace(line)
	trimmed = bytes.TrimPrefix(trimmed, []byte("|"))
	if len(trimmed) > 0 && isUnescapedPipeAt(trimmed, len(trimmed)-1) {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if len(trimmed) == 0 {
		return nil, 0
	}
	splits := tableRowPipeSplits(trimmed)
	start := 0
	for _, idx := range splits {
		cols++
		cell := strings.TrimSpace(string(trimmed[start:idx]))
		if cell != "" {
			nonEmpty = append(nonEmpty, indexedMDCell{col: cols, text: cell})
		}
		start = idx + 1
	}
	cols++
	cell := strings.TrimSpace(string(trimmed[start:]))
	if cell != "" {
		nonEmpty = append(nonEmpty, indexedMDCell{col: cols, text: cell})
	}
	return nonEmpty, cols
}

// precheckMarkdownTableBudget scans Markdown pipe tables BEFORE goldmark builds AST nodes,
// preventing goldmark from padding sparse wide tables into millions of empty *extast.TableCell allocations.
func precheckMarkdownTableBudget(src []byte) ([]byte, TableAudit) {
	var audit TableAudit
	lines := bytes.SplitAfter(src, []byte("\n"))
	if len(lines) < 2 {
		return src, audit
	}

	var out bytes.Buffer
	changed := false
	remainingDocGrid := maxMDDocGridCells
	sparseBudget := repair.NewSparseBudget(len(src))
	var fenceBQ []byte
	var fenceChar byte
	fenceLen := 0
	afterBlank := true
	inIndentedCode := false

	lineText := func(b []byte) []byte {
		return bytes.TrimRight(b, "\r\n")
	}

	i := 0
	for i < len(lines) {
		raw := lineText(lines[i])
		bqRaw, inner := splitBQPrefix(raw)
		bqNorm := bytes.TrimSpace(bqRaw)
		if fenceChar != 0 && len(fenceBQ) > 0 && !bytes.Equal(bqNorm, fenceBQ) {
			// 离开开启围栏的引用块时自动关闭围栏状态，避免未闭合引用围栏压制后续顶层表格预检。
			fenceBQ, fenceChar, fenceLen = nil, 0, 0
		}
		if fc, fl, ok := markdownmeta.FenceLine(inner); ok {
			trimmedInner := bytes.TrimLeft(inner, " \t")
			if fenceChar == 0 {
				fenceBQ, fenceChar, fenceLen = bqNorm, fc, fl
			} else if bytes.Equal(bqNorm, fenceBQ) && fc == fenceChar && fl >= fenceLen && len(bytes.TrimSpace(trimmedInner[fl:])) == 0 {
				fenceBQ, fenceChar, fenceLen = nil, 0, 0
			}
			afterBlank = false
			inIndentedCode = false
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}
		if fenceChar != 0 {
			afterBlank = false
			inIndentedCode = false
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}
		if len(bytes.TrimSpace(inner)) == 0 {
			afterBlank = true
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}
		if isIndentedCodeLine(inner) && (afterBlank || inIndentedCode) {
			inIndentedCode = true
			afterBlank = false
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}
		inIndentedCode = false
		afterBlank = false
		if i+1 >= len(lines) {
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}

		bq1, hdrInner := splitBQPrefix(lineText(lines[i]))
		bq2, delimInner := splitBQPrefix(lineText(lines[i+1]))
		if !bytes.Equal(bytes.TrimSpace(bq1), bytes.TrimSpace(bq2)) || !bytes.ContainsRune(hdrInner, '|') {
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}
		sepCols, okDelim := isGFMDelimiterLine(delimInner)
		if !okDelim {
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}

		hdrNonEmpty, hdrCols := rowIndexedCellsAndCount(hdrInner)
		if hdrCols == 0 || hdrCols != sepCols {
			if changed {
				out.Write(lines[i])
			}
			i++
			continue
		}
		maxRowCols := max(sepCols, hdrCols)
		actualNonEmpty := len(hdrNonEmpty)
		j := i + 2
		for j < len(lines) {
			curRaw := lineText(lines[j])
			if len(bytes.TrimSpace(curRaw)) == 0 {
				break
			}
			curBQ, curInner := splitBQPrefix(curRaw)
			if !bytes.Equal(bytes.TrimSpace(curBQ), bytes.TrimSpace(bq1)) {
				break
			}
			if markdownmeta.TableInterrupt(curInner) {
				break
			}
			if actualNonEmpty <= maxMDTableRawCells {
				nonEmpty, w := rowIndexedCellsAndCount(curInner)
				if w == 0 {
					break
				}
				if w > maxRowCols {
					maxRowCols = w
				}
				actualNonEmpty += len(nonEmpty)
			}
			j++
		}

		nRows := 1 + (j - (i + 2))
		gridCells, mulOK := safeMulInt(nRows, maxRowCols)
		sparseBloat := gridCells > 4096 && gridCells > max(actualNonEmpty, 1)*8
		overBudget := !mulOK || maxRowCols > maxMDTableCols || gridCells > maxMDTableGridCells || remainingDocGrid < gridCells || sparseBloat
		if !overBudget {
			remainingDocGrid -= gridCells
			if changed {
				for k := i; k < j; k++ {
					out.Write(lines[k])
				}
			}
			i = j
			continue
		}

		if !changed {
			changed = true
			for k := 0; k < i; k++ {
				out.Write(lines[k])
			}
		}

		if actualNonEmpty > maxMDTableRawCells {
			audit.Incomplete = true
			audit.AddWarning("Markdown 表格原始单元格总数超出安全硬限制，无法安全保留")
			out.Write(bq1)
			out.WriteString("[Markdown 表格规模超出安全硬限制，已拒绝展开]\n\n")
			i = j
			continue
		}

		audit.AddWarning("Markdown 表格列数或稀疏网格规模超过安全预算，已按稀疏行保留列坐标与内容并停用二维补齐")
		hdrLabels := make(map[int]string, len(hdrNonEmpty))
		for _, hc := range hdrNonEmpty {
			hdrLabels[hc.col] = hc.text
		}
		emitRowLine := func(rowIdx int, isHeader bool, cells []indexedMDCell) bool {
			if !sparseBudget.Take(24 + 2*len(bq1)) {
				return false
			}
			var numBuf [24]byte
			out.Write(bq1)
			out.WriteByte('R')
			out.Write(strconv.AppendInt(numBuf[:0], int64(rowIdx), 10))
			out.WriteString(": ")
			if len(cells) == 0 {
				out.WriteString("(empty)")
			}
			for pos, c := range cells {
				label := ""
				if !isHeader {
					label = sparseBudget.Header(hdrLabels[c.col])
				}
				if !sparseBudget.Take(12+len(label)) || !sparseBudget.Take(len(c.text)) {
					return false
				}
				if pos > 0 {
					out.WriteString(" ; ")
				}
				out.WriteByte('C')
				out.Write(strconv.AppendInt(numBuf[:0], int64(c.col), 10))
				out.WriteString(label)
				out.WriteByte('=')
				out.WriteString(c.text)
			}
			return true
		}
		sparseStart := out.Len()
		complete := emitRowLine(1, true, hdrNonEmpty)
		rowNum := 1
		const chunkRows = 48
		for k := i + 2; complete && k < j; k++ {
			rowNum++
			if (rowNum-1)%chunkRows == 0 {
				if len(bq1) > 0 {
					out.WriteByte('\n')
					out.Write(bytes.TrimRight(bq1, " \t"))
					out.WriteByte('\n')
				} else {
					out.WriteString("\n\n")
				}
			} else {
				out.WriteString("  \n")
			}
			_, rowInner := splitBQPrefix(lineText(lines[k]))
			cells, _ := rowIndexedCellsAndCount(rowInner)
			complete = emitRowLine(rowNum, false, cells)
		}
		if !complete {
			out.Truncate(sparseStart)
			audit.Incomplete = true
			audit.AddWarning("Markdown 表格稀疏输出超过安全字节预算，已拒绝导出")
		}
		out.WriteString("\n\n")

		// Strip stale lit-table metadata immediately following an intentionally sparsified table,
		// while preserving any upstream warning or rejection flag carried by that metadata comment.
		nextIdx := j
		for nextIdx < len(lines) {
			nbq, nInner := splitBQPrefix(lineText(lines[nextIdx]))
			if len(bytes.TrimSpace(nInner)) == 0 && (len(bytes.TrimSpace(nbq)) == 0 || bytes.Equal(bytes.TrimSpace(nbq), bytes.TrimSpace(bq1))) {
				nextIdx++
				continue
			}
			break
		}
		if nextIdx < len(lines) {
			nbq, metaInner := splitBQPrefix(lineText(lines[nextIdx]))
			trimmedMeta := bytes.TrimSpace(metaInner)
			if bytes.Equal(bytes.TrimSpace(nbq), bytes.TrimSpace(bq1)) && litTableCommentRe.Match(trimmedMeta) {
				if parsed, okMeta := parseLitTableMetaComment(string(trimmedMeta)); okMeta {
					if parsed.rejected {
						audit.Incomplete = true
					}
					if parsed.warning != "" {
						audit.AddWarning(parsed.warning)
					}
				}
				j = nextIdx + 1
			}
		}
		i = j
	}
	if !changed {
		return src, audit
	}
	return out.Bytes(), audit
}

// Match extension.Table's boundary rules, including escaped vertical bars inside and outside code spans.
func rowWidth(line []byte) int {
	line = bytes.TrimSpace(line)
	line = bytes.TrimPrefix(line, []byte("|"))
	if len(line) > 0 && isUnescapedPipeAt(line, len(line)-1) {
		line = line[:len(line)-1]
	}
	if len(line) == 0 {
		return 0
	}
	return len(tableRowPipeSplits(line)) + 1
}

func widenTables(doc ast.Node, src []byte) ([]byte, TableAudit) {
	var out bytes.Buffer
	var audit TableAudit
	last := 0
	remainingDocGrid := maxMDDocGridCells
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		table, ok := node.(*extast.Table)
		if !entering || !ok {
			return ast.WalkContinue, nil
		}
		cols := len(table.Alignments)
		width := cols
		first := -1
		for r := table.FirstChild(); r != nil; r = r.NextSibling() {
			if _, ok := r.(*extast.TableRow); !ok {
				continue
			}
			pos := r.Pos()
			if pos < 0 || pos >= len(src) {
				continue
			}
			if first < 0 {
				first = pos
			}
			line, _, _ := bytes.Cut(src[pos:], []byte("\n"))
			width = max(width, rowWidth(line))
		}
		gridCells, mulOK := safeMulInt(width, max(1, table.ChildCount()))
		if !mulOK || width > maxMDTableCols || gridCells > maxMDTableGridCells || remainingDocGrid < gridCells {
			audit.Incomplete = true
			audit.AddWarning("表格数据列超出表头且无法安全补齐，请检查原文表头或转义竖线")
			return ast.WalkStop, nil
		}
		remainingDocGrid -= gridCells
		if width <= cols {
			return ast.WalkSkipChildren, nil
		}
		delim := bytes.LastIndexByte(src[:first], '\n')
		if delim <= last {
			audit.Incomplete = true
			audit.AddWarning("表格数据列超出表头且无法安全补齐，请检查原文表头或转义竖线")
			return ast.WalkStop, nil
		}
		head := bytes.LastIndexByte(src[:delim], '\n')
		if head < last {
			audit.Incomplete = true
			audit.AddWarning("表格数据列超出表头且无法安全补齐，请检查原文表头或转义竖线")
			return ast.WalkStop, nil
		}
		for i, end := range []int{head, delim} {
			for end > last && (src[end-1] == '\r' || src[end-1] == ' ' || src[end-1] == '\t') {
				end--
			}
			out.Write(src[last:end])
			last = end
			if end == 0 || !isUnescapedPipeAt(src, end-1) {
				out.WriteByte('|')
			}
			filler := "   |"
			if i == 1 {
				filler = " --- |"
			}
			out.WriteString(strings.Repeat(filler, width-cols))
		}
		audit.Widened++
		return ast.WalkSkipChildren, nil
	})
	if audit.Widened == 0 || audit.Incomplete {
		return src, audit
	}
	out.Write(src[last:])
	return out.Bytes(), audit
}
