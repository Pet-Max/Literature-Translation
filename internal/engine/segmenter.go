// segmenter.go — 把 Markdown 按标题层级切成适合喂给 LLM 的段。
//
// 切段规则：
//  1. 遇到标题行（# ~ ######）且当前段非空 → 开新段（标题随新段走）；
//  2. 段内按空行分节累加，超过 max_chars 上限 → 收束当前段；
//  3. 单个段落本身超上限（罕见，如超长表格冻结后仍超）→ 在上限附近
//     最近的换行处硬切。
//
// 切段保持原文逐字拼接（"\n\n" 连接），保证回填组装后与原文只差段与段
// 之间的分隔符——不对内容做任何改写。
//
// 字符长度与切片一律按 rune 计数，保持段落边界和字符坐标一致
// （[]rune），保证与既有字符计数约定在含希腊字母/重音符/中日韩字符的文本上结果一致。
package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"
)

// headingRe 标题行（# ~ ######）。标题模式带 (?m)；对单行匹配时
// ^ 即行首，语义一致；validator 在整篇文本上使用时 (?m) 必需。
var headingRe = regexp.MustCompile(`(?m)^#{1,6}\s`)

// refHeadRe 文献条目段首（[N] 或章内编号 [N.M] 开头）。
var refHeadRe = regexp.MustCompile(`^\[\d{1,3}(?:\.\d{1,3})?\]\s`)

// blockSplitRe 空行分块。
var blockSplitRe = regexp.MustCompile(`\n\s*\n`)

// DefaultMaxChars 默认切段上限（字符数，rune 口径）。
const DefaultMaxChars = 3000

// runeLen 字符数。
func runeLen(s string) int { return utf8.RuneCountInString(s) }

// Split 返回切段列表；空文本返回 []。
func Split(text string, maxChars int) []string {
	text = repair.StripLeadingBOM(text)
	text = strings.Trim(text, "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}

	lines := strings.Split(text, "\n")
	protected := protectedLines(text)

	// 第一步：按标题行切成"节"（标题 + 后续内容直到下一标题），围栏代码块内的 # 注释不切
	sections := [][]string{{}}
	inFence, fenceMark := false, ""
	for idx, line := range lines {
		inFence, fenceMark = updateFenceState(strings.TrimSpace(line), inFence, fenceMark)
		last := len(sections) - 1
		if !inFence && !protected[idx] && headingRe.MatchString(line) && len(sections[last]) > 0 {
			sections = append(sections, []string{line})
		} else {
			sections[last] = append(sections[last], line)
		}
	}
	kept := sections[:0]
	for _, s := range sections {
		if strings.TrimSpace(strings.Join(s, "")) != "" {
			kept = append(kept, s)
		}
	}
	sections = kept

	// 第二步：节内按空行分小块，贪心装袋到 max_chars
	var chunks []string
	var bag []string
	bagLen := 0

	flush := func() {
		if len(bag) > 0 {
			chunks = append(chunks, strings.Join(bag, "\n\n"))
			bag, bagLen = nil, 0
		}
	}

	tableSeq := 0
	for _, section := range sections {
		joined := strings.Join(section, "\n")
		blocks := splitSectionBlocks(joined)
		for _, block := range blocks {
			if strings.TrimSpace(block) == "" {
				continue
			}
			if refHeadRe.MatchString(block) {
				// 文献条目（[N] 或 [N.M] 开头）独立成段：不被前后文打包，
				// 便于上层逐条甄别（保留原文或单独翻译）
				flush()
			}
			if runeLen(block) > maxChars {
				flush()
				if tableParts, isTable := splitLongTableBlock(block, maxChars, &tableSeq); isTable && len(tableParts) > 0 {
					chunks = append(chunks, tableParts...)
				} else {
					chunks = append(chunks, hardSplit(block, maxChars)...)
				}
				continue
			}
			if bagLen+runeLen(block)+2 > maxChars {
				flush()
			}
			bag = append(bag, block)
			bagLen += runeLen(block) + 2
		}
		// 标题节边界处收束，避免翻译段横跨两个章节
		if strings.HasPrefix(strings.TrimLeftFunc(joined, unicode.IsSpace), "#") {
			flush()
		}
	}
	flush()
	return chunks
}

// updateFenceState 按 CommonMark 围栏规则更新围栏状态：
// 反引号开行不得在信息串内含反引号（排除单行行内代码 ```code```），
// 波浪线开行不得在信息串内含 ~~~，闭合行须只包含同类围栏字符。
func updateFenceState(trimmed string, inFence bool, fenceMark string) (bool, string) {
	if !strings.HasPrefix(trimmed, "```") && !strings.HasPrefix(trimmed, "~~~") {
		return inFence, fenceMark
	}
	mark := trimmed[:3]
	if !inFence {
		rest := strings.TrimLeft(trimmed, mark[:1])
		if (mark == "```" && strings.Contains(rest, "`")) ||
			(mark == "~~~" && strings.Contains(rest, "~~~")) {
			return false, ""
		}
		return true, mark
	}
	if mark == fenceMark && strings.Trim(trimmed, mark[:1]) == "" {
		return false, ""
	}
	return inFence, fenceMark
}

// A heading-looking line or blank line within a display must not split it.
func protectedLines(s string) map[int]bool {
	inside := make(map[int]bool)
	line, last := 0, 0
	for _, r := range regions(s) {
		line += strings.Count(s[last:r.start], "\n")
		last = r.end
		for n := strings.Count(s[r.start:r.end], "\n"); n > 0; n-- {
			line++
			inside[line] = true
		}
	}
	return inside
}

// splitSectionBlocks 按空行将单节正文拆为块，但保留围栏代码块（``` / ~~~）内部的空行，
// 防止多空行代码块被拆散跨入不同翻译段。
func splitSectionBlocks(joined string) []string {
	joined = strings.Trim(joined, "\n")
	protected := protectedLines(joined)
	lines := strings.Split(joined, "\n")
	var blocks []string
	var cur []string
	inFence, fenceMark := false, ""
	flushCur := func() {
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n"))
			cur = nil
		}
	}
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		inFence, fenceMark = updateFenceState(trimmed, inFence, fenceMark)
		if !inFence && !protected[idx] && trimmed == "" {
			flushCur()
			continue
		}
		cur = append(cur, line)
	}
	flushCur()
	// 将紧跟在管道表格后的 <!-- lit-table: ... --> 绑定为同一逻辑块，避免短表与元数据跨段拆开。
	merged := make([]string, 0, len(blocks))
	for i := 0; i < len(blocks); i++ {
		if i+1 < len(blocks) && isGFMPipeTableBlock(blocks[i]) && litTableMetaOnlyRe.MatchString(blocks[i+1]) {
			_, _, _, tblBQ, ok := parseGFMTableBlock(blocks[i])
			metaBQ, metaInner := stripSingleLineBQPrefix(blocks[i+1])
			if ok && tblBQ == metaBQ {
				joiner := "\n\n"
				if tblBQ != "" {
					joiner = "\n" + strings.TrimRight(tblBQ, " ") + "\n"
				}
				merged = append(merged, blocks[i]+joiner+tblBQ+strings.TrimSpace(metaInner))
				i++
				continue
			}
		}
		merged = append(merged, blocks[i])
	}
	return merged
}

