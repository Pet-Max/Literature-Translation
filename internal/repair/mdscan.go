package repair

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"literature-translation/internal/markdownmeta"
)

// SpanKind is a syntactic region, independent of translation or output format.
type SpanKind uint8

const (
	CodeSpan SpanKind = iota
	DisplayMath
	InlineMath
	ScriptSpan
	ReferenceSpan
)

// MDSpan is a half-open byte range in the original (not reflowed) input.
type MDSpan struct {
	Start, End int
	Kind       SpanKind
}

type mdSpanDetail struct {
	MDSpan
	indented bool
}

// MarkdownSpans and FreezeMarkdown use the same code, currency and TeX boundaries.
func MarkdownSpans(md string) []MDSpan {
	offset := 0
	if strings.HasPrefix(md, utf8BOM) {
		md = md[len(utf8BOM):]
		offset = len(utf8BOM)
	}
	var spans []MDSpan
	identity := func(s string) string { return s }
	freezeMarkdownOpts(md, identity, identity, map[string]string{}, true, nil, func(a, b int, k SpanKind, _ bool) {
		spans = append(spans, MDSpan{a + offset, b + offset, k})
	})
	return spans
}

func markdownSpansDetail(md string, allowIndented bool, suppressIndented [][2]int) []mdSpanDetail {
	offset := 0
	if strings.HasPrefix(md, utf8BOM) {
		md = md[len(utf8BOM):]
		offset = len(utf8BOM)
	}
	var spans []mdSpanDetail
	identity := func(s string) string { return s }
	freezeMarkdownOpts(md, identity, identity, map[string]string{}, allowIndented, suppressIndented, func(a, b int, k SpanKind, indented bool) {
		spans = append(spans, mdSpanDetail{MDSpan{a + offset, b + offset, k}, indented})
	})
	return spans
}

func inByteRanges(pos int, ranges [][2]int) bool {
	for _, r := range ranges {
		if r[0] <= pos && pos < r[1] {
			return true
		}
	}
	return false
}

// FreezeMarkdown 使用统一的语法边界扫描并冻结行内代码、公式、脚本与引用片段。
func FreezeMarkdown(md string, add, freezeSpan func(string) string, pairKeys map[string]string) string {
	prefix := ""
	if strings.HasPrefix(md, utf8BOM) {
		prefix = utf8BOM
		md = md[len(utf8BOM):]
	}
	return prefix + freezeMarkdown(md, add, freezeSpan, pairKeys, nil)
}

// Only simple, complete references are candidates. The exporter still has to
// prove a unique explicit number before substituting any text.
var equationReference = regexp.MustCompile(`^\\(?:eqref|ref)\{[A-Za-z0-9:_.-]{1,128}\}`)

var bareStart = regexp.MustCompile(`^\\begin\{((?:equation|align|alignat|gather|multline|flalign)\*?)\}`)

// Recognise only standalone, balanced math environments, never arbitrary TeX.
func bareMathEnd(md string, start, depth int) int {
	m := bareStart.FindStringSubmatch(md[start:])
	if m == nil {
		return -1
	}
	stack := []string{m[1]}
	for i := start + len(m[0]); i < len(md) && i-start < 256<<10; {
		switch md[i] {
		case '\n':
			i++
			end := len(md)
			if rel := strings.IndexByte(md[i:], '\n'); rel >= 0 {
				end = i + rel
			}
			line := strings.TrimRight(md[i:end], "\r\n")
			q, rest := stripNQuoteMarkers(line, depth)
			trimmedRest := strings.TrimSpace(rest)
			if q != depth || strings.HasPrefix(trimmedRest, "~~~") || strings.HasPrefix(trimmedRest, "```") || isATXHeadingLine(trimmedRest) {
				return -1
			}
			i += len(line) - len(rest)
		case '%':
			j := strings.IndexByte(md[i:], '\n')
			if j < 0 {
				return -1
			}
			i += j
		case '\\':
			if i+1 >= len(md) {
				return -1
			}
			if !isASCIIAlpha(md[i+1]) {
				i += 2
				continue
			}
			name, next, verb := ReadTeXCtrlWord(md, i)
			i = next
			if verb || name != "begin" && name != "end" {
				continue
			}
			if i >= len(md) || md[i] != '{' {
				return -1
			}
			j := strings.IndexByte(md[i:], '}')
			if j <= 1 || j > 40 {
				return -1
			}
			env := md[i+1 : i+j]
			i += j + 1
			if name == "begin" {
				if len(stack) >= 64 || bareStart.MatchString(`\begin{`+env+"}") {
					return -1
				}
				stack = append(stack, env)
				continue
			}
			if stack[len(stack)-1] != env {
				return -1
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				if strings.TrimSpace(md[i:advanceLineEnd(md, i)]) != "" {
					return -1
				}
				return i
			}
		default:
			i++
		}
	}
	return -1
}

// stripNQuoteMarkers 从 ln 行首剥离最多 maxDepth 层（maxDepth < 0 表示全部）Markdown 引用前缀，
// 允许每层 `>` 前带 0–3 个前导空格（符合 CommonMark 引用块语法），返回实际剥离层数与剩余文本。
func stripNQuoteMarkers(ln string, maxDepth int) (stripped int, rest string) {
	i := 0
	for i < len(ln) && (maxDepth < 0 || stripped < maxDepth) {
		sp := 0
		j := i
		for j < len(ln) && ln[j] == ' ' && sp < 3 {
			j++
			sp++
		}
		if j < len(ln) && ln[j] == '>' {
			stripped++
			j++
			if j < len(ln) && (ln[j] == ' ' || ln[j] == '\t') {
				j++
			}
			i = j
			continue
		}
		break
	}
	return stripped, ln[i:]
}

