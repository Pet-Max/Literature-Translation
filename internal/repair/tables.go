// 结构还原：HTML 表格 → Markdown 管道表格，<eq> → $…$。
package repair

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------- 结构还原

// 表格与 <eq> 标签：MinerU 的 HTML 表格在 goldmark（unsafe 关闭）下会
// 被静默丢弃；转为 Markdown 管道表格 + KaTeX 公式以在渲染管线中保留。
var (
	tableRe  = regexp.MustCompile(`(?s)<table[^>]*>.*?</table>`)
	trRe     = regexp.MustCompile(`(?si)<tr[^>]*>(.*?)</tr>`)
	cellRe   = regexp.MustCompile(`(?si)<t([dh])[^>]*>(.*?)</t[dh]>`)
	stripRe  = regexp.MustCompile(`(?si)</?(?:b|i|u|em|strong|sup|sub|small|center|font)[^>]*>`)
	cellWs   = regexp.MustCompile(`\s+`)
	entityRe = regexp.MustCompile(`&(?:#[0-9]+|#[xX][0-9A-Fa-f]+|[A-Za-z][A-Za-z0-9]*);`)
)

// TeXArgKind 描述内嵌 KaTeX 0.16.22 命令参数的词法/模式种类（由 repair、render 与 typstconv 共用）。
type TeXArgKind uint8

const (
	TeXArgRaw     TeXArgKind = iota // 普通原样参数（颜色/长度/HTML 属性等）：% 仍是 TeX 注释
	TeXArgURL                       // URL 原样参数（仅 \url/\href/\includegraphics 主参）：{...} 内 % 为字面字符
	TeXArgText                      // 文本/hbox 模式参数（内部允许 $…$ / \(…\)）
	TeXArgMath                      // 数学模式参数（如 \boxed）
	TeXArgOptRaw                    // 可选 [...] 原样参数（% 仍是注释）
	TeXArgOptStar                   // 可选 * 修饰（如 \tag*、\hspace*）
	TeXArgBranch                    // \TextOrMath{text}{math}：按当前模式只解析生效分支，另一分支按平衡花括号原样跳过
)

// texCmdArgTable 是内嵌 KaTeX 0.16.22 参数模式的单一事实来源。
var texCmdArgTable = map[string][]TeXArgKind{
	// 文本 / hbox 参数命令
	"text":       {TeXArgText},
	"textrm":     {TeXArgText},
	"textsf":     {TeXArgText},
	"texttt":     {TeXArgText},
	"textnormal": {TeXArgText},
	"textbf":     {TeXArgText},
	"textmd":     {TeXArgText},
	"textit":     {TeXArgText},
	"textup":     {TeXArgText},
	"emph":       {TeXArgText},
	"hbox":       {TeXArgText},
	"fbox":       {TeXArgText},
	"angl":       {TeXArgText},
	"underbar":   {TeXArgText},
	"llap":       {TeXArgText},
	"rlap":       {TeXArgText},
	"clap":       {TeXArgText},
	"tag":        {TeXArgOptStar, TeXArgText},
	// 含前置原样参数的文本命令
	"colorbox":  {TeXArgRaw, TeXArgText},
	"raisebox":  {TeXArgRaw, TeXArgText},
	"fcolorbox": {TeXArgRaw, TeXArgRaw, TeXArgText},
	// 强制数学参数
	"boxed": {TeXArgMath},
	// 模式分支宏：\TextOrMath{text}{math}
	"TextOrMath": {TeXArgBranch},
	// URL 原样参数命令（KaTeX 0.16.22 仅此 3 个 argTypes 含 "url"）
	"url":             {TeXArgURL},
	"href":            {TeXArgURL},
	"includegraphics": {TeXArgOptRaw, TeXArgURL},
	// 普通原样参数命令（% 仍是 TeX 注释，不得当字面字符）
	"htmlId":    {TeXArgRaw},
	"htmlClass": {TeXArgRaw},
	"htmlStyle": {TeXArgRaw},
	"htmlData":  {TeXArgRaw},
	"textcolor": {TeXArgRaw},
	"color":     {TeXArgRaw},
	"rule":      {TeXArgOptRaw, TeXArgRaw, TeXArgRaw},
	"hspace":    {TeXArgOptStar, TeXArgRaw},
}