// hardSplit 超长单块的硬切：优先在换行处断开。
//
// 切点不落进冻结区（代码/公式/表格/图片）内部——$$…$$ 被从中间切断后
// 定界符不配对，freeze 匹配不到，裸 LaTeX 会被模型改写。区间本身超限时
// 宁可整段超长也不截断。
func hardSplit(block string, maxChars int) []string {
	spans := ProtectedSpans(block)
	rest := []rune(block)

	spanAt := func(pos int) (int, int, bool) {
		// 严格落在区间内部（恰好在边界上不算被切）
		for _, s := range spans {
			if s.Start < pos && pos < s.End {
				return s.Start, s.End, true
			}
		}
		return 0, 0, false
	}

	var parts []string
	base := 0 // rest 在 block 中的 rune 起始偏移（spans 用 block 坐标）
	for len(rest) > maxChars {
		window := rest[:maxChars]
		nl := -1
		for i := len(window) - 1; i >= 0; i-- {
			if window[i] == '\n' {
				nl = i
				break
			}
		}
		cut := maxChars
		inlineCut := false
		if nl > maxChars/2 {
			cut = nl
		} else {
			// 无换行可切时按「句末标点 → 空白边界」逐级回退，避免把英文单词拦腰截断。
			sentCut, spaceCut := -1, -1
			for i := len(window) - 1; i > maxChars/2; i-- {
				r := window[i]
				if r == '。' || r == '；' || r == '！' || r == '？' {
					sentCut = i + 1
					break
				}
				if unicode.IsSpace(r) {
					if spaceCut < 0 {
						spaceCut = i
					}
					if i > 0 && (window[i-1] == '.' || window[i-1] == '?' || window[i-1] == '!') {
						sentCut = i
						break
					}
				}
			}
			if sentCut > maxChars/2 {
				cut = sentCut
				inlineCut = true
			} else if spaceCut > maxChars/2 {
				cut = spaceCut
				inlineCut = true
			}
		}
		if s, e, ok := spanAt(base + cut); ok {
			if s-base > maxChars/2 {
				cut = s - base // 切在冻结区起点，区间整体留给下一段
			} else {
				cut = e - base // 区间跟着本段走，宁可超长
				if cut > len(rest) {
					cut = len(rest)
				}
			}
		}
		if cut <= 0 || cut >= len(rest) {
			// 单个超限冻结区独占：整段保留（同时防死循环）
			parts = append(parts, string(rest))
			rest = nil
			break
		}
		if inlineCut {
			parts = append(parts, strings.TrimRight(string(rest[:cut]), " \t\r"))
		} else {
			parts = append(parts, strings.TrimRight(string(rest[:cut]), "\r"))
		}
		nxtRunes := rest[cut:]
		i := 0
		if inlineCut {
			for i < len(nxtRunes) && (nxtRunes[i] == ' ' || nxtRunes[i] == '\t' || nxtRunes[i] == '\n' || nxtRunes[i] == '\r') {
				i++
			}
		} else {
			for i < len(nxtRunes) && (nxtRunes[i] == '\n' || nxtRunes[i] == '\r') {
				i++
			}
		}
		nxt := nxtRunes[i:]
		base += len(rest) - len(nxt)
		rest = nxt
	}
	if len(rest) > 0 {
		parts = append(parts, string(rest))
	}
	return parts
}