// stripQuotePrefixDepth 仅按开定界符所在引用容器层数 maxDepth 剥离多行公式内部行的引用前缀
// （maxDepth == 0 时不剥离，保护顶层公式行首合法的数学关系符 `>`；maxDepth > 0 时最多剥 maxDepth 层，
// 保留更深层的数学 `>`；允许引用块公式内部出现纯空行）。
func stripQuotePrefixDepth(s string, maxDepth int) string {
	if maxDepth == 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= 1 {
		return s
	}
	hasQuoted := false
	for _, ln := range lines[1:] {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		got, _ := stripNQuoteMarkers(ln, maxDepth)
		if got == 0 || (maxDepth > 0 && got < maxDepth) {
			return s
		}
		hasQuoted = true
	}
	if !hasQuoted {
		return s
	}
	for i, ln := range lines[1:] {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		_, lines[i+1] = stripNQuoteMarkers(ln, maxDepth)
	}
	return strings.Join(lines, "\n")
}

// freezeMarkdown 单趟扫描 Markdown：跳过完整代码区（0–3 空格缩进围栏、引用块围栏、
// 4 空格/Tab 缩进代码块、CommonMark 行内反引号），冻结顶层数学公式（$$…$$、$…$、\[…\]、\(…\) 与独立数学环境）、
// 引用（\ref/\eqref）、上下标（<sup>/<sub>）、<br>、双语标记及无缩进顶层围栏代码块。
// allowIndented 与 suppressIndented 供结构还原阶段在已确认的 HTML 表格及算法块区间内精确豁免缩进代码块。
func freezeMarkdown(md string, add, freezeSpan func(string) string, pairKeys map[string]string, visit func(int, int, SpanKind)) string {
	var wrapped func(int, int, SpanKind, bool)
	if visit != nil {
		wrapped = func(a, b int, k SpanKind, _ bool) {
			visit(a, b, k)
		}
	}
	return freezeMarkdownOpts(md, add, freezeSpan, pairKeys, true, nil, wrapped)
}