// TeXCmdSpec 返回命令在 KaTeX 0.16.22 中的前置/模式参数描述；普通命令返回 nil。
func TeXCmdSpec(name string) []TeXArgKind {
	return texCmdArgTable[name]
}

// SkipTeXVerb 若 s[i:] 为合法 \verb[*]<sep>...<sep>，返回闭合分隔符之后的下标；
// 规则与 KaTeX 0.16.22 一致：非星号允许 @ 等任意 BMP 单 UTF-16 码元（拒绝星号、ASCII 字母及非 BMP 字符），
// 星号形式允许 ] 等任意 BMP 单 UTF-16 码元；行尾字符仅在未先遇到闭合分隔符时判定失败。
func SkipTeXVerb(s string, i int) (int, bool) {
	if !strings.HasPrefix(s[i:], `\verb`) {
		return i, false
	}
	j := i + len(`\verb`)
	if j < len(s) && isASCIIAlpha(s[j]) {
		return i, false
	}
	star := false
	if j < len(s) && s[j] == '*' {
		star = true
		j++
	}
	if j >= len(s) {
		return i, false
	}
	sep, sz := utf8.DecodeRuneInString(s[j:])
	if sep > 0xFFFF || (sep == utf8.RuneError && sz == 1) || (sep >= 0xD800 && sep <= 0xDFFF) {
		return i, false
	}
	if !star && (sep == '*' || (sep < 0x80 && isASCIIAlpha(byte(sep)))) {
		return i, false
	}
	for k := j + sz; k < len(s); {
		r, rsz := utf8.DecodeRuneInString(s[k:])
		k += rsz
		if r == sep {
			return k, true
		}
		if r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029' {
			return i, false
		}
	}
	return i, false
}

// ReadTeXCtrlWord 读取 s[slashIdx:] 处的控制词（slashIdx 指向 '\'）。
// 优先识别完整 \verb[*]<sep>...<sep> 并返回 isVerb=true；未闭合的 \verb 只消费 `\verb`，
// 避免把 `\verb@foo` 误扫为控制词 `\verb@foo`。
func ReadTeXCtrlWord(s string, slashIdx int) (name string, next int, isVerb bool) {
	if strings.HasPrefix(s[slashIdx:], `\verb`) && (slashIdx+5 >= len(s) || !isASCIIAlpha(s[slashIdx+5])) {
		if end, ok := SkipTeXVerb(s, slashIdx); ok {
			return "verb", end, true
		}
		return "verb", slashIdx + 5, false
	}
	m := slashIdx + 1
	for m < len(s) && (isASCIIAlpha(s[m]) || s[m] == '@') {
		m++
	}
	return s[slashIdx+1 : m], m, false
}

// SkipTeXSpaceAndComments 跳过 TeX 空白与 % 行注释。
func SkipTeXSpaceAndComments(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '%':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		default:
			return i
		}
	}
	return i
}

// MatchTeXBrace 返回 s 中 open 处 '{' 开头花括号组的结束下标（'}' 之后），不平衡返回 -1。
// 跳过转义控制符号（\{、\}、\\ 等）；urlMode=true 时把 % 当作 URL 字面字符（不跳过行注释），
// urlMode=false 时按标准 TeX 跳过 % 行注释与 \verb[*]。
func MatchTeXBrace(s string, open int, urlMode bool) int {
	if open < 0 || open >= len(s) || s[open] != '{' {
		return -1
	}
	depth := 0
	for j := open; j < len(s); {
		switch s[j] {
		case '\\':
			if j+1 >= len(s) {
				return -1
			}
			if !urlMode && (isASCIIAlpha(s[j+1]) || s[j+1] == '@') {
				name, m, isVerb := ReadTeXCtrlWord(s, j)
				if isVerb {
					j = m
					continue
				}
				if hasURLArg(name) {
					if end, _, _ := SkipTeXPrefixRawArgs(s, name, m); end > m {
						j = end
						continue
					}
				}
				j = m
				continue
			}
			_, sz := utf8.DecodeRuneInString(s[j+1:])
			j += 1 + sz
		case '%':
			if urlMode {
				j++
				continue
			}
			for j < len(s) && s[j] != '\n' {
				j++
			}
		case '{':
			depth++
			j++
		case '}':
			depth--
			if depth == 0 {
				return j + 1
			}
			j++
		default:
			_, sz := utf8.DecodeRuneInString(s[j:])
			j += sz
		}
	}
	return -1
}

