// algoblock.go — 白名单无损解包 <div class="mineru-algorithm"...>...</div> 算法与例句容器。
//
// 部分解析器会将算法伪代码框与语言学逐词对齐例句包在
// <div class="mineru-algorithm" style="white-space: pre-wrap; font-family:monospace;">...</div> 中。
// goldmark 默认安全配置会将其当作原始 HTML 块静默过滤为 <!-- raw HTML omitted -->，导致正文与内部
// $...$ 公式整块丢失。本文件在 NormalizeStructure 阶段将其无损还原为安全 Markdown 段落：
//   - 绝不使用 `>` 引用块（避免与双语原文块样式与配对边界冲突）；
//   - 数学区（含已冻结进 prot 的公式）内还原 &lt;/&gt;/&amp; 为 </>/&（防止下游 texfix 误剥孤立 &）；
//   - 数学区外将 &lt;/&gt; 转为安全 Markdown 转义 \</\>，避免形成伪 HTML 标签或误开引用块；
//   - 同一无空行段内相邻行以白名单 <br> 保持逐行结构（HTML 与 Typst 均原生支持且 RawHTMLOmitted=0）；
//   - 保护语言学不合语法星号（* / ?* / ??*）及块级打断前缀，避免跨行误配斜体或裂成假标题/假列表；
//   - 遇到嵌套 <div> 或未闭合标签保守不动，满足清洁恒等性与严格幂等性。
package repair

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	algoDivOpenRe      = regexp.MustCompile(`(?i)<div\b[^>]*>`)
	algoDivTagRe       = regexp.MustCompile(`(?i)</?div(?:\s[^>]*|\s*)>`)
	algoClassAttrRe    = regexp.MustCompile(`(?i)\bclass\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	algoLeadingStarRe  = regexp.MustCompile(`^((?:\(\d+\)\s+)?(?:[a-zA-Z]\.\s+)?[?]*)\*(\S)`)
	algoOrderedListRe  = regexp.MustCompile(`^([0-9]{1,9})([.)])([ \t])`)
	algoHashHeadingRe  = regexp.MustCompile(`^(#{1,6})(?:[ \t]|$)`)
	algoBulletListRe   = regexp.MustCompile(`^([-+*])([ \t])`)
	algoThematicRe     = regexp.MustCompile(`^(?:[-*_][ \t]*){3,}$|^=+[ \t]*$`)
	algoFenceRe        = regexp.MustCompile("^(`{3,}|~{3,})")
	algoBlockquoteRe   = regexp.MustCompile(`^>`)
	algoProtSlotRe     = regexp.MustCompile(`\x00S[0-9]+\x00`)
	algoMathEntityRepl = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")
	algoTextEntityRepl = strings.NewReplacer(
		"&lt;", `\<`,
		"&gt;", `\>`,
		"&amp;", "&",
		"&quot;", `"`,
		"&#39;", "'",
		"&apos;", "'",
	)
)

func hasMineruAlgorithmClass(openTag string) bool {
	m := algoClassAttrRe.FindStringSubmatch(openTag)
	if m == nil {
		return false
	}
	cls := m[1]
	if cls == "" {
		cls = m[2]
	}
	if cls == "" {
		cls = m[3]
	}
	for _, tok := range strings.Fields(cls) {
		if strings.EqualFold(tok, "mineru-algorithm") {
			return true
		}
	}
	return false
}

func isSelfClosingDivTag(openTag string) bool {
	if len(openTag) < 2 || openTag[len(openTag)-1] != '>' {
		return false
	}
	return strings.HasSuffix(strings.TrimRight(openTag[:len(openTag)-1], " \t\r\n"), "/")
}