func freezeMarkdownOpts(md string, add, freezeSpan func(string) string, pairKeys map[string]string, allowIndented bool, suppressIndented [][2]int, visit func(int, int, SpanKind, bool)) string {
	note := func(a, b int, k SpanKind) {
		if visit != nil && b > a {
			visit(a, b, k, false)
		}
	}
	noteIndented := func(a, b int, k SpanKind) {
		if visit != nil && b > a {
			visit(a, b, k, true)
		}
	}
	var out strings.Builder
	out.Grow(len(md))
	n := len(md)
	i := 0
	afterBlank := true
	var listColStack []int
	curListCol := func() int {
		if len(listColStack) == 0 {
			return 0
		}
		return listColStack[len(listColStack)-1]
	}
	prevQDepth := 0
	inIndentedCode := false

	for i < n {
		// 行首块级判定
		lineEnd := strings.IndexByte(md[i:], '\n')
		nextLine := n
		if lineEnd >= 0 {
			nextLine = i + lineEnd + 1
		}
		line := md[i:nextLine]
		lineNoNL := strings.TrimRight(line, "\r\n")

		// 剥离行首可选引用前缀，检查空行、缩进代码、双语标记与围栏代码
		qDepth, rest := stripNQuoteMarkers(lineNoNL, -1)
		afterQ := len(lineNoNL) - len(rest)
		if qDepth != prevQDepth {
			listColStack = nil
			inIndentedCode = false
			afterBlank = true
			prevQDepth = qDepth
		}
		if strings.TrimSpace(rest) == "" {
			out.WriteString(line)
			i = nextLine
			afterBlank = true
			continue
		}

		indentCols, afterIndent := countLeadingIndent(rest)
		trimmed := rest[afterIndent:]
		listCol := curListCol()

		// 1. 双语范围标记（需处于非缩进代码状态下：既非延续缩进代码，也非相对容器 >=4 缩进）
		if qDepth == 0 && indentCols <= 3 && !inIndentedCode && !(listCol > 0 && indentCols >= listCol+4) {
			if marker := strings.TrimRight(trimmed, " \t"); marker == markdownmeta.BilingualStart || marker == markdownmeta.BilingualEnd {
				key := freezeSpan(marker)
				pairKeys[key] = marker
				out.WriteString("\n\n" + key + "\n\n")
				i = nextLine
				afterBlank = true
				listColStack = nil
				continue
			}
		}

		// 非空行缩进回退到外层列表内容列时逐层弹栈（保留外层列表缩进）
		for len(listColStack) > 0 && indentCols < listColStack[len(listColStack)-1] {
			listColStack = listColStack[:len(listColStack)-1]
		}
		listCol = curListCol()

		// 2. 围栏代码块（允许相对当前容器内容列 0–3 空格缩进及引用块内围栏）
		if indentCols <= listCol+3 {
			if fChar, fLen, ok := parseFenceOpen(trimmed); ok {
				endPos, closed := scanFenceClose(md, nextLine, qDepth, listCol, fChar, fLen)
				block := md[i:endPos]
				note(i, i+len(strings.TrimRight(block, "\r\n")), CodeSpan)
				if closed && qDepth == 0 && listCol == 0 && indentCols == 0 {
					// 无缩进顶层围栏块冻结并在打断段落或接后续段落时补空行，确保占位符独占块级段落
					bodyNoNL := strings.TrimRight(block, "\r\n")
					trail := block[len(bodyNoNL):]
					if !afterBlank && out.Len() > 0 && !strings.HasSuffix(out.String(), "\n\n") {
						if strings.HasSuffix(out.String(), "\n") {
							out.WriteByte('\n')
						} else {
							out.WriteString("\n\n")
						}
					}
					out.WriteString(add(bodyNoNL))
					out.WriteString(trail)
					if endPos < n {
						nl := strings.IndexByte(md[endPos:], '\n')
						nextSeg := md[endPos:]
						if nl >= 0 {
							nextSeg = md[endPos : endPos+nl]
						}
						if strings.TrimSpace(strings.TrimRight(nextSeg, "\r")) != "" && !strings.HasSuffix(trail, "\n\n") && !strings.HasSuffix(trail, "\r\n\r\n") {
							out.WriteByte('\n')
						}
					}
				} else {
					// 缩进/列表/引用块/未闭合围栏原样保留给 goldmark 解析为原生代码块，跳过内部数学扫描
					out.WriteString(block)
				}
				i = endPos
				afterBlank = true
				inIndentedCode = false
				continue
			}
		}

		// 3. 缩进代码块（相对当前容器内容列 >= 4 列，不打断正文段落；列表内 >= listCol+4 按原样保留）
		if allowIndented && !inByteRanges(i, suppressIndented) && indentCols >= listCol+4 && (afterBlank || inIndentedCode) {
			noteIndented(i, i+len(lineNoNL), CodeSpan)
			out.WriteString(line)
			i = nextLine
			afterBlank = false
			inIndentedCode = true
			continue
		}
		inIndentedCode = false
		if !isThematicBreak(trimmed) {
			if newCol, afterContent, startsIndentedCode, ok := listMarkerContentCol(indentCols, trimmed); ok {
				if len(listColStack) == 0 || newCol > listColStack[len(listColStack)-1] {
					listColStack = append(listColStack, newCol)
				} else {
					listColStack[len(listColStack)-1] = newCol
				}
				if startsIndentedCode && allowIndented && !inByteRanges(i, suppressIndented) {
					// 列表标记后紧跟 >=5 列空白：首行即缩进代码块，整行原样保留
					noteIndented(i, i+len(lineNoNL), CodeSpan)
					out.WriteString(line)
					i = nextLine
					afterBlank = false
					inIndentedCode = true
					continue
				}
				if fChar, fLen, isF := parseFenceOpen(strings.TrimLeft(afterContent, " \t")); isF {
					endPos, _ := scanFenceClose(md, nextLine, qDepth, newCol, fChar, fLen)
					note(i, i+len(strings.TrimRight(md[i:endPos], "\r\n")), CodeSpan)
					out.WriteString(md[i:endPos])
					i = endPos
					afterBlank = true
					inIndentedCode = false
					continue
				}
			}
		}
		afterBlank = false

		// 4. 普通行（含引用块内正文、标题、列表、表格行）：行内扫描；遇多行公式/跨行反引号可越过 nextLine
		out.WriteString(line[:afterQ])
		pos := i + afterQ
		for pos < nextLine {
			c := md[pos]
			// 4a. 反斜杠转义与顶层 \[…\] / \(…\)（空 \[\] / \(\) 按空公式统一丢弃，与 $\(\)$ 一致）
			if c == '\\' && pos+1 < n {
				nx := md[pos+1]
				if nx == 'r' || nx == 'e' {
					if ref := equationReference.FindString(md[pos:]); ref != "" {
						note(pos, pos+len(ref), ReferenceSpan)
						out.WriteString(freezeSpan(ref))
						pos += len(ref)
						continue
					}
				}
				if nx == 'b' && pos == i+afterQ+afterIndent && strings.HasPrefix(md[pos:], `\begin{`) {
					if end := bareMathEnd(md, pos, qDepth); end > pos {
						note(pos, end, DisplayMath)
						out.WriteString(add(stripQuotePrefixDepth(md[pos:end], qDepth)))
						pos = end
						if pos > nextLine {
							nextLine = advanceLineEnd(md, pos)
						}
						continue
					}
				}
				if nx == '[' {
					if end := scanMathCloseInMD(md, pos+2, `\]`, true); end >= pos+2 {
						if end > pos+2 {
							note(pos, end+2, DisplayMath)
							out.WriteString(add(stripQuotePrefixDepth(md[pos:end+2], qDepth)))
						}
						pos = end + 2
						if pos > nextLine {
							nextLine = advanceLineEnd(md, pos)
						}
						continue
					}
				} else if nx == '(' {
					if end := scanMathCloseInMD(md, pos+2, `\)`, false); end >= pos+2 {
						if end > pos+2 {
							note(pos, end+2, InlineMath)
							out.WriteString(add(stripQuotePrefixDepth(md[pos:end+2], qDepth)))
						}
						pos = end + 2
						if pos > nextLine {
							nextLine = advanceLineEnd(md, pos)
						}
						continue
					}
				}
				// 其他转义（\\、\$、\` 等）整体原样消费，保证奇偶反斜杠精确
				_, sz := utf8.DecodeRuneInString(md[pos+1:])
				out.WriteString(md[pos : pos+1+sz])
				pos += 1 + sz
				if pos > nextLine {
					nextLine = advanceLineEnd(md, pos)
				}
				continue
			}

			// 4b. CommonMark 行内反引号代码段（精确匹配等长反引号串，止于空行与任何块级中断，原样跳过不冻结）
			if c == '`' {
				k := 0
				for pos+k < n && md[pos+k] == '`' {
					k++
				}
				if closePos := scanCodeSpanClose(md, pos+k, k, qDepth); closePos >= 0 {
					note(pos, closePos, CodeSpan)
					out.WriteString(md[pos:closePos])
					pos = closePos
					if pos > nextLine {
						nextLine = advanceLineEnd(md, pos)
					}
					continue
				}
				out.WriteString(md[pos : pos+k])
				pos += k
				continue
			}

			// 4c. 美元公式：$$…$$ 与 $…$
			if c == '$' {
				if pos+1 < n && md[pos+1] == '$' {
					if end := scanMathCloseInMD(md, pos+2, "$$", true); end > pos+2 {
						note(pos, end+2, DisplayMath)
						out.WriteString(add(stripQuotePrefixDepth(md[pos:end+2], qDepth)))
						pos = end + 2
						if pos > nextLine {
							nextLine = advanceLineEnd(md, pos)
						}
						continue
					}
					out.WriteString("$$")
					pos += 2
					continue
				}
				if end := scanMathCloseInMD(md, pos+1, "$", false); end > pos+1 {
					if isCurrencyPairMD(md, pos, end+1) {
						out.WriteString(md[pos:end])
						pos = end
						continue
					}
					note(pos, end+1, InlineMath)
					out.WriteString(add(md[pos : end+1]))
					pos = end + 1
					continue
				}
				out.WriteByte('$')
				pos++
				continue
			}

			// 4d. CommonMark 自动链接与白名单行内上下标 <sup>…</sup> / <sub>…</sub>
			if c == '<' {
				if strings.HasPrefix(md[pos:], "<br>") {
					note(pos, pos+4, ScriptSpan)
					out.WriteString(freezeSpan("<br>"))
					pos += 4
					continue
				}
				if alLen := scanAutoLinkLen(md[pos:nextLine]); alLen > 0 {
					out.WriteString(md[pos : pos+alLen])
					pos += alLen
					continue
				}
				if strings.HasPrefix(md[pos:], "<sup>") || strings.HasPrefix(md[pos:], "<sub>") {
					openTag := md[pos : pos+5]
					closeTag := "</sup>"
					if openTag == "<sub>" {
						closeTag = "</sub>"
					}
					lineTail := md[pos+5 : nextLine]
					lineTailNoNL := strings.TrimRight(lineTail, "\r\n")
					if rel := findBalancedTagClose(lineTailNoNL, openTag, closeTag); rel >= 0 {
						note(pos, pos+5+rel+len(closeTag), ScriptSpan)
						inner := lineTailNoNL[:rel]
						frozenInner := freezeInlineSupSubAndMath(inner, add, freezeSpan)
						out.WriteString(freezeSpan(openTag + frozenInner + closeTag))
						pos += 5 + rel + len(closeTag)
						continue
					}
				}
			}

			out.WriteByte(c)
			pos++
		}
		i = pos
	}
	return out.String()
}