var (
	litTableMetaOnlyRe = regexp.MustCompile(`^\s*(?:>[ \t]*)*<!--\s*lit-table:[^\n]*?-->\s*$`)
	litTableMetaAnyRe  = regexp.MustCompile(`(?m)^(?:[ \t]*>[ \t]*)*<!--\s*lit-table:[^\n]*?-->\s*$`)
	litTablePartRe     = regexp.MustCompile(`(?m)^(?:[ \t]*>[ \t]*)*<!--\s*lit-table-part:\s*id=([A-Za-z0-9_]+)\s+seq=(\d+)/(\d+)(?:\s+head=([01]))?\s*-->\s*$`)
	litRowAnchorRe     = regexp.MustCompile(`<!--\s*lit-row:(\d+)\s*-->[ \t]*`)
)

func stripSingleLineBQPrefix(line string) (bqPrefix string, rest string) {
	depth := 0
	i := 0
	for i < len(line) {
		j := i
		for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
			j++
		}
		if j < len(line) && line[j] == '>' {
			depth++
			j++
			if j < len(line) && line[j] == ' ' {
				j++
			}
			i = j
			continue
		}
		break
	}
	if depth == 0 {
		return "", line
	}
	return strings.Repeat("> ", depth), line[i:]
}

func stripCommonBQPrefix(lines []string) (bqPrefix string, stripped []string, uniform bool) {
	if len(lines) == 0 {
		return "", nil, false
	}
	bq0, rest0 := stripSingleLineBQPrefix(lines[0])
	stripped = make([]string, len(lines))
	stripped[0] = rest0
	for i := 1; i < len(lines); i++ {
		bqi, resti := stripSingleLineBQPrefix(lines[i])
		if bqi != bq0 {
			return "", nil, false
		}
		stripped[i] = resti
	}
	return bq0, stripped, true
}

func protectedPipeSpans(s string) []repair.MDSpan {
	if !strings.ContainsAny(s, "$\x60\\") {
		return nil
	}
	var out []repair.MDSpan
	for _, sp := range repair.MarkdownSpans(s) {
		switch sp.Kind {
		case repair.CodeSpan, repair.DisplayMath, repair.InlineMath:
			out = append(out, sp)
		}
	}
	return out
}

func isTablePipeAt(s string, idx int, protected []repair.MDSpan) bool {
	if idx < 0 || idx >= len(s) || s[idx] != '|' {
		return false
	}
	bs := 0
	for k := idx - 1; k >= 0 && s[k] == '\\'; k-- {
		bs++
	}
	if bs%2 != 0 {
		return false
	}
	for _, sp := range protected {
		if idx < sp.Start {
			break
		}
		if idx < sp.End {
			return false
		}
	}
	return true
}

func hasUnescapedPipe(s string) bool {
	prot := protectedPipeSpans(s)
	for i := 0; i < len(s); i++ {
		if isTablePipeAt(s, i, prot) {
			return true
		}
	}
	return false
}

// stripListItemTablePrefix 识别列表项首行直接跟管道表格行的前缀（如 "- | H1 | H2 |" 或 "1. | H1 | H2 |"），
// 返回首行标记前缀、后续行等宽缩进前缀及剥离前缀后的表格行文本。
func stripListItemTablePrefix(line string) (marker, contIndent, rest string, ok bool) {
	sp := 0
	for sp < len(line) && sp < 3 && line[sp] == ' ' {
		sp++
	}
	if sp >= len(line) {
		return "", "", line, false
	}
	var end int
	switch line[sp] {
	case '-', '*', '+':
		if sp+1 >= len(line) || (line[sp+1] != ' ' && line[sp+1] != '\t') {
			return "", "", line, false
		}
		end = sp + 1
	default:
		if line[sp] < '0' || line[sp] > '9' {
			return "", "", line, false
		}
		d := sp
		for d < len(line) && line[d] >= '0' && line[d] <= '9' && d-sp < 9 {
			d++
		}
		if d >= len(line) || (line[d] != '.' && line[d] != ')') || d+1 >= len(line) || (line[d+1] != ' ' && line[d+1] != '\t') {
			return "", "", line, false
		}
		end = d + 1
	}
	for end < len(line) && (line[end] == ' ' || line[end] == '\t') {
		end++
	}
	after := line[end:]
	if after == "" || !isGFMTableRowLine(after) {
		return "", "", line, false
	}
	return line[:end], strings.Repeat(" ", end), after, true
}