// SkipTeXOptBracket 跳过可选 [...] 原样参数（% 仍是注释，忽略转义括号与 \verb）。
func SkipTeXOptBracket(s string, i int) int {
	k := SkipTeXSpaceAndComments(s, i)
	if k >= len(s) || s[k] != '[' {
		return i
	}
	depth := 0
	for j := k + 1; j < len(s); {
		switch s[j] {
		case '\\':
			if j+1 >= len(s) {
				return i
			}
			if isASCIIAlpha(s[j+1]) || s[j+1] == '@' {
				_, m, _ := ReadTeXCtrlWord(s, j)
				j = m
				continue
			}
			_, sz := utf8.DecodeRuneInString(s[j+1:])
			j += 1 + sz
		case '%':
			for j < len(s) && s[j] != '\n' {
				j++
			}
		case '{':
			depth++
			j++
		case '}':
			if depth > 0 {
				depth--
			}
			j++
		case ']':
			if depth == 0 {
				return j + 1
			}
			j++
		default:
			_, sz := utf8.DecodeRuneInString(s[j:])
			j += sz
		}
	}
	return i
}

// SkipTeXRawArg 跳过一个平衡花括号参数（暂不解析无花括号单记号参数）；缺失或未闭合返回原位置。
func SkipTeXRawArg(s string, i int, urlMode bool) int {
	k := SkipTeXSpaceAndComments(s, i)
	if k >= len(s) {
		return i
	}
	if s[k] == '{' {
		if end := MatchTeXBrace(s, k, urlMode); end > k {
			return end
		}
		return i
	}
	return i
}

// SkipTeXSingleArg 跳过 TeX 宏的一个参数（{...} 平衡组、控制序列或单个 UTF-8 字符），用于 \TextOrMath 未生效分支。
func SkipTeXSingleArg(s string, i int) int {
	k := SkipTeXSpaceAndComments(s, i)
	if k >= len(s) {
		return i
	}
	if s[k] == '{' {
		if end := MatchTeXBrace(s, k, false); end > k {
			return end
		}
		return i
	}
	if s[k] == '\\' && k+1 < len(s) {
		if isASCIIAlpha(s[k+1]) || s[k+1] == '@' {
			m := k + 1
			for m < len(s) && (isASCIIAlpha(s[m]) || s[m] == '@') {
				m++
			}
			return m
		}
		_, sz := utf8.DecodeRuneInString(s[k+1:])
		return k + 1 + sz
	}
	_, sz := utf8.DecodeRuneInString(s[k:])
	return k + sz
}

// SkipTeXPrefixRawArgs 按 TeXCmdSpec 跳过命令前置的 opt/star/raw/url 参数，
// 返回跳过后的下标及紧随其后的尾随模式参数（TeXArgText / TeXArgMath / TeXArgBranch，无则返回 TeXArgRaw）。
func SkipTeXPrefixRawArgs(s, name string, afterCmd int) (pos int, tail TeXArgKind, hasTail bool) {
	spec := TeXCmdSpec(name)
	if len(spec) == 0 {
		return afterCmd, TeXArgRaw, false
	}
	p := afterCmd
	for _, k := range spec {
		switch k {
		case TeXArgOptStar:
			t := SkipTeXSpaceAndComments(s, p)
			if t < len(s) && s[t] == '*' {
				p = t + 1
			}
		case TeXArgOptRaw:
			p = SkipTeXOptBracket(s, p)
		case TeXArgRaw:
			next := SkipTeXRawArg(s, p, false)
			if next == p {
				return p, TeXArgRaw, false
			}
			p = next
		case TeXArgURL:
			next := SkipTeXRawArg(s, p, true)
			if next == p {
				return p, TeXArgRaw, false
			}
			p = next
		case TeXArgText, TeXArgMath, TeXArgBranch:
			return p, k, true
		}
	}
	return p, TeXArgRaw, false
}

func hasURLArg(name string) bool {
	for _, k := range TeXCmdSpec(name) {
		if k == TeXArgURL {
			return true
		}
	}
	return false
}