func advanceLineEnd(md string, pos int) int {
	if pos >= len(md) {
		return len(md)
	}
	if pos > 0 && md[pos-1] == '\n' {
		return pos
	}
	if rel := strings.IndexByte(md[pos:], '\n'); rel >= 0 {
		return pos + rel + 1
	}
	return len(md)
}

func isATXHeadingLine(trimmed string) bool {
	n := 0
	for n < len(trimmed) && n < 6 && trimmed[n] == '#' {
		n++
	}
	return n >= 1 && (n == len(trimmed) || trimmed[n] == ' ' || trimmed[n] == '\t')
}

func countLeadingIndent(s string) (cols, offset int) {
	return countIndentFromCol(s, 0)
}

func countIndentFromCol(s string, startCol int) (addedCols, offset int) {
	col := startCol
	for offset < len(s) {
		if s[offset] == ' ' {
			col++
			offset++
		} else if s[offset] == '\t' {
			col += 4 - (col % 4)
			offset++
		} else {
			break
		}
	}
	return col - startCol, offset
}

func parseFenceOpen(trimmed string) (ch byte, length int, ok bool) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, false
	}
	ch = trimmed[0]
	for length < len(trimmed) && trimmed[length] == ch {
		length++
	}
	if length < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(trimmed[length:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, length, true
}

// scanFenceClose 严格按 opener 所在引用容器层数 qDepth 与列表内容列 listContentCol 查找闭合围栏：
// qd < qDepth 表示已退出外层引用块（围栏未闭合）；qd > qDepth（如顶层围栏内出现 `> ~~~`）属代码内容而非闭合围栏。
func scanFenceClose(md string, start, qDepth, listContentCol int, fChar byte, fLen int) (endPos int, closed bool) {
	i := start
	for i < len(md) {
		rel := strings.IndexByte(md[i:], '\n')
		next := len(md)
		if rel >= 0 {
			next = i + rel + 1
		}
		lineNoNL := strings.TrimRight(md[i:next], "\r\n")
		qd, rest := stripNQuoteMarkers(lineNoNL, -1)
		if qd < qDepth {
			return i, false
		}
		if qd > qDepth {
			i = next
			continue
		}
		cols, ai := countLeadingIndent(rest)
		if listContentCol > 0 && strings.TrimSpace(rest) != "" && cols < listContentCol {
			return i, false
		}
		if cols <= listContentCol+3 {
			tr := rest[ai:]
			cnt := 0
			for cnt < len(tr) && tr[cnt] == fChar {
				cnt++
			}
			if cnt >= fLen && strings.Trim(tr[cnt:], " \t") == "" {
				return next, true
			}
		}
		i = next
	}
	return len(md), false
}

// listMarkerContentCol 解析列表项标记并返回其 CommonMark 内容起始列与标记后剩余文本；
// 若标记后紧跟 >=5 列空白且有内容，startsIndentedCode 为真。
func listMarkerContentCol(indentCols int, trimmed string) (contentCol int, after string, startsIndentedCode, ok bool) {
	markerLen := 0
	if len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && (trimmed[1] == ' ' || trimmed[1] == '\t') {
		markerLen = 1
	} else {
		j := 0
		for j < len(trimmed) && j < 9 && trimmed[j] >= '0' && trimmed[j] <= '9' {
			j++
		}
		if j > 0 && j+1 < len(trimmed) && (trimmed[j] == '.' || trimmed[j] == ')') && (trimmed[j+1] == ' ' || trimmed[j+1] == '\t') {
			markerLen = j + 1
		}
	}
	if markerLen == 0 {
		return 0, "", false, false
	}
	after = trimmed[markerLen:]
	spCols, spOff := countIndentFromCol(after, indentCols+markerLen)
	if spOff == len(after) {
		return indentCols + markerLen + 1, "", false, true
	}
	if spCols >= 5 {
		return indentCols + markerLen + 1, after[spOff:], true, true
	}
	return indentCols + markerLen + spCols, after[spOff:], false, true
}

// isThematicBreak 判断 trimmed 是否为 CommonMark 主题分隔线（避免 `* * *` 误判为列表项）。
func isThematicBreak(trimmed string) bool {
	if len(trimmed) < 3 || (trimmed[0] != '-' && trimmed[0] != '*' && trimmed[0] != '_') {
		return false
	}
	ch := trimmed[0]
	cnt := 0
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == ch {
			cnt++
		} else if trimmed[i] != ' ' && trimmed[i] != '\t' {
			return false
		}
	}
	return cnt >= 3
}