// algoBlockRanges 返回有效顶层 <div class="mineru-algorithm">...</div> 的字节区间，
// 供第二遍 MarkdownSpans 抑制块内缩进代码块判定，防止块内空行后的 4 空格缩进伪代码吞掉内部公式。
func algoBlockRanges(md string, base []mdSpanDetail) [][2]int {
	if !strings.Contains(strings.ToLower(md), "mineru-algorithm") {
		return nil
	}
	nonIndented := make([]mdSpanDetail, 0, len(base))
	for _, sp := range base {
		if !sp.indented {
			nonIndented = append(nonIndented, sp)
		}
	}
	masked := maskSpansForTableScan(md, nonIndented)
	var ranges [][2]int
	pos := 0
	for pos < len(masked) {
		loc := algoDivOpenRe.FindStringIndex(masked[pos:])
		if loc == nil {
			break
		}
		openStart := pos + loc[0]
		openEnd := pos + loc[1]
		openTag := md[openStart:openEnd]
		if isSelfClosingDivTag(openTag) || !hasMineruAlgorithmClass(openTag) {
			pos = openEnd
			continue
		}
		if findContainingSpan(base, openStart) >= 0 {
			pos = openEnd
			continue
		}
		closeStart, closeEnd, ok := findFlatDivClose(masked, openEnd)
		if !ok {
			pos = openEnd
			continue
		}
		// 若候选 </div> 自身位于缩进代码块内（如空行后 >=4 空格缩进的示例 </div>），保守放弃闭合。
		if idx := findContainingSpan(base, closeStart); idx >= 0 && base[idx].indented {
			pos = openEnd
			continue
		}
		if openEnd < closeEnd {
			ranges = append(ranges, [2]int{openEnd, closeEnd})
		}
		pos = closeEnd
	}
	return ranges
}