// tablesToMarkdown 把文档内全部 HTML 表格转成 Markdown 管道表格。
// 单元格内 <eq>X</eq> → $X$；rowspan/colspan 按标准网格算法展开
// （跨行/跨列用重复/空单元格近似，保数据可见性）；单元格内竖线转义。
func tablesToMarkdown(md string, st *Stats, prot map[string]string) string {
	return tableRe.ReplaceAllStringFunc(md, func(block string) string {
		grid := expandGrid(block, prot)
		if len(grid) == 0 || len(grid[0]) == 0 {
			return block
		}
		var b strings.Builder
		for r, row := range grid {
			b.WriteString("|")
			for _, c := range row {
				b.WriteString(" " + c + " |")
			}
			b.WriteString("\n")
			if r == 0 {
				b.WriteString("|")
				for range row {
					b.WriteString(" --- |")
				}
				b.WriteString("\n")
			}
		}
		st.Tables++
		st.detail(fmt.Sprintf("HTML 表格 → Markdown 表格（%d 行 × %d 列）", len(grid), len(grid[0])))
		return b.String()
	})
}

// expandGrid 解析表格块为文本网格（处理 rowspan/colspan）。
func expandGrid(block string, prot map[string]string) [][]string {
	type cell struct {
		text             string
		rowspan, colspan int
	}
	var rows [][]cell
	for _, rm := range trRe.FindAllStringSubmatch(block, -1) {
		var cs []cell
		for _, cm := range cellRe.FindAllStringSubmatch(rm[1], -1) {
			rawCell := cm[2]
			if len(prot) > 0 && strings.ContainsRune(rawCell, 0) {
				rawCell = unfreeze(rawCell, prot)
			}
			c := cell{text: cleanCell(rawCell)}
			c.rowspan = attrNum(cm[0], "rowspan")
			c.colspan = attrNum(cm[0], "colspan")
			cs = append(cs, c)
		}
		rows = append(rows, cs)
	}
	if len(rows) == 0 {
		return nil
	}
	nCols := 0
	for _, cs := range rows {
		w := 0
		for _, c := range cs {
			w += c.colspan
		}
		if w > nCols {
			nCols = w
		}
	}
	if nCols == 0 {
		return nil
	}
	grid := [][]string{}
	used := map[[2]int]bool{}
	for r, cs := range rows {
		if r >= len(grid) {
			grid = append(grid, make([]string, nCols))
		}
		c := 0
		for _, cell := range cs {
			for c < nCols && used[[2]int{r, c}] {
				c++
			}
			if c >= nCols {
				break
			}
			for i := 0; i < cell.rowspan; i++ {
				for j := 0; j < cell.colspan; j++ {
					rr, cc := r+i, c+j
					for rr >= len(grid) {
						grid = append(grid, make([]string, nCols))
					}
					if cc < nCols && !used[[2]int{rr, cc}] {
						used[[2]int{rr, cc}] = true
						// 跨行/跨列以重复内容近似，保持表格自含可读
						grid[rr][cc] = cell.text
					}
				}
			}
			c += cell.colspan
		}
	}
	return grid
}

func attrNum(s, name string) int {
	re := regexp.MustCompile(`(?i)` + name + `\s*=\s*["']?(\d+)`)
	m := re.FindStringSubmatch(s)
	if m == nil {
		return 1
	}
	n := 1
	fmt.Sscanf(m[1], "%d", &n)
	if n < 1 {
		return 1
	}
	if n > 64 {
		return 64
	}
	return n
}