// scanAutoLinkLen 若 s 开头为 CommonMark 自动链接（<scheme:...> 或 <user@host>），返回闭合 '>' 之后的长度。
func scanAutoLinkLen(s string) int {
	if len(s) < 5 || s[0] != '<' {
		return 0
	}
	end := -1
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == '>' {
			end = i + 1
			break
		}
		if c == '<' || c <= ' ' || c == 0x7f {
			return 0
		}
	}
	if end <= 0 {
		return 0
	}
	inner := s[1 : end-1]
	if colon := strings.IndexByte(inner, ':'); colon >= 2 && colon <= 32 {
		if isASCIIAlpha(inner[0]) {
			validScheme := true
			for k := 1; k < colon; k++ {
				b := inner[k]
				if !isASCIIAlpha(b) && (b < '0' || b > '9') && b != '+' && b != '.' && b != '-' {
					validScheme = false
					break
				}
			}
			if validScheme {
				return end
			}
		}
	}
	if at := strings.IndexByte(inner, '@'); at > 0 && at+1 < len(inner) && !strings.ContainsRune(inner, ' ') {
		return end
	}
	return 0
}

func isParagraphInterruptingBlock(trimmed string) bool {
	if trimmed == "" {
		return true
	}
	// ATX 标题：1–6 个 # 后接空白或行尾
	if trimmed[0] == '#' {
		k := 0
		for k < len(trimmed) && trimmed[k] == '#' && k <= 6 {
			k++
		}
		if k >= 1 && k <= 6 && (k == len(trimmed) || trimmed[k] == ' ' || trimmed[k] == '\t') {
			return true
		}
	}
	// 围栏代码开启
	if _, _, ok := parseFenceOpen(trimmed); ok {
		return true
	}
	if isThematicBreak(trimmed) {
		return true
	}
	// Setext 标题下划线（全 = 或全 -，尾部允许空白）
	if trimmed[0] == '=' || trimmed[0] == '-' {
		ch := trimmed[0]
		j := 0
		for j < len(trimmed) && trimmed[j] == ch {
			j++
		}
		if j > 0 && strings.Trim(trimmed[j:], " \t") == "" {
			return true
		}
	}
	// 非空列表项（无序或 1./1) 有序列表可中断段落）
	if len(trimmed) >= 3 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && (trimmed[1] == ' ' || trimmed[1] == '\t') && strings.TrimSpace(trimmed[2:]) != "" {
		return true
	}
	if len(trimmed) >= 4 && trimmed[0] == '1' && (trimmed[1] == '.' || trimmed[1] == ')') && (trimmed[2] == ' ' || trimmed[2] == '\t') && strings.TrimSpace(trimmed[3:]) != "" {
		return true
	}
	// HTML 注释块
	if strings.HasPrefix(trimmed, "<!--") {
		return true
	}
	return false
}