func stripTableListContext(stripped []string) (cleaned []string, listMarker, listIndent string) {
	if len(stripped) < 2 {
		return stripped, "", ""
	}
	marker, contIndent, hdr, ok := stripListItemTablePrefix(stripped[0])
	if !ok {
		return stripped, "", ""
	}
	out := make([]string, len(stripped))
	out[0] = hdr
	for i := 1; i < len(stripped); i++ {
		if strings.HasPrefix(stripped[i], contIndent) {
			out[i] = stripped[i][len(contIndent):]
		} else {
			out[i] = stripped[i]
		}
	}
	return out, marker, contIndent
}

func splitGFMRowCells(s string) (cells []string, hasLead, hasTrail bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, false, false
	}
	if strings.HasPrefix(trimmed, "|") {
		hasLead = true
		trimmed = trimmed[1:]
	}
	prot := protectedPipeSpans(trimmed)
	if isTablePipeAt(trimmed, len(trimmed)-1, prot) {
		hasTrail = true
		trimmed = trimmed[:len(trimmed)-1]
	}
	start := 0
	for i := 0; i <= len(trimmed); i++ {
		isSep := i == len(trimmed) || isTablePipeAt(trimmed, i, prot)
		if isSep {
			cells = append(cells, trimmed[start:i])
			start = i + 1
		}
	}
	return cells, hasLead, hasTrail
}

func rebuildGFMRow(cells []string, hasLead, hasTrail bool) string {
	trimmed := make([]string, len(cells))
	for i, c := range cells {
		trimmed[i] = strings.TrimSpace(c)
	}
	joined := strings.Join(trimmed, " | ")
	if hasLead && hasTrail {
		return "| " + joined + " |"
	}
	if hasLead {
		return "| " + joined
	}
	if hasTrail {
		return joined + " |"
	}
	return joined
}

func parseGFMTableSepLine(s string) (cols int, outerPipes bool, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || !strings.ContainsRune(s, '-') || !hasUnescapedPipe(s) {
		return 0, false, false
	}
	cells, hasLead, hasTrail := splitGFMRowCells(s)
	if len(cells) == 0 {
		return 0, false, false
	}
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if c == "" {
			return 0, false, false
		}
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if c == "" {
			return 0, false, false
		}
		for _, r := range c {
			if r != '-' {
				return 0, false, false
			}
		}
	}
	return len(cells), hasLead && hasTrail, true
}

func isGFMTableRowLine(s string) bool {
	s = strings.TrimSpace(litRowAnchorRe.ReplaceAllString(s, ""))
	if s == "" || !hasUnescapedPipe(s) {
		return false
	}
	if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") || strings.HasPrefix(s, "<!--") || strings.HasPrefix(s, "#") {
		return false
	}
	cells, _, _ := splitGFMRowCells(s)
	return len(cells) >= 1
}

func parseGFMTableBlock(s string) (lines []string, sepCols int, outerPipes bool, bqPrefix string, ok bool) {
	lines, sepCols, outerPipes, bqPrefix, _, ok = parseGFMTableBlockWithList(s)
	return lines, sepCols, outerPipes, bqPrefix, ok
}

func parseGFMTableBlockWithList(s string) (lines []string, sepCols int, outerPipes bool, bqPrefix string, listMarker string, ok bool) {
	norm := strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if norm == "" {
		return nil, 0, false, "", "", false
	}
	rawLines := strings.Split(norm, "\n")
	if len(rawLines) < 2 {
		return nil, 0, false, "", "", false
	}
	bq, stripped, uniform := stripCommonBQPrefix(rawLines)
	if !uniform {
		return nil, 0, false, "", "", false
	}
	stripped, marker, contIndent := stripTableListContext(stripped)
	cols, pipes, sepOK := parseGFMTableSepLine(stripped[1])
	if !sepOK || !isGFMTableRowLine(stripped[0]) {
		return nil, 0, false, "", "", false
	}
	for _, ln := range stripped[2:] {
		if !isGFMTableRowLine(ln) {
			return nil, 0, false, "", "", false
		}
	}
	return stripped, cols, pipes, bq + contIndent, marker, true
}

func isGFMPipeTableBlock(s string) bool {
	_, _, _, _, ok := parseGFMTableBlock(s)
	return ok
}