// cleanCell 单元格文本化：先保护公式（<eq>、$$…$$、$…$、\[…\]、\(…\)）并单次解码
// HTML 实体与安全剥离 TeX 注释/换行，普通文字再剥内联标签、解码实体并按代码块上下文转义竖线与标签字符；
// 已识别为货币的 `$` 同步转义为 `\$`，防止渲染侧因表格 `\|` 二次冻结成公式。
func cleanCell(s string) string {
	const (
		partPlain uint8 = iota
		partMath
		partCurrDollar
	)
	type part struct {
		kind uint8
		text string
	}
	var parts []part
	var plain strings.Builder
	currencyDollars := map[int]bool{}
	flushPlain := func() {
		if plain.Len() == 0 {
			return
		}
		parts = append(parts, part{kind: partPlain, text: plain.String()})
		plain.Reset()
	}

	for i := 0; i < len(s); {
		if currencyDollars[i] && s[i] == '$' {
			flushPlain()
			parts = append(parts, part{kind: partCurrDollar, text: "$"})
			i++
			continue
		}
		// 1. <eq>...</eq>（不区分大小写）
		if hasFoldPrefix(s[i:], "<eq>") {
			if closeRel := indexFold(s[i+4:], "</eq>"); closeRel >= 0 {
				flushPlain()
				inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+4 : i+4+closeRel]))
				if strings.TrimSpace(inner) != "" {
					parts = append(parts, part{kind: partMath, text: "$" + inner + "$"})
				}
				i += 4 + closeRel + len("</eq>")
				continue
			}
		}
		// 2. $$...$$ 与 $...$
		if s[i] == '$' && countPrevBackslashes(s, i)%2 == 0 {
			if i+1 < len(s) && s[i+1] == '$' {
				if end := scanTeXMathClose(s, i+2, "$$"); end >= 0 {
					flushPlain()
					inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+2 : end]))
					if strings.TrimSpace(inner) != "" {
						parts = append(parts, part{kind: partMath, text: "$$" + inner + "$$"})
					}
					i = end + 2
					continue
				}
			} else if end := scanTeXMathClose(s, i+1, "$"); end >= 0 {
				if isCellCurrency(s, i, end+1) {
					flushPlain()
					parts = append(parts, part{kind: partCurrDollar, text: "$"})
					if end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' {
						currencyDollars[end] = true
					}
					i++
					continue
				}
				flushPlain()
				inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+1 : end]))
				if strings.TrimSpace(inner) != "" {
					parts = append(parts, part{kind: partMath, text: "$" + inner + "$"})
				}
				i = end + 1
				continue
			}
		}
		// 3. \[...\] 与 \(...\)
		if s[i] == '\\' && i+1 < len(s) && countPrevBackslashes(s, i)%2 == 0 {
			if s[i+1] == '[' {
				if end := scanTeXMathClose(s, i+2, `\]`); end >= 0 {
					flushPlain()
					inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+2 : end]))
					if strings.TrimSpace(inner) != "" {
						parts = append(parts, part{kind: partMath, text: `\[` + inner + `\]`})
					}
					i = end + 2
					continue
				}
			} else if s[i+1] == '(' {
				if end := scanTeXMathClose(s, i+2, `\)`); end >= 0 {
					flushPlain()
					inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+2 : end]))
					if strings.TrimSpace(inner) != "" {
						parts = append(parts, part{kind: partMath, text: `\(` + inner + `\)`})
					}
					i = end + 2
					continue
				}
			}
		}
		plain.WriteByte(s[i])
		i++
	}
	flushPlain()

	var out strings.Builder
	prevSpace := true
	var runBuf strings.Builder
	currPos := map[int]bool{}
	flushPlainRun := func() {
		if runBuf.Len() == 0 {
			return
		}
		chunk := escapeCellMarkdownPlain(runBuf.String(), currPos)
		runBuf.Reset()
		clear(currPos)
		if prevSpace {
			chunk = strings.TrimLeft(chunk, " ")
		}
		if chunk == "" {
			return
		}
		out.WriteString(chunk)
		prevSpace = chunk[len(chunk)-1] == ' '
	}
	for _, p := range parts {
		if p.kind == partMath {
			flushPlainRun()
			out.WriteString(p.text)
			prevSpace = false
			continue
		}
		if p.kind == partCurrDollar {
			currPos[runBuf.Len()] = true
			runBuf.WriteByte('$')
			continue
		}
		chunk := stripRe.ReplaceAllString(p.text, "")
		chunk = unescapeHTMLOnce(chunk)
		chunk = cellWs.ReplaceAllString(chunk, " ")
		if chunk != "" {
			runBuf.WriteString(chunk)
		}
	}
	flushPlainRun()
	return strings.TrimRight(out.String(), " ")
}