// unwrapAlgoBlocks 在已保护外部代码块与含 `<` 跨度的文本上解包顶层 <div class="mineru-algorithm">...</div>。
func unwrapAlgoBlocks(text string, st *Stats, prot map[string]string) string {
	if !strings.Contains(strings.ToLower(text), "mineru-algorithm") {
		return text
	}
	var out strings.Builder
	last := 0
	pos := 0
	changed := false

	for pos < len(text) {
		loc := algoDivOpenRe.FindStringIndex(text[pos:])
		if loc == nil {
			break
		}
		openStart := pos + loc[0]
		openEnd := pos + loc[1]
		openTag := text[openStart:openEnd]
		if isSelfClosingDivTag(openTag) || !hasMineruAlgorithmClass(openTag) {
			pos = openEnd
			continue
		}
		closeStart, closeEnd, ok := findFlatDivClose(text, openEnd)
		if !ok {
			pos = openEnd
			continue
		}
		inner := text[openEnd:closeStart]
		rendered := formatAlgoBlockBody(inner, prot)
		out.WriteString(text[last:openStart])
		if rendered != "" {
			if openStart > 0 && !endsWithBlankLine(text[:openStart]) {
				if text[openStart-1] == '\n' {
					out.WriteByte('\n')
				} else {
					out.WriteString("\n\n")
				}
			}
			out.WriteString(rendered)
			if closeEnd < len(text) && !startsWithBlankLine(text[closeEnd:]) {
				if text[closeEnd] == '\n' {
					out.WriteByte('\n')
				} else {
					out.WriteString("\n\n")
				}
			}
		}
		last = closeEnd
		pos = closeEnd
		changed = true
		if st != nil {
			st.AlgoBlocks++
			st.detail("解包 mineru-algorithm 块")
		}
	}
	if !changed {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

// findFlatDivClose 从 openEnd 起查找匹配的 </div>；若块内出现嵌套 <div> 或未闭合则返回 ok=false 保守跳过。
func findFlatDivClose(text string, openEnd int) (closeStart, closeEnd int, ok bool) {
	pos := openEnd
	for pos < len(text) {
		loc := algoDivTagRe.FindStringIndex(text[pos:])
		if loc == nil {
			return 0, 0, false
		}
		s := pos + loc[0]
		e := pos + loc[1]
		tag := text[s:e]
		if strings.HasPrefix(strings.ToLower(tag), "</div") {
			return s, e, true
		}
		// 存在嵌套 <div>：保守退让，避免误截断
		return 0, 0, false
	}
	return 0, 0, false
}

func isProtectedMathValue(raw string) bool {
	return strings.HasPrefix(raw, "$") || strings.HasPrefix(raw, `\(`) || strings.HasPrefix(raw, `\[`) || strings.HasPrefix(raw, `\begin{`)
}

// decodeAlgoEntities 按数学区 / 代码区 / 普通文本区分层还原实体：
//   - prot 中已冻结的数学跨度直接就地还原 &lt;/&gt;/&amp; 为 </>/&；
//   - 未冻结的 $...$ 等数学跨度内部同样还原为 </>/&；
//   - 行内代码/围栏原样保留；
//   - 普通文本中将 &lt;/&gt; 转为安全 Markdown 转义 \</\>，防构成伪 HTML 标签。
func decodeAlgoEntities(body string, prot map[string]string) string {
	if prot != nil && strings.ContainsRune(body, 0) {
		for _, slot := range algoProtSlotRe.FindAllString(body, -1) {
			if raw, ok := prot[slot]; ok && isProtectedMathValue(raw) {
				prot[slot] = algoMathEntityRepl.Replace(raw)
			}
		}
	}
	if !strings.ContainsRune(body, '&') {
		return body
	}
	// 算法框内部仅保护反引号/围栏代码，不将 4 空格缩进伪代码行误判为缩进代码块而跳过实体解码。
	spans := markdownSpansDetail(body, false, nil)
	var b strings.Builder
	b.Grow(len(body))
	last := 0
	for _, sp := range spans {
		if sp.Start < last {
			continue
		}
		if sp.Start > last {
			b.WriteString(algoTextEntityRepl.Replace(body[last:sp.Start]))
		}
		seg := body[sp.Start:sp.End]
		switch sp.Kind {
		case InlineMath, DisplayMath:
			b.WriteString(algoMathEntityRepl.Replace(seg))
		case CodeSpan:
			b.WriteString(seg)
		case ScriptSpan:
			b.WriteString(decodeAlgoScriptSpan(seg, prot))
		default:
			b.WriteString(algoTextEntityRepl.Replace(seg))
		}
		last = sp.End
	}
	if last < len(body) {
		b.WriteString(algoTextEntityRepl.Replace(body[last:]))
	}
	return b.String()
}

func decodeAlgoScriptSpan(seg string, prot map[string]string) string {
	gt := strings.IndexByte(seg, '>')
	lt := strings.LastIndexByte(seg, '<')
	if gt < 0 || lt <= gt {
		return algoTextEntityRepl.Replace(seg)
	}
	return seg[:gt+1] + decodeAlgoEntities(seg[gt+1:lt], prot) + seg[lt:]
}

func isStandaloneBlockSlot(line string, prot map[string]string) bool {
	if prot == nil {
		return false
	}
	trimmed := strings.TrimSpace(line)
	if algoProtSlotRe.FindString(trimmed) != trimmed {
		return false
	}
	raw, ok := prot[trimmed]
	return ok && strings.ContainsRune(raw, '\n')
}

func endsWithBlankLine(s string) bool {
	return strings.HasSuffix(s, "\n\n") || strings.HasSuffix(s, "\r\n\r\n")
}

func startsWithBlankLine(s string) bool {
	return strings.HasPrefix(s, "\n\n") || strings.HasPrefix(s, "\r\n\r\n")
}

func formatAlgoBlockBody(raw string, prot map[string]string) string {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = decodeAlgoEntities(s, prot)

	rawLines := strings.Split(s, "\n")
	// 去掉块首尾纯空行
	for len(rawLines) > 0 && strings.TrimSpace(rawLines[0]) == "" {
		rawLines = rawLines[1:]
	}
	for len(rawLines) > 0 && strings.TrimSpace(rawLines[len(rawLines)-1]) == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	if len(rawLines) == 0 {
		return ""
	}

	// 按空行切分为自然段落组；独立块级冻结槽位（多行 DisplayMath / 围栏代码块）单列成块不拼 <br>；
	// 其余组内相邻非空行用 <br>\n 维持逐行结构。
	var groups [][]string
	var cur []string
	for _, ln := range rawLines {
		trimmed := strings.TrimRight(ln, " \t")
		if strings.TrimSpace(trimmed) == "" {
			if len(cur) > 0 {
				groups = append(groups, cur)
				cur = nil
			}
			continue
		}
		if isStandaloneBlockSlot(trimmed, prot) {
			if len(cur) > 0 {
				groups = append(groups, cur)
				cur = nil
			}
			groups = append(groups, []string{strings.TrimSpace(trimmed)})
			continue
		}
		cur = append(cur, sanitizeAlgoLine(trimmed))
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}

	var out []string
	for _, g := range groups {
		if len(g) == 1 {
			out = append(out, g[0])
			continue
		}
		// 仅当同一段落组内出现多个未转义 `*` 时，对自身含奇数个未转义 `*` 的行转义行首语言学不合语法标记 `*`/`??*`，
		// 既防跨 <br> 误配斜体，又不误伤行内成对斜体（如 *Input:*、*Output:*）。
		if countUnescapedProseStars(g) >= 2 {
			for i := range g {
				if countUnescapedProseStars(g[i:i+1])%2 == 1 {
					g[i] = escapeLeadingLinguisticStar(g[i])
				}
			}
		}
		var pb strings.Builder
		for i, ln := range g {
			if i > 0 {
				pb.WriteString("<br>\n")
			}
			pb.WriteString(ln)
		}
		out = append(out, pb.String())
	}
	return strings.Join(out, "\n\n")
}

// sanitizeAlgoLine 保护块级 Markdown 打断前缀（防意外形成假引用/假标题/假列表/缩进代码块），
// 不改写行内正常文本与公式。
func sanitizeAlgoLine(line string) string {
	// 去除前导 >=4 空格缩进（保留 0-3 空格语义），避免 goldmark 误判为缩进代码块而吞掉 $...$ 公式。
	trimmedLeft := strings.TrimLeft(line, " \t")
	lead := line[:len(line)-len(trimmedLeft)]
	if countLeadingSpacesCols(lead) >= 4 {
		line = trimmedLeft
	}
	// 行首块级打断符安全转义（跳过行首已转义或直接进入公式/占位符的行）
	leadSpace := len(line) - len(strings.TrimLeft(line, " "))
	prefix, rest := line[:leadSpace], line[leadSpace:]
	if rest == "" || strings.HasPrefix(rest, "$") || strings.HasPrefix(rest, `\(`) || strings.HasPrefix(rest, `\[`) || strings.HasPrefix(rest, "\x00S") {
		return line
	}
	if algoBlockquoteRe.MatchString(rest) {
		rest = `\` + rest
	} else if algoFenceRe.MatchString(rest) {
		rest = `\` + rest
	} else if algoThematicRe.MatchString(rest) {
		rest = `\` + rest
	} else if m := algoHashHeadingRe.FindStringSubmatchIndex(rest); m != nil {
		rest = `\` + rest
	} else if m := algoOrderedListRe.FindStringSubmatchIndex(rest); m != nil {
		rest = rest[:m[4]] + `\` + rest[m[4]:m[5]] + rest[m[5]:]
	} else if m := algoBulletListRe.FindStringSubmatchIndex(rest); m != nil {
		rest = `\` + rest
	}
	return prefix + rest
}

func countLeadingSpacesCols(s string) int {
	cols := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\t' {
			cols += 4 - (cols % 4)
		} else {
			cols++
		}
	}
	return cols
}

func countUnescapedProseStars(lines []string) int {
	total := 0
	for _, ln := range lines {
		spans := MarkdownSpans(ln)
		pos := 0
		countSeg := func(seg string) {
			for i := 0; i < len(seg); {
				if seg[i] == '\\' && i+1 < len(seg) {
					_, sz := utf8.DecodeRuneInString(seg[i+1:])
					i += 1 + sz
					continue
				}
				if seg[i] == '*' {
					total++
				}
				i++
			}
		}
		for _, sp := range spans {
			if sp.Start > pos {
				countSeg(ln[pos:sp.Start])
			}
			pos = sp.End
		}
		if pos < len(ln) {
			countSeg(ln[pos:])
		}
	}
	return total
}

func escapeLeadingLinguisticStar(line string) string {
	leadSpace := len(line) - len(strings.TrimLeft(line, " "))
	prefix, rest := line[:leadSpace], line[leadSpace:]
	m := algoLeadingStarRe.FindStringSubmatchIndex(rest)
	if m == nil {
		return line
	}
	// m[2]:m[3] 为前缀（如 "b. ??"），其后紧跟的 '*' 为不合语法星号
	starPos := m[3]
	if starPos > 0 && rest[starPos-1] == '\\' {
		return line
	}
	r, _ := utf8.DecodeRuneInString(rest[starPos+1:])
	if !unicode.IsLetter(r) && r != '(' && r != '[' && r != '$' {
		return line
	}
	return prefix + rest[:starPos] + `\*` + rest[starPos+1:]
}