func splitTableAndMeta(block string) (tblLines []string, sepCols int, outerPipes bool, bqPrefix string, listMarker string, metaComment string, ok bool) {
	norm := strings.TrimSpace(strings.ReplaceAll(block, "\r\n", "\n"))
	rawLines := strings.Split(norm, "\n")
	// Check if last non-empty line is a <!-- lit-table: ... --> comment (with matching blockquote prefix).
	end := len(rawLines)
	for end > 0 && strings.TrimSpace(rawLines[end-1]) == "" {
		end--
	}
	if end >= 3 && litTableMetaOnlyRe.MatchString(rawLines[end-1]) {
		metaBQ, metaInner := stripSingleLineBQPrefix(rawLines[end-1])
		// Trim blank or empty-blockquote lines between table and metadata comment.
		tblEnd := end - 1
		for tblEnd > 0 {
			bqi, resti := stripSingleLineBQPrefix(rawLines[tblEnd-1])
			if strings.TrimSpace(resti) == "" && (bqi == "" || bqi == metaBQ) {
				tblEnd--
				continue
			}
			break
		}
		if tblEnd >= 2 {
			tblPart := strings.Join(rawLines[:tblEnd], "\n")
			if ls, cols, pipes, bq, marker, parsedOK := parseGFMTableBlockWithList(tblPart); parsedOK && strings.TrimSpace(strings.TrimRight(bq, " \t")) == strings.TrimSpace(metaBQ) {
				return ls, cols, pipes, bq, marker, strings.TrimSpace(metaInner), true
			}
		}
	}
	ls, cols, pipes, bq, marker, parsedOK := parseGFMTableBlockWithList(norm)
	if !parsedOK {
		return nil, 0, false, "", "", "", false
	}
	return ls, cols, pipes, bq, marker, "", true
}

func makeSyntheticTableHeader(cols int, outerPipes bool) (string, string) {
	hdrCells := make([]string, cols)
	sepCells := make([]string, cols)
	for i := 0; i < cols; i++ {
		hdrCells[i] = fmt.Sprintf("C%d", i+1)
		sepCells[i] = "---"
	}
	if outerPipes {
		return "| " + strings.Join(hdrCells, " | ") + " |", "| " + strings.Join(sepCells, " | ") + " |"
	}
	return strings.Join(hdrCells, " | "), strings.Join(sepCells, " | ")
}

func injectRowAnchor(row string, rowIdx int) string {
	tag := fmt.Sprintf("<!-- lit-row:%d -->", rowIdx)
	trimmed := strings.TrimSpace(row)
	if strings.HasPrefix(trimmed, "|") {
		rest := strings.TrimLeft(trimmed[1:], " \t")
		return "| " + tag + " " + rest
	}
	// Outer-pipe-free row: place anchor before the first table delimiter '|' when cell 0 is non-empty
	// so the line does not start with an HTML comment prefix.
	prot := protectedPipeSpans(trimmed)
	for i := 0; i < len(trimmed); i++ {
		if isTablePipeAt(trimmed, i, prot) {
			left := strings.TrimRight(trimmed[:i], " \t")
			if left != "" {
				return left + " " + tag + " " + trimmed[i:]
			}
			break
		}
	}
	return tag + " " + trimmed
}

func extractAndStripRowAnchor(row string) (rowIdx int, clean string, ok bool) {
	m := litRowAnchorRe.FindStringSubmatch(row)
	if m != nil {
		if id, err := strconv.Atoi(m[1]); err == nil && id > 0 {
			rowIdx = id
			ok = true
		}
	}
	clean = stripRowAnchor(row)
	return rowIdx, clean, ok
}

func stripRowAnchor(row string) string {
	if !strings.Contains(row, "lit-row:") {
		return row
	}
	// Remove the anchor token and at most one adjacent separator space directly,
	// leaving unrelated cells and math pipes untouched.
	out := row
	for {
		loc := litRowAnchorRe.FindStringIndex(out)
		if loc == nil {
			break
		}
		left, right := out[:loc[0]], out[loc[1]:]
		switch {
		case strings.HasSuffix(left, " ") && strings.HasPrefix(right, " "):
			out = left + right[1:]
		case strings.TrimSpace(left) == "" && strings.HasPrefix(right, " "):
			out = left + right[1:]
		case strings.TrimSpace(right) == "" && strings.HasSuffix(left, " "):
			out = left[:len(left)-1] + right
		default:
			out = left + right
		}
	}
	return strings.TrimSpace(out)
}

func prefixBlockLines(bqPrefix, text string) string {
	if bqPrefix == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			lines[i] = strings.TrimRight(bqPrefix, " ")
		} else {
			lines[i] = bqPrefix + ln
		}
	}
	return strings.Join(lines, "\n")
}