// escapeCellMarkdownPlain 保护 HTML 表格普通文本经单次实体解码后写回 Markdown 的字面语义：
// - 反引号代码行内片段（``...``）内保留 `<`/`&entity;`/`$` 原样，但对 `|` 补一个前导 `\`（配合 GFM 表格拆格规则）；
// - 代码片段外转义 `|`、`<`、HTML 实体与货币 `$`，并按 `2k+1` / `2k` 保持前置反斜杠的字面数量。
func escapeCellMarkdownPlain(s string, currDollars map[int]bool) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	btCloseEnd := -1
	for i := 0; i < len(s); {
		if i < btCloseEnd {
			if s[i] == '\\' {
				j := i
				for j < btCloseEnd && s[j] == '\\' {
					j++
				}
				if j < btCloseEnd && s[j] == '|' {
					for k := 0; k < (j-i)+1; k++ {
						b.WriteByte('\\')
					}
					b.WriteByte('|')
					i = j + 1
					continue
				}
				b.WriteString(s[i:j])
				i = j
				continue
			}
			if s[i] == '|' {
				b.WriteString(`\|`)
				i++
				continue
			}
			b.WriteByte(s[i])
			i++
			continue
		}
		if s[i] == '`' {
			k := 0
			for i+k < len(s) && s[i+k] == '`' {
				k++
			}
			if btCloseEnd == i {
				btCloseEnd = -1
				b.WriteString(s[i : i+k])
				i += k
				continue
			}
			// 查找 CommonMark 等长闭合反引号串（未闭合的孤立反引号不进入代码跨度）
			closeStart := -1
			for p := i + k; p < len(s); {
				if s[p] == '`' {
					run := 0
					for p+run < len(s) && s[p+run] == '`' {
						run++
					}
					if run == k {
						closeStart = p
						break
					}
					p += run
					continue
				}
				p++
			}
			if closeStart >= 0 {
				btCloseEnd = closeStart
			}
			b.WriteString(s[i : i+k])
			i += k
			continue
		}
		if currDollars[i] && s[i] == '$' {
			b.WriteString(`\$`)
			i++
			continue
		}
		if s[i] == '\\' {
			j := i
			for j < len(s) && s[j] == '\\' {
				j++
			}
			bsLen := j - i
			if j < len(s) && (s[j] == '|' || s[j] == '<') {
				for k := 0; k < 2*bsLen+1; k++ {
					b.WriteByte('\\')
				}
				b.WriteByte(s[j])
				i = j + 1
				continue
			}
			if j < len(s) && s[j] == '&' {
				if loc := entityRe.FindStringIndex(s[j:]); loc != nil && loc[0] == 0 {
					for k := 0; k < 2*bsLen+1; k++ {
						b.WriteByte('\\')
					}
					b.WriteString(s[j : j+loc[1]])
					i = j + loc[1]
					continue
				}
			}
			if currDollars[j] && s[j] == '$' {
				for k := 0; k < 2*bsLen+1; k++ {
					b.WriteByte('\\')
				}
				b.WriteByte('$')
				i = j + 1
				continue
			}
			b.WriteString(s[i:j])
			i = j
			continue
		}
		if s[i] == '|' {
			b.WriteString(`\|`)
			i++
			continue
		}
		if s[i] == '<' {
			b.WriteString(`\<`)
			i++
			continue
		}
		if s[i] == '&' {
			if loc := entityRe.FindStringIndex(s[i:]); loc != nil && loc[0] == 0 {
				b.WriteByte('\\')
				b.WriteString(s[i : i+loc[1]])
				i += loc[1]
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func unescapeHTMLOnce(s string) string {
	return strings.ReplaceAll(html.UnescapeString(s), "\u00a0", " ")
}

func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func indexFold(s, sub string) int {
	if len(sub) == 0 {
		return 0
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}

func countPrevBackslashes(s string, i int) int {
	n := 0
	for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
		n++
	}
	return n
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// endsWithTeXCtrlWord 仅当 s 结尾是未转义的 TeX 控制词（\cmd，前导反斜杠为偶数）时返回 true。
// 普通文本字母（如 \text{a）返回 false，避免剥除 % 注释时误插可见空格。
func endsWithTeXCtrlWord(s string) bool {
	j := len(s)
	for j > 0 && (isASCIIAlpha(s[j-1]) || s[j-1] == '@') {
		j--
	}
	if j == len(s) || j == 0 || s[j-1] != '\\' {
		return false
	}
	return countPrevBackslashes(s, j-1)%2 == 0
}

// scanTeXMathClose 从开定界符后的 start 起扫描至对应闭定界符起点；未闭合返回 -1。
// 共用 TeXCmdSpec 规则：跳过 \verb、% 注释、反斜杠转义、URL/普通原样参数（URL 内 % 为字面）、
// 文本/hbox 参数（含 \colorbox/\fcolorbox/\raisebox/\angl 等）内的嵌套 $…$/\(…\) 及 \TextOrMath 分支。
func scanTeXMathClose(s string, start int, closeDelim string) int {
	const (
		pendNone = iota
		pendText
		pendMath
	)
	type braceFrame struct {
		inText   bool
		delimLen int
		skipNext bool // \TextOrMath 文本模式下首个分支结束后需跳过第二个数学分支
	}
	type scanDelim struct {
		kind        byte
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

	for i := start; i < len(s); {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		if c == '%' {
			j := i + 1
			for j < len(s) && s[j] != '\n' {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
			return -1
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
					i = SkipTeXSingleArg(s, i)
				}
			}
			continue
		}
		if c == '$' {
			pending = pendNone
			pendingSkipNext = false
			if closeDelim == "$$" && i+1 < len(s) && s[i+1] == '$' && !inText && !hasDelim('$') {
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
			if i+1 >= len(s) {
				return -1
			}
			nx := s[i+1]
			if !isASCIIAlpha(nx) && nx != '@' {
				pending = pendNone
				pendingSkipNext = false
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
				_, sz := utf8.DecodeRuneInString(s[i+1:])
				i += 1 + sz
				continue
			}
			name, j, isVerb := ReadTeXCtrlWord(s, i)
			pending = pendNone
			pendingSkipNext = false
			if isVerb {
				i = j
				continue
			}
			nextPos, tail, hasTail := SkipTeXPrefixRawArgs(s, name, j)
			i = nextPos
			if hasTail {
				switch tail {
				case TeXArgText:
					pending = pendText
				case TeXArgMath:
					pending = pendMath
				case TeXArgBranch:
					// \TextOrMath{text}{math}：数学模式跳过首个分支，文本模式解析首个分支后跳过第二个
					if !inText {
						i = SkipTeXSingleArg(s, i)
						pending = pendMath
					} else {
						k := SkipTeXSpaceAndComments(s, i)
						if k < len(s) && s[k] == '{' {
							pending = pendText
							pendingSkipNext = true
						} else {
							// 单记号文本分支：跳过两个单记号参数
							i = SkipTeXSingleArg(s, SkipTeXSingleArg(s, i))
						}
					}
				}
			}
			continue
		}
		pending = pendNone
		pendingSkipNext = false
		_, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
	}
	return -1
}

// isCellCurrency 避免把表格单元格内的 "$50 | $100"、"$50 to $100" 误判为行内公式，
// 同时放行含 HTML 比较实体（如 "$0 &lt; p &lt; 0.05$"）与数学表达式（如 "$1 | 2$"）。
func isCellCurrency(s string, start, end int) bool {
	if end-start < 4 || s[start+1] < '0' || s[start+1] > '9' {
		return false
	}
	prev, _ := utf8.DecodeLastRuneInString(s[start+1 : end-1])
	trailingSep := prev == ' ' || prev == '\t' || prev == '(' || prev == '[' || prev == '（' || prev == '"' || prev == '“'
	trailingDigit := end < len(s) && s[end] >= '0' && s[end] <= '9'
	if !trailingSep && !trailingDigit {
		return false
	}
	interior := s[start+1 : end-1]
	hasSpace := false
	for i := 0; i < len(interior); i++ {
		switch interior[i] {
		case ' ', '\t':
			hasSpace = true
		case '\\', '^', '_', '=', '<', '>', '{', '}', '+', '*', '/':
			return false
		}
	}
	if hasSpace {
		if strings.ContainsRune(interior, '&') {
			dec := unescapeHTMLOnce(interior)
			if strings.ContainsAny(dec, "<>≤≥≠") {
				return false
			}
		}
		return true
	}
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

// splitURLPrefixAndArg 从 URL 类命令（\url/\href/\includegraphics）控制词末尾位置解析前置可选参数与 URL 主参 `{...}` 起止。
func splitURLPrefixAndArg(s, name string, afterCmd int) (urlOpen, urlClose int, ok bool) {
	spec := TeXCmdSpec(name)
	if len(spec) == 0 {
		return 0, 0, false
	}
	p := afterCmd
	for _, k := range spec {
		switch k {
		case TeXArgOptRaw:
			p = SkipTeXOptBracket(s, p)
		case TeXArgURL:
			kPos := SkipTeXSpaceAndComments(s, p)
			if kPos >= len(s) || s[kPos] != '{' {
				return 0, 0, false
			}
			end := MatchTeXBrace(s, kPos, true)
			if end <= kPos {
				return 0, 0, false
			}
			return kPos, end, true
		default:
			return 0, 0, false
		}
	}
	return 0, 0, false
}

// flattenSingleLineTeX 为单行管道表格或行内 <eq> 安全压平换行：
// 剥离未转义的 TeX `%` 注释（保留 \%、\verb 与 \url/\href/\includegraphics 的 URL `{...}` 主参内字面 %；
// \includegraphics[...] 可选参数与参数间注释仍正常剥除），
// 仅当前文结尾是 TeX 控制词且后随 ASCII 字母时才补空格分隔（普通文本字母不插入额外可见空格）。
func flattenSingleLineTeX(tex string) string {
	if !strings.ContainsAny(tex, "%\r\n") {
		return tex
	}
	var out strings.Builder
	out.Grow(len(tex))
	for i := 0; i < len(tex); {
		if tex[i] == '\\' && i+1 < len(tex) {
			if tex[i+1] == '\r' || tex[i+1] == '\n' {
				out.WriteString(`\ `)
				i += 2
				if tex[i-1] == '\r' && i < len(tex) && tex[i] == '\n' {
					i++
				}
				continue
			}
			if isASCIIAlpha(tex[i+1]) || tex[i+1] == '@' {
				name, m, isVerb := ReadTeXCtrlWord(tex, i)
				if isVerb {
					out.WriteString(tex[i:m])
					i = m
					continue
				}
				if hasURLArg(name) {
					if urlOpen, urlClose, ok := splitURLPrefixAndArg(tex, name, m); ok {
						out.WriteString(tex[i:m])
						if urlOpen > m {
							out.WriteString(flattenSingleLineTeX(tex[m:urlOpen]))
						}
						// 仅 URL {...} 主参内部保留字面 %，折叠偶发换行为单空格
						seg := strings.ReplaceAll(strings.ReplaceAll(tex[urlOpen:urlClose], "\r\n", " "), "\n", " ")
						out.WriteString(strings.ReplaceAll(seg, "\r", " "))
						i = urlClose
						continue
					}
				}
				out.WriteString(tex[i:m])
				i = m
				continue
			}
			_, sz := utf8.DecodeRuneInString(tex[i+1:])
			out.WriteString(tex[i : i+1+sz])
			i += 1 + sz
			continue
		}
		if tex[i] == '%' {
			j := i + 1
			for j < len(tex) && tex[j] != '\n' && tex[j] != '\r' {
				j++
			}
			if j < len(tex) {
				if tex[j] == '\r' && j+1 < len(tex) && tex[j+1] == '\n' {
					j += 2
				} else {
					j++
				}
				for j < len(tex) && (tex[j] == ' ' || tex[j] == '\t') {
					j++
				}
			}
			if j < len(tex) && isASCIIAlpha(tex[j]) && endsWithTeXCtrlWord(out.String()) {
				out.WriteByte(' ')
			}
			i = j
			continue
		}
		if tex[i] == '\r' || tex[i] == '\n' {
			if tex[i] == '\r' && i+1 < len(tex) && tex[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			out.WriteByte(' ')
			continue
		}
		out.WriteByte(tex[i])
		i++
	}
	return out.String()
}

// eqInnerRe MinerU 用 <eq>X</eq> 包 LaTeX；渲染管线只认 $…$。
var eqInnerRe = regexp.MustCompile(`(?si)<eq>(.*?)</eq>`)

// eqToMath 把表格之外残留的 <eq>（图题、正文碎表）一并转为 $…$。
// 单次解码 HTML 实体、剥除注释后压平换行；空内容直接丢弃，避免产出字面 $$ 吞正文。
func eqToMath(md string, st *Stats) string {
	n := 0
	res := eqInnerRe.ReplaceAllStringFunc(md, func(m string) string {
		n++
		inner := flattenSingleLineTeX(unescapeHTMLOnce(eqInnerRe.FindStringSubmatch(m)[1]))
		if strings.TrimSpace(inner) == "" {
			return ""
		}
		return "$" + inner + "$"
	})
	if n > 0 {
		st.Syms += n
		st.detail(fmt.Sprintf("<eq> 标签 → $…$ 公式 ×%d", n))
	}
	return res
}