// scanCodeSpanClose 按 CommonMark 规则查找恰好 k 个反引号的闭合串（止于空行与真实块/段落边界），返回闭合串之后下标。
func scanCodeSpanClose(md string, start, k, openerQDepth int) int {
	for i := start; i < len(md); {
		if md[i] == '\n' {
			j := i + 1
			rel := strings.IndexByte(md[j:], '\n')
			lnEnd := len(md)
			if rel >= 0 {
				lnEnd = j + rel
			}
			ln := strings.TrimRight(md[j:lnEnd], "\r")
			qd, rest := stripNQuoteMarkers(ln, -1)
			if qd > openerQDepth {
				return -1
			}
			if strings.TrimSpace(rest) == "" {
				return -1
			}
			cols, ai := countLeadingIndent(rest)
			if cols <= 3 && isParagraphInterruptingBlock(rest[ai:]) {
				return -1
			}
			i = j
			continue
		}
		if md[i] == '`' {
			cnt := 0
			for i+cnt < len(md) && md[i+cnt] == '`' {
				cnt++
			}
			if cnt == k {
				return i + cnt
			}
			i += cnt
			continue
		}
		i++
	}
	return -1
}

// findBalancedTagClose 用平衡栈查找 openTag 对应的闭合 closeTag 下标（跳过行内反引号代码段），支持同名嵌套。
func findBalancedTagClose(s, openTag, closeTag string) int {
	depth := 1
	for i := 0; i < len(s); {
		if s[i] == '`' {
			k := 0
			for i+k < len(s) && s[i+k] == '`' {
				k++
			}
			if cp := scanCodeSpanClose(s, i+k, k, 0); cp >= 0 {
				i = cp
				continue
			}
			i += k
			continue
		}
		if strings.HasPrefix(s[i:], openTag) {
			depth++
			i += len(openTag)
			continue
		}
		if strings.HasPrefix(s[i:], closeTag) {
			depth--
			if depth == 0 {
				return i
			}
			i += len(closeTag)
			continue
		}
		i++
	}
	return -1
}