// splitLongTableBlock 将超长 GFM 表格按行拆为多个带 <!-- lit-table-part --> 标记的分片：
// 每条数据行注入 1-based <!-- lit-row:N --> 锚点以保行序，首片保留真实表头（head=1），
// 后续分片使用合成占位表头（head=0），上限 256 片，原 <!-- lit-table --> 元数据挂在末片尾部。
func splitLongTableBlock(block string, maxChars int, tableSeq *int) ([]string, bool) {
	tblLines, sepCols, outerPipes, bqPrefix, listMarker, metaComment, ok := splitTableAndMeta(block)
	if !ok {
		return nil, false
	}
	bodyLines := tblLines[2:]
	if len(bodyLines) <= 1 {
		// 仅 0 或 1 行表体（即使单行超限）整表保留，绝不拆碎单行或死循环。
		return []string{block}, true
	}
	synH, synS := makeSyntheticTableHeader(sepCols, outerPipes)
	synHdr := synH + "\n" + synS

	anchoredRows := make([]string, len(bodyLines))
	for i, r := range bodyLines {
		anchoredRows[i] = injectRowAnchor(r, i+1)
	}

	bqPerLine := runeLen(bqPrefix)
	realHdrLen := runeLen(tblLines[0]) + runeLen(tblLines[1]) + 1 + 2*bqPerLine
	synHdrLen := runeLen(synH) + runeLen(synS) + 1 + 2*bqPerLine
	metaExtra := 0
	if metaComment != "" {
		metaExtra = 2 + bqPerLine + runeLen(metaComment)
	}
	const partReserve = 72
	var groups [][]string
	for i := 0; i < len(anchoredRows); {
		useHdrLen := synHdrLen
		if len(groups) == 0 {
			useHdrLen = realHdrLen
		}
		curLen := useHdrLen + 1 + bqPerLine + runeLen(anchoredRows[i]) + partReserve
		j := i + 1
		for j < len(anchoredRows) {
			add := 1 + bqPerLine + runeLen(anchoredRows[j])
			extra := 0
			if j == len(anchoredRows)-1 {
				extra = metaExtra
			}
			if curLen+add+extra > maxChars {
				break
			}
			curLen += add
			j++
		}
		groups = append(groups, anchoredRows[i:j])
		i = j
	}
	if len(groups) <= 1 {
		return []string{block}, true
	}
	const maxSplitParts = 256
	if len(groups) > maxSplitParts {
		// Merge overflow groups evenly while keeping chunk 1 (head=1) intact.
		merged := make([][]string, 0, maxSplitParts)
		merged = append(merged, groups[0])
		rem := groups[1:]
		slots := maxSplitParts - 1
		per := (len(rem) + slots - 1) / slots
		for start := 0; start < len(rem); start += per {
			end := start + per
			if end > len(rem) {
				end = len(rem)
			}
			var combined []string
			for _, g := range rem[start:end] {
				combined = append(combined, g...)
			}
			merged = append(merged, combined)
		}
		groups = merged
	}
	*tableSeq++
	id := fmt.Sprintf("T%d", *tableSeq)
	total := len(groups)
	parts := make([]string, total)
	firstLinePrefix := bqPrefix
	if listMarker != "" {
		if len(bqPrefix) >= len(listMarker) {
			firstLinePrefix = bqPrefix[:len(bqPrefix)-len(listMarker)] + listMarker
		} else {
			firstLinePrefix = listMarker
		}
	}
	for k, g := range groups {
		var sb strings.Builder
		headFlag := 0
		if k == 0 {
			headFlag = 1
			sb.WriteString(firstLinePrefix)
			sb.WriteString(tblLines[0])
			sb.WriteByte('\n')
			sb.WriteString(bqPrefix)
			sb.WriteString(tblLines[1])
		} else {
			sb.WriteString(prefixBlockLines(bqPrefix, synHdr))
		}
		for _, r := range g {
			sb.WriteByte('\n')
			sb.WriteString(bqPrefix)
			sb.WriteString(r)
		}
		fmt.Fprintf(&sb, "\n\n<!-- lit-table-part: id=%s seq=%d/%d head=%d -->", id, k+1, total, headFlag)
		if metaComment != "" && k == total-1 {
			sb.WriteString("\n\n")
			sb.WriteString(bqPrefix)
			sb.WriteString(metaComment)
		}
		parts[k] = sb.String()
	}
	return parts, true
}

type tablePartInfo struct {
	hdr           string
	sep           string
	bodyRows      []string
	metaComment   string
	bqPrefix      string
	listMarker    string
	id            string
	seq           int
	total         int
	hasRealHeader bool
}