// freezeInlineSupSubAndMath 递归冻结 <sup>/<sub> 内部嵌套的公式与同名/异名上下标（保持反引号代码段原样）。
func freezeInlineSupSubAndMath(s string, add, freezeSpan func(string) string) string {
	if !strings.ContainsAny(s, `$\<`) {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '`' {
			k := 0
			for i+k < len(s) && s[i+k] == '`' {
				k++
			}
			if cp := scanCodeSpanClose(s, i+k, k, 0); cp >= 0 {
				out.WriteString(s[i:cp])
				i = cp
				continue
			}
			out.WriteString(s[i : i+k])
			i += k
			continue
		}
		if s[i] == '<' && (strings.HasPrefix(s[i:], "<sup>") || strings.HasPrefix(s[i:], "<sub>")) {
			openTag := s[i : i+5]
			closeTag := "</sup>"
			if openTag == "<sub>" {
				closeTag = "</sub>"
			}
			if rel := findBalancedTagClose(s[i+5:], openTag, closeTag); rel >= 0 {
				inner := freezeInlineSupSubAndMath(s[i+5:i+5+rel], add, freezeSpan)
				out.WriteString(freezeSpan(openTag + inner + closeTag))
				i += 5 + rel + len(closeTag)
				continue
			}
		}
		if s[i] == '\\' && i+1 < len(s) {
			if ref := equationReference.FindString(s[i:]); ref != "" {
				out.WriteString(freezeSpan(ref))
				i += len(ref)
				continue
			}
			if s[i+1] == '(' {
				if end := scanMathCloseInMD(s, i+2, `\)`, false); end >= i+2 {
					if end > i+2 {
						out.WriteString(add(s[i : end+2]))
					}
					i = end + 2
					continue
				}
			}
			_, sz := utf8.DecodeRuneInString(s[i+1:])
			out.WriteString(s[i : i+1+sz])
			i += 1 + sz
			continue
		}
		if s[i] == '$' {
			if i+1 < len(s) && s[i+1] == '$' {
				out.WriteString("$$")
				i += 2
				continue
			}
			if end := scanMathCloseInMD(s, i+1, "$", false); end > i+1 && !isCurrencyPairMD(s, i, end+1) {
				out.WriteString(add(s[i : end+1]))
				i = end + 1
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

// scanMathCloseInMD 从开定界符后的 start 起查找对应闭定界符起点；未闭合返回 -1。
// 识别反斜杠转义（含 \\ 后紧跟 $）、\verb[*]、% 注释、原样参数及 KaTeX 文本命令内嵌的
// $…$ / \(…\)；display=false 且 closeDelim="$" 时不跨行；\(...\) 不跨空行；多行公式不跨围栏代码。
func scanMathCloseInMD(md string, start int, closeDelim string, display bool) int {
	const (
		pendNone = 0
		pendText = 1
		pendMath = 2
	)
	type braceFrame struct {
		inText   bool
		delimLen int
		skipNext bool // \TextOrMath 文本模式下首个分支结束后跳过第二个数学分支
	}
	type scanDelim struct {
		kind        byte // '$' 或 ')'
		restoreText bool
	}
	var braceStack []braceFrame
	var delimStack []scanDelim
	hasDelim := func(k byte) bool {
		for _, d := range delimStack {
			if d.kind == k {
				return true
			}
		}
		return false
	}

	inText := false
	pending := pendNone
	pendingSkipNext := false
	singleLine := closeDelim == "$"
	validateSkip := func(from, to int) bool {
		if to <= from {
			return true
		}
		if singleLine && strings.ContainsAny(md[from:to], "\r\n") {
			return false
		}
		for p := from; p < to; p++ {
			if md[p] != '\n' {
				continue
			}
			j := p + 1
			lnEnd := len(md)
			if rel := strings.IndexByte(md[j:], '\n'); rel >= 0 {
				lnEnd = j + rel
			}
			ln := strings.TrimRight(md[j:lnEnd], "\r")
			_, rest := stripNQuoteMarkers(ln, -1)
			if !display && strings.TrimSpace(rest) == "" {
				return false
			}
			cols, ai := countLeadingIndent(rest)
			if cols <= 3 {
				if _, _, isFence := parseFenceOpen(rest[ai:]); isFence {
					return false
				}
			}
		}
		return true
	}

	for i := start; i < len(md); {
		c := md[i]
		if c == '\n' {
			if singleLine {
				return -1
			}
			j := i + 1
			rel := strings.IndexByte(md[j:], '\n')
			lnEnd := len(md)
			if rel >= 0 {
				lnEnd = j + rel
			}
			ln := strings.TrimRight(md[j:lnEnd], "\r")
			_, rest := stripNQuoteMarkers(ln, -1)
			aq := len(ln) - len(rest)
			if !display && strings.TrimSpace(rest) == "" {
				// \(...\) 不跨空行（段落边界）
				return -1
			}
			cols, ai := countLeadingIndent(rest)
			if cols <= 3 {
				if _, _, isFence := parseFenceOpen(rest[ai:]); isFence {
					// 未闭合公式不得吞并后续围栏代码块
					return -1
				}
			}
			i = j + aq
			continue
		}
		if c == '\r' {
			if singleLine {
				return -1
			}
			i++
			continue
		}
		if c == ' ' || c == '\t' {
			i++
			continue
		}
		if c == '%' {
			j := i + 1
			for j < len(md) && md[j] != '\n' {
				j++
			}
			if singleLine {
				return -1
			}
			i = j
			continue
		}
		if c == '{' {
			braceStack = append(braceStack, braceFrame{inText: inText, delimLen: len(delimStack), skipNext: pendingSkipNext})
			pendingSkipNext = false
			switch pending {
			case pendText:
				inText = true
			case pendMath:
				inText = false
			}
			pending = pendNone
			i++
			continue
		}
		if c == '}' {
			pending = pendNone
			pendingSkipNext = false
			i++
			if len(braceStack) > 0 {
				top := braceStack[len(braceStack)-1]
				braceStack = braceStack[:len(braceStack)-1]
				inText = top.inText
				if len(delimStack) > top.delimLen {
					delimStack = delimStack[:top.delimLen]
				}
				if top.skipNext {
					skipEnd := SkipTeXSingleArg(md, i)
					if !validateSkip(i, skipEnd) {
						return -1
					}
					i = skipEnd
				}
			}
			continue
		}
		if c == '$' {
			pending = pendNone
			pendingSkipNext = false
			if closeDelim == "$$" && i+1 < len(md) && md[i+1] == '$' && !inText && !hasDelim('$') {
				return i
			}
			if closeDelim == "$" && !inText && !hasDelim('$') {
				return i
			}
			if inText {
				delimStack = append(delimStack, scanDelim{kind: '$', restoreText: true})
				inText = false
			} else if len(delimStack) > 0 && delimStack[len(delimStack)-1].kind == '$' {
				top := delimStack[len(delimStack)-1]
				delimStack = delimStack[:len(delimStack)-1]
				if top.restoreText {
					inText = true
				}
			}
			i++
			continue
		}
		if c == '\\' {
			if i+1 >= len(md) {
				return -1
			}
			nx := md[i+1]
			if !isASCIIAlpha(nx) && nx != '@' {
				pending = pendNone
				if nx == ']' && closeDelim == `\]` && !inText && !hasDelim('$') {
					return i
				}
				if nx == '(' {
					delimStack = append(delimStack, scanDelim{kind: ')', restoreText: inText})
					inText = false
					i += 2
					continue
				}
				if nx == ')' {
					if closeDelim == `\)` && !inText && !hasDelim(')') {
						return i
					}
					if !inText && len(delimStack) > 0 && delimStack[len(delimStack)-1].kind == ')' {
						top := delimStack[len(delimStack)-1]
						delimStack = delimStack[:len(delimStack)-1]
						if top.restoreText {
							inText = true
						}
					}
					i += 2
					continue
				}
				_, sz := utf8.DecodeRuneInString(md[i+1:])
				i += 1 + sz
				continue
			}
			cmdSlash := i
			name, j, isVerb := ReadTeXCtrlWord(md, cmdSlash)
			pending = pendNone
			pendingSkipNext = false
			if isVerb {
				if !validateSkip(cmdSlash, j) {
					return -1
				}
				i = j
				continue
			}
			i = j
			// 共用 TeXCmdSpec：区分 URL（% 字面）、普通原样（% 注释）、文本/hbox、数学及 \TextOrMath 分支
			nextPos, tail, hasTail := SkipTeXPrefixRawArgs(md, name, i)
			if !validateSkip(i, nextPos) {
				return -1
			}
			i = nextPos
			if hasTail {
				switch tail {
				case TeXArgText:
					pending = pendText
				case TeXArgMath:
					pending = pendMath
				case TeXArgBranch:
					if !inText {
						skipEnd := SkipTeXSingleArg(md, i)
						if !validateSkip(i, skipEnd) {
							return -1
						}
						i = skipEnd
						pending = pendMath
					} else {
						k := SkipTeXSpaceAndComments(md, i)
						if !validateSkip(i, k) {
							return -1
						}
						if k < len(md) && md[k] == '{' {
							pending = pendText
							pendingSkipNext = true
						} else {
							skipEnd := SkipTeXSingleArg(md, SkipTeXSingleArg(md, i))
							if !validateSkip(i, skipEnd) {
								return -1
							}
							i = skipEnd
						}
					}
				}
			}
			continue
		}
		pending = pendNone
		pendingSkipNext = false
		_, sz := utf8.DecodeRuneInString(md[i:])
		i += sz
	}
	return -1
}

// isCurrencyPairMD 识别渲染侧误跨行货币符号对（如 "$50 to $100"、"$50 ($x+1$)"、"$50-$100"），
// 翻译和导出使用完全相同的货币与纯数公式边界。
func isCurrencyPairMD(s string, start, end int) bool {
	if end-start < 4 {
		return false
	}
	first := s[start+1]
	if first < '0' || first > '9' {
		return false
	}
	prev, _ := utf8.DecodeLastRuneInString(s[start+1 : end-1])
	trailingSep := prev == ' ' || prev == '\t' || prev == '(' || prev == '[' || prev == '（' || prev == '"' || prev == '“'
	trailingDigit := end < len(s) && s[end] >= '0' && s[end] <= '9'
	if !trailingSep && !trailingDigit {
		return false
	}
	hasSpace := false
	for i := start + 1; i < end-1; i++ {
		switch s[i] {
		case ' ', '\t':
			hasSpace = true
		case '\\':
			// 已转义的货币符号 \$ 属于普通文本货币，不应阻止货币识别；其它反斜杠命令（如 \text, \alpha）仍判为公式。
			if i+1 < end-1 && s[i+1] == '$' {
				i++
				continue
			}
			return false
		case '^', '_', '=', '<', '>', '{', '}', '|', '+', '*', '/':
			return false
		}
	}
	if hasSpace {
		return true
	}
	interior := s[start+1 : end-1]
	if trailingDigit {
		for _, dash := range []string{"-", "–", "—"} {
			if strings.HasSuffix(interior, dash) {
				numPart := strings.TrimSuffix(interior, dash)
				if numPart == "" {
					return false
				}
				for i := 0; i < len(numPart); i++ {
					c := numPart[i]
					if (c < '0' || c > '9') && c != ',' && c != '.' {
						return false
					}
				}
				return true
			}
		}
	}
	return false
}

// Control-character repair removes NULs, so use visible, collision-checked keys here.
func protectScientificSpans(md string) (string, func(string) string) {
	out, _, restore := protectScientificSpansWithMap(md)
	return out, restore
}

func protectScientificSpansWithMap(md string) (string, map[string]string, func(string) string) {
	var out strings.Builder
	kept := make(map[string]string)
	hasLiteral := strings.Contains(md, "⟦:")
	last, n := 0, 0
	for _, s := range MarkdownSpans(md) {
		raw := md[s.Start:s.End]
		if s.Kind == ScriptSpan || simpleDollarMath(raw, s.Kind) {
			continue
		}
		var key string
		for {
			n++
			key = "⟦:" + strconv.Itoa(n) + "⟧"
			if !hasLiteral || !strings.Contains(md, key) {
				break
			}
		}
		out.WriteString(md[last:s.Start])
		kept[key] = raw
		out.WriteString(key)
		last = s.End
	}
	if last == 0 {
		if !strings.Contains(md, "lit-table:") {
			return md, nil, func(s string) string { return s }
		}
	}
	out.WriteString(md[last:])
	protected := out.String()
	// 同步冻结结构还原写入的 <!-- lit-table: ... --> 注释，避免符号/控制码规则改写注释内的元数据。
	if strings.Contains(protected, "lit-table:") {
		protected = litTblRe.ReplaceAllStringFunc(protected, func(raw string) string {
			var key string
			for {
				n++
				key = "⟦:" + strconv.Itoa(n) + "⟧"
				if !hasLiteral || !strings.Contains(md, key) {
					break
				}
			}
			kept[key] = raw
			return key
		})
	}
	return protected, kept, func(s string) string {
		return scienceToken.ReplaceAllStringFunc(s, func(k string) string {
			if v, ok := kept[k]; ok {
				return v
			}
			return k
		})
	}
}

var scienceToken = regexp.MustCompile("⟦:[0-9]+⟧")

// All repair stages take byte ranges from the export scanner. Do not use its
// rendered string here: it may insert paragraph breaks around fenced code.
func mapMarkdownSpans(md string, fn func(string, SpanKind) string) string {
	var b strings.Builder
	last := 0
	for _, s := range MarkdownSpans(md) {
		raw := md[s.Start:s.End]
		if v := fn(raw, s.Kind); v != raw {
			b.WriteString(md[last:s.Start])
			b.WriteString(v)
			last = s.End
		}
	}
	if last == 0 {
		return md
	}
	b.WriteString(md[last:])
	return b.String()
}

func simpleDollarMath(raw string, k SpanKind) bool {
	return len(raw) > 0 && raw[0] == '$' && !strings.Contains(raw, `\$`) &&
		((k == InlineMath && strings.Count(raw, "$") == 2) || (k == DisplayMath && strings.Count(raw, "$") == 4))
}

func protectCode(md string, keep func(string) string) string {
	return mapMarkdownSpans(md, func(raw string, k SpanKind) string {
		if k == CodeSpan || k == ReferenceSpan {
			return keep(raw)
		}
		return raw
	})
}

func inlineDollarRanges(md string) [][2]int {
	var ranges [][2]int
	for _, s := range MarkdownSpans(md) {
		if s.Kind == InlineMath && simpleDollarMath(md[s.Start:s.End], s.Kind) {
			ranges = append(ranges, [2]int{s.Start, s.End})
		}
	}
	return ranges
}