func parseTablePartChunk(chunk string) (tablePartInfo, bool) {
	norm := strings.ReplaceAll(chunk, "\r\n", "\n")
	m := litTablePartRe.FindStringSubmatch(norm)
	if m == nil {
		return tablePartInfo{}, false
	}
	seq, err1 := strconv.Atoi(m[2])
	total, err2 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || seq < 1 || total < 2 || seq > total {
		return tablePartInfo{}, false
	}
	hasRealHeader := seq == 1
	if len(m) >= 5 && m[4] != "" {
		hasRealHeader = m[4] == "1"
	}
	body := litTablePartRe.ReplaceAllString(norm, "")
	var metaComment string
	if mm := litTableMetaAnyRe.FindString(body); mm != "" {
		_, metaInner := stripSingleLineBQPrefix(mm)
		metaComment = strings.TrimSpace(metaInner)
		body = litTableMetaAnyRe.ReplaceAllString(body, "")
	}
	var nonEmptyRaw []string
	for _, ln := range strings.Split(body, "\n") {
		_, rest := stripSingleLineBQPrefix(ln)
		if strings.TrimSpace(rest) == "" {
			continue
		}
		nonEmptyRaw = append(nonEmptyRaw, ln)
	}
	if len(nonEmptyRaw) < 2 {
		return tablePartInfo{}, false
	}
	bq, stripped, uniform := stripCommonBQPrefix(nonEmptyRaw)
	if !uniform {
		return tablePartInfo{}, false
	}
	stripped, marker, contIndent := stripTableListContext(stripped)
	if contIndent == "" {
		// 续片（head=0）各行可能携带统一列表延续空格缩进，一并归入 bqPrefix。
		lead := len(stripped[0]) - len(strings.TrimLeft(stripped[0], " "))
		if lead > 0 && lead < len(stripped[0]) {
			allPrefixed := true
			indent := stripped[0][:lead]
			for _, ln := range stripped[1:] {
				if !strings.HasPrefix(ln, indent) {
					allPrefixed = false
					break
				}
			}
			if allPrefixed {
				contIndent = indent
				for idx := range stripped {
					stripped[idx] = stripped[idx][lead:]
				}
			}
		}
	}
	if _, _, sepOK := parseGFMTableSepLine(stripped[1]); !sepOK || !isGFMTableRowLine(stripped[0]) {
		return tablePartInfo{}, false
	}
	for _, ln := range stripped[2:] {
		if !isGFMTableRowLine(ln) {
			return tablePartInfo{}, false
		}
	}
	return tablePartInfo{
		hdr:           strings.TrimSpace(stripped[0]),
		sep:           strings.TrimSpace(stripped[1]),
		bodyRows:      stripped[2:],
		metaComment:   metaComment,
		bqPrefix:      bq + contIndent,
		listMarker:    marker,
		id:            m[1],
		seq:           seq,
		total:         total,
		hasRealHeader: hasRealHeader,
	}, true
}

func reconcileSingleRowCells(origRow, transRow string) string {
	origClean := stripRowAnchor(origRow)
	transClean := stripRowAnchor(transRow)
	origCells, origLead, origTrail := splitGFMRowCells(origClean)
	transCells, transLead, transTrail := splitGFMRowCells(transClean)
	if len(origCells) == 0 || len(origCells) != len(transCells) {
		return origClean
	}
	repaired := false
	for i := range origCells {
		if tableCellChanged(origCells[i], transCells[i]) {
			transCells[i] = origCells[i]
			repaired = true
		}
	}
	if !repaired && transLead == origLead && transTrail == origTrail {
		return strings.TrimSpace(transClean)
	}
	return rebuildGFMRow(transCells, origLead, origTrail)
}

func reconcileTablePartRows(origRows, transRows []string) []string {
	if len(origRows) == 0 {
		return nil
	}
	// Map original rows by their frozen lit-row ID if present.
	origIDs := make([]int, len(origRows))
	hasAllOrigIDs := true
	for i, r := range origRows {
		id, _, ok := extractAndStripRowAnchor(r)
		if !ok {
			hasAllOrigIDs = false
			break
		}
		origIDs[i] = id
	}
	if hasAllOrigIDs && len(transRows) == len(origRows) {
		transByID := make(map[int]string, len(transRows))
		dup := false
		for _, r := range transRows {
			id, _, ok := extractAndStripRowAnchor(r)
			if !ok {
				continue
			}
			if _, exists := transByID[id]; exists {
				dup = true
				break
			}
			transByID[id] = r
		}
		if !dup && len(transByID) > 0 {
			out := make([]string, len(origRows))
			for i, id := range origIDs {
				if tr, ok := transByID[id]; ok {
					out[i] = reconcileSingleRowCells(origRows[i], tr)
				} else {
					out[i] = strings.TrimSpace(stripRowAnchor(origRows[i]))
				}
			}
			return out
		}
	}
	out := make([]string, len(origRows))
	for i := range origRows {
		if i < len(transRows) {
			out[i] = reconcileSingleRowCells(origRows[i], transRows[i])
		} else {
			out[i] = strings.TrimSpace(stripRowAnchor(origRows[i]))
		}
	}
	return out
}

func quoteMarkdownBlock(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	quoted := make([]string, len(lines))
	for i, ln := range lines {
		quoted[i] = "> " + ln
	}
	return strings.Join(quoted, "\n")
}

// AssembleTranslatedChunks 将分片翻译结果按原顺序组装回整篇 Markdown：
// 被按行切分的超长表格会重组成单一逻辑表（保留唯一表头、按序合并所有行、仅保留一份 <!-- lit-table --> 元数据），
// 双语模式下在译表与引用原表各自保持完整单表。
func AssembleTranslatedChunks(chunksOrig, chunksTrans []string, isRef []bool, bilingual bool) string {
	n := len(chunksOrig)
	okSet := make([]bool, n)
	for i := 0; i < n; i++ {
		if i < len(isRef) && isRef[i] {
			continue
		}
		if i < len(chunksTrans) && strings.TrimSpace(chunksTrans[i]) != strings.TrimSpace(chunksOrig[i]) {
			okSet[i] = true
		}
	}
	return assembleTranslatedChunks(chunksOrig, chunksTrans, isRef, okSet, bilingual)
}

func assembleTranslatedChunks(chunksOrig, chunksTrans []string, isRef, okSet []bool, bilingual bool) string {
	n := len(chunksOrig)
	parts := make([]string, 0, n)
	for i := 0; i < n; {
		if first, ok := parseTablePartChunk(chunksOrig[i]); ok && first.seq == 1 && i+first.total <= n {
			origParts := make([]tablePartInfo, 0, first.total)
			validGroup := true
			for p := 0; p < first.total; p++ {
				info, pOK := parseTablePartChunk(chunksOrig[i+p])
				if !pOK || info.id != first.id || info.seq != p+1 || info.total != first.total {
					validGroup = false
					break
				}
				origParts = append(origParts, info)
			}
			if validGroup {
				anyTrans := false
				transHdr := first.hdr
				pickedHdr := false
				var origMeta string
				var allOrigBody, allTransBody []string
				for p, op := range origParts {
					for _, r := range op.bodyRows {
						allOrigBody = append(allOrigBody, strings.TrimSpace(stripRowAnchor(r)))
					}
					if op.metaComment != "" && origMeta == "" {
						origMeta = op.metaComment
					}
					idx := i + p
					ref := idx < len(isRef) && isRef[idx]
					ok := idx < len(okSet) && okSet[idx]
					if ok && !ref && idx < len(chunksTrans) {
						if tp, tOK := parseTablePartChunk(chunksTrans[idx]); tOK && tp.id == op.id && tp.seq == op.seq && tp.total == op.total && tp.bqPrefix == op.bqPrefix && len(tp.bodyRows) == len(op.bodyRows) {
							anyTrans = true
							if !pickedHdr && op.hasRealHeader {
								transHdr = reconcileSingleRowCells(op.hdr, tp.hdr)
								pickedHdr = true
							}
							allTransBody = append(allTransBody, reconcileTablePartRows(op.bodyRows, tp.bodyRows)...)
							continue
						}
					}
					for _, r := range op.bodyRows {
						allTransBody = append(allTransBody, strings.TrimSpace(stripRowAnchor(r)))
					}
				}
				buildTable := func(bq, hdr, sep string, rows []string, meta string) string {
					var sb strings.Builder
					firstPfx := bq
					if first.listMarker != "" {
						if len(bq) >= len(first.listMarker) {
							firstPfx = bq[:len(bq)-len(first.listMarker)] + first.listMarker
						} else {
							firstPfx = first.listMarker
						}
					}
					sb.WriteString(firstPfx)
					sb.WriteString(hdr)
					sb.WriteByte('\n')
					sb.WriteString(bq)
					sb.WriteString(sep)
					for _, r := range rows {
						sb.WriteByte('\n')
						sb.WriteString(bq)
						sb.WriteString(r)
					}
					if meta != "" {
						if bq != "" {
							sb.WriteByte('\n')
							sb.WriteString(strings.TrimRight(bq, " "))
							sb.WriteByte('\n')
							sb.WriteString(bq)
						} else {
							sb.WriteString("\n\n")
						}
						sb.WriteString(meta)
					}
					return sb.String()
				}
				transTable := buildTable(first.bqPrefix, transHdr, first.sep, allTransBody, origMeta)
				if bilingual && anyTrans {
					origTable := buildTable(first.bqPrefix, first.hdr, first.sep, allOrigBody, origMeta)
					parts = append(parts, markdownmeta.BilingualPair(transTable, quoteMarkdownBlock(origTable)))
				} else {
					parts = append(parts, strings.TrimSpace(transTable))
				}
				i += first.total
				continue
			}
		}

		zh := ""
		if i < len(chunksTrans) {
			zh = chunksTrans[i]
		} else {
			zh = chunksOrig[i]
		}
		// Short and mixed chunks do not carry row anchors. Never accept an
		// unvalidated substitution from a checkpoint or external caller.
		ok := i < len(okSet) && okSet[i]
		if !validRestoredTable(chunksOrig[i], zh) {
			zh = chunksOrig[i]
			ok = false
		}
		ref := i < len(isRef) && isRef[i]
		if bilingual && !ref && ok {
			parts = append(parts, markdownmeta.BilingualPair(strings.TrimSpace(zh), quoteMarkdownBlock(chunksOrig[i])))
		} else {
			parts = append(parts, strings.TrimSpace(zh))
		}
		i++
	}
	return strings.Join(parts, "\n\n")
}
