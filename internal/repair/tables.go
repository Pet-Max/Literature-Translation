// 结构还原：HTML 表格 → Markdown 管道表格，<eq> → $…$。
package repair

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

// ---------------------------------------------------------------- 结构还原

// 表格与 <eq> 标签：MinerU 的 HTML 表格在 goldmark（unsafe 关闭）下会
// 被静默丢弃；转为 Markdown 管道表格 + KaTeX 公式以在渲染管线中保留。
var (
	tableOpenRe           = regexp.MustCompile(`(?is)<table(?:\s[^<>]*|)>`)
	tableCloseRe          = regexp.MustCompile(`(?is)</table\s*>`)
	stripRe               = regexp.MustCompile(`(?si)</?(?:b|i|u|em|strong|small|center|font)\b[^>]*>`)
	nestedTableTagStripRe = regexp.MustCompile(`(?is)</?(?:table|caption|thead|tbody|tfoot|tr|td|th)\b[^>]*>`)
	cellTag               = regexp.MustCompile(`(?i)^<(br|img|/?su[bp])(?:\s+[^<>]*)?/?>`)
	localCellImage        = regexp.MustCompile(`(?i)^(?:\./)?(?:[\pL\pN_-][\pL\pN_.-]*/)*[\pL\pN_-][\pL\pN_.-]*\.(?:png|jpe?g|webp|gif|bmp)$`)
	cellWs                = regexp.MustCompile(`\s+`)
	entityRe              = regexp.MustCompile(`&(?:#[0-9]+|#[xX][0-9A-Fa-f]+|[A-Za-z][A-Za-z0-9]*);`)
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

// TeXAccentWrapCmds 为需外包一层 {...} 才能修饰字体/文本命令的无括号单参重音与划线宏（由 repair 与 render 共用）。
var TeXAccentWrapCmds = map[string]bool{
	"mathring": true, "hat": true, "widehat": true, "bar": true,
	"tilde": true, "widetilde": true, "vec": true,
	"dot": true, "ddot": true, "dddot": true,
	"check": true, "breve": true, "acute": true, "grave": true,
	"overline": true, "underline": true,
}

// TeXAccentFontArgCmds 为紧跟在重音/划线宏之后接收单个 {...} 参数的字体与文本命令（由 repair 与 render 共用）。
var TeXAccentFontArgCmds = map[string]bool{
	"mathrm": true, "mathbf": true, "mathit": true, "mathsf": true,
	"mathcal": true, "mathbb": true, "mathfrak": true, "mathscr": true, "mathtt": true,
	"boldsymbol": true, "bm": true,
	"text": true, "textrm": true, "textbf": true, "textit": true, "textsf": true, "texttt": true,
	"operatorname": true,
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

type htmlTableSpan struct {
	row, col, rowspan, colspan int
}

type parsedHTMLCell struct {
	text    string
	rowspan int
	colspan int
	isTH    bool
	scope   string
}

type parsedHTMLRow struct {
	sectionID int
	inThead   bool
	inTfoot   bool
	cells     []parsedHTMLCell
}

type htmlTablePlan struct {
	caption    string
	headerRows int
	grid       [][]string
	sparseRows [][]string
	spans      []htmlTableSpan
	hasCaption bool
	rejected   bool
	warning    string
}

const (
	maxHTMLTableCols      = 64
	maxHTMLTableGridCells = 50_000
	maxHTMLDocGridCells   = 150_000
	maxHTMLTableRawRows   = 20_000
	maxHTMLRawTableCells  = 100_000
	maxHTMLTableNestDepth = 8
	maxHTMLCellSpan       = 64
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

func isHTMLTagStart(s string, i int) bool {
	if i+1 >= len(s) || s[i] != '<' {
		return false
	}
	c := s[i+1]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '/' || c == '!' || c == '?'
}

// tablesToMarkdown 把文档内全部 HTML 表格转成 Markdown 管道表格，并在结构可验证时附带原生合并元数据。
func tablesToMarkdown(md string, st *Stats, prot map[string]string) string {
	remainingDocGrid := maxHTMLDocGridCells
	sparseBudget := NewSparseBudget(len(md))
	tableSeq := 0
	return replaceBalancedHTMLTablesWithCtx(md, func(block, before, linePrefix, after string) string {
		tableSeq++
		contPrefix, blankSep, hasProseBefore := parseMarkdownContainerPrefix(linePrefix)
		plan := parseHTMLTablePlanWithBudget(block, prot, &remainingDocGrid, sparseBudget, len(contPrefix))
		if plan.rejected {
			st.RejectedTables = append(st.RejectedTables, TableRejection{
				TableIndex: tableSeq,
				Limit:      fmt.Sprintf("raw_rows<=%d,raw_cells<=%d,depth<=%d,稀疏坐标及输出预算", maxHTMLTableRawRows, maxHTMLRawTableCells, maxHTMLTableNestDepth),
				Reason:     plan.warning,
			})
		}
		formatResult := func(rawBody string) string {
			rawBody = strings.TrimRight(rawBody, "\n")
			if rawBody == "" {
				return ""
			}
			var out strings.Builder
			if contPrefix != "" {
				lines := strings.Split(rawBody, "\n")
				if hasProseBefore {
					out.WriteString("\n" + blankSep + "\n" + contPrefix)
				}
				for i, ln := range lines {
					if i > 0 {
						out.WriteByte('\n')
						if ln == "" {
							out.WriteString(blankSep)
						} else {
							out.WriteString(contPrefix)
							out.WriteString(ln)
						}
					} else {
						out.WriteString(ln)
					}
				}
				if after == "" {
					out.WriteByte('\n')
				} else if strings.HasPrefix(after, "\r\n") || strings.HasPrefix(after, "\n") {
					if !strings.HasPrefix(after, "\r\n\r\n") && !strings.HasPrefix(after, "\n\n") &&
						!strings.HasPrefix(after, "\n"+blankSep+"\n") && !strings.HasPrefix(after, "\r\n"+blankSep+"\r\n") {
						out.WriteString("\n" + blankSep)
					}
				} else {
					out.WriteString("\n" + blankSep + "\n" + contPrefix)
				}
				return out.String()
			}
			if before != "" && !strings.HasSuffix(before, "\n") {
				out.WriteString("\n\n")
			} else if strings.HasSuffix(before, "\n") && !strings.HasSuffix(before, "\n\n") && !strings.HasSuffix(before, "\r\n\r\n") {
				out.WriteString("\n")
			}
			out.WriteString(rawBody)
			if after != "" {
				out.WriteString(trailingTableBreak(after))
			} else {
				out.WriteByte('\n')
			}
			return out.String()
		}
		if (len(plan.grid) == 0 || len(plan.grid[0]) == 0) && len(plan.sparseRows) == 0 {
			if plan.caption == "" && plan.warning == "" && !plan.rejected {
				return ""
			}
			var fb strings.Builder
			if plan.caption != "" {
				fb.WriteString(plan.caption + "\n\n")
			}
			if plan.warning != "" || plan.rejected {
				if plan.warning != "" {
					st.detail("HTML 表格告警：" + plan.warning)
				}
				fb.WriteString("<!-- lit-table: v1 h=0 r=0 c=0 m=-")
				if plan.rejected {
					fb.WriteString(" rej=1")
				}
				if plan.warning != "" {
					fb.WriteString(" w=" + url.QueryEscape(plan.warning))
				}
				fb.WriteString(" -->")
			}
			st.Tables++
			return formatResult(fb.String())
		}
		var b strings.Builder
		if plan.caption != "" {
			b.WriteString(plan.caption + "\n\n")
		}
		if len(plan.sparseRows) > 0 {
			emitSparseHTMLRows(&b, plan.sparseRows)
			if plan.warning != "" || plan.rejected {
				b.WriteString("\n<!-- lit-table: v1 h=0 r=0 c=0 m=-")
				if plan.rejected {
					b.WriteString(" rej=1")
				}
				if plan.warning != "" {
					b.WriteString(" w=" + url.QueryEscape(plan.warning))
				}
				b.WriteString(" -->")
			}
			st.Tables++
			st.detail(fmt.Sprintf("HTML 表格 → 稀疏行保留（%d 行，%s）", len(plan.sparseRows), plan.warning))
			return formatResult(b.String())
		}
		for r, row := range plan.grid {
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
		needMeta := len(plan.spans) > 0 || plan.headerRows != 1 || plan.warning != "" || plan.hasCaption || plan.rejected
		if needMeta {
			b.WriteString("\n<!-- lit-table: v1 h=" + strconv.Itoa(plan.headerRows) +
				" r=" + strconv.Itoa(len(plan.grid)) +
				" c=" + strconv.Itoa(len(plan.grid[0])) +
				" m=" + encodeHTMLSpans(plan.spans))
			if plan.hasCaption {
				b.WriteString(" cap=1")
			}
			if plan.rejected {
				b.WriteString(" rej=1")
			}
			if plan.warning != "" {
				b.WriteString(" w=" + url.QueryEscape(plan.warning))
			}
			b.WriteString(" -->")
		}
		st.Tables++
		st.detail(fmt.Sprintf("HTML 表格 → Markdown 表格（%d 行 × %d 列，原生合并 %d 处）", len(plan.grid), len(plan.grid[0]), len(plan.spans)))
		if plan.warning != "" {
			st.detail("HTML 表格告警：" + plan.warning)
		}
		return formatResult(b.String())
	})
}

func parseMarkdownContainerPrefix(linePrefix string) (contPrefix, blankSep string, hasProseBefore bool) {
	if linePrefix == "" {
		return "", "", false
	}
	i := 0
	var cont strings.Builder
	for i < len(linePrefix) {
		j := i
		for j < len(linePrefix) && linePrefix[j] == ' ' && j-i < 3 {
			j++
		}
		if j < len(linePrefix) && linePrefix[j] == '>' {
			cont.WriteString(linePrefix[i : j+1])
			i = j + 1
			if i < len(linePrefix) && linePrefix[i] == ' ' {
				cont.WriteByte(' ')
				i++
			}
			continue
		}
		// Optional list marker (- / * / + / 1. / 1))
		if j < len(linePrefix) {
			if (linePrefix[j] == '-' || linePrefix[j] == '*' || linePrefix[j] == '+') && j+1 < len(linePrefix) && (linePrefix[j+1] == ' ' || linePrefix[j+1] == '\t') {
				k := j + 1
				for k < len(linePrefix) && (linePrefix[k] == ' ' || linePrefix[k] == '\t') {
					k++
				}
				cont.WriteString(strings.Repeat(" ", k-i))
				i = k
				continue
			}
			if linePrefix[j] >= '0' && linePrefix[j] <= '9' {
				d := j
				for d < len(linePrefix) && linePrefix[d] >= '0' && linePrefix[d] <= '9' && d-j < 9 {
					d++
				}
				if d < len(linePrefix) && (linePrefix[d] == '.' || linePrefix[d] == ')') && d+1 < len(linePrefix) && (linePrefix[d+1] == ' ' || linePrefix[d+1] == '\t') {
					k := d + 1
					for k < len(linePrefix) && (linePrefix[k] == ' ' || linePrefix[k] == '\t') {
						k++
					}
					cont.WriteString(strings.Repeat(" ", k-i))
					i = k
					continue
				}
			}
		}
		// Spaces can continue a list from an earlier line. Keep them even
		// after a quote marker. Do not manufacture a new top-level block.
		for i < len(linePrefix) && (linePrefix[i] == ' ' || linePrefix[i] == '\t') {
			cont.WriteByte(linePrefix[i])
			i++
		}
		break
	}
	// For list > quote, the indentation *before* '>' is required even on
	// blank lines. Whitespace after the final marker is optional there.
	prefix := cont.String()
	return prefix, strings.TrimRight(prefix, " \t"), strings.TrimSpace(linePrefix[i:]) != ""
}

func trailingTableBreak(after string) string {
	if strings.HasPrefix(after, "\r\n\r\n") || strings.HasPrefix(after, "\n\n") {
		return ""
	}
	if strings.HasPrefix(after, "\r\n") || strings.HasPrefix(after, "\n") {
		return "\n"
	}
	return "\n\n"
}

func emitSparseHTMLRows(b *strings.Builder, rows [][]string) {
	const chunkRows = 48
	for i, row := range rows {
		if i > 0 {
			if i%chunkRows == 0 {
				b.WriteString("\n\n")
			} else {
				b.WriteString("  \n")
			}
		}
		fmt.Fprintf(b, "R%d: ", i+1)
		b.WriteString(strings.Join(row, " ; "))
	}
	b.WriteString("\n")
}

func encodeHTMLSpans(spans []htmlTableSpan) string {
	if len(spans) == 0 {
		return "-"
	}
	parts := make([]string, len(spans))
	for i, s := range spans {
		parts[i] = fmt.Sprintf("%d,%d:%d,%d", s.row, s.col, s.rowspan, s.colspan)
	}
	return strings.Join(parts, ";")
}

func trailingBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// mdContainerTracker 按 CommonMark 引用深度维护各层的活跃列表内容列栈与围栏状态，
// 用于在 HTML 表格转为 GFM 管道表时识别并裁去超出当前容器内容列 +4 的排版缩进，
// 防止转换后的管道表与 <!-- lit-table --> 注释被下游误解析为缩进代码块。
type containerLevel struct {
	cols       []int
	afterBlank bool
	inFence    bool
	fenceChar  byte
	fenceLen   int
}

type mdContainerTracker struct {
	levels  []containerLevel
	scanPos int
}

func (t *mdContainerTracker) ensureDepth(qDepth int) {
	if qDepth+1 < len(t.levels) {
		t.levels = t.levels[:qDepth+1]
		return
	}
	for len(t.levels) <= qDepth {
		t.levels = append(t.levels, containerLevel{})
	}
}

func (t *mdContainerTracker) activeCol(st *containerLevel, lineIndent int) int {
	n := len(st.cols)
	if st.afterBlank {
		for n > 0 && st.cols[n-1] > lineIndent {
			n--
		}
	}
	if n == 0 {
		return 0
	}
	return st.cols[n-1]
}

func (t *mdContainerTracker) advanceLines(md string, limit int) {
	if limit > len(md) {
		limit = len(md)
	}
	cur := t.scanPos
	for cur < limit {
		nl := strings.IndexByte(md[cur:limit], '\n')
		if nl < 0 {
			// limit 位于行中，完整行扫描到此为止。
			break
		}
		lineEnd := cur + nl
		ln := strings.TrimSuffix(md[cur:lineEnd], "\r")
		t.feedLine(ln)
		cur = lineEnd + 1
	}
	t.scanPos = cur
}

func (t *mdContainerTracker) skipPast(md string, pos int) {
	if pos <= t.scanPos {
		return
	}
	t.advanceLines(md, pos)
	if pos < len(md) {
		nl := strings.IndexByte(md[pos:], '\n')
		if nl >= 0 {
			t.scanPos = pos + nl + 1
		} else {
			t.scanPos = len(md)
		}
	} else {
		t.scanPos = len(md)
	}
	for idx := range t.levels {
		t.levels[idx].afterBlank = false
	}
}

func (t *mdContainerTracker) feedLine(ln string) {
	qDepth, afterQ, trimmed := stripQuotePrefixN(ln, -1)
	t.ensureDepth(qDepth)
	st := &t.levels[qDepth]
	if trimmed == "" {
		st.afterBlank = true
		return
	}
	rest := ln[afterQ:]
	indentCols, _ := countLeadingIndent(rest)
	curCol := 0
	if len(st.cols) > 0 {
		curCol = st.cols[len(st.cols)-1]
	}
	if st.inFence {
		if indentCols <= curCol+3 && len(trimmed) >= st.fenceLen {
			k := 0
			for k < len(trimmed) && trimmed[k] == st.fenceChar {
				k++
			}
			if k >= st.fenceLen && strings.Trim(trimmed[k:], " \t") == "" {
				st.inFence = false
			}
		}
		st.afterBlank = false
		return
	}
	if st.afterBlank {
		for len(st.cols) > 0 && st.cols[len(st.cols)-1] > indentCols {
			st.cols = st.cols[:len(st.cols)-1]
		}
		if len(st.cols) > 0 {
			curCol = st.cols[len(st.cols)-1]
		} else {
			curCol = 0
		}
	}
	st.afterBlank = false
	if indentCols >= curCol+4 {
		return
	}
	if isThematicBreak(trimmed) {
		return
	}
	if newCol, afterContent, _, ok := listMarkerContentCol(indentCols, trimmed); ok {
		if len(st.cols) == 0 || newCol > st.cols[len(st.cols)-1] {
			st.cols = append(st.cols, newCol)
		} else {
			st.cols[len(st.cols)-1] = newCol
		}
		if fChar, fLen, isF := parseFenceOpen(strings.TrimLeft(afterContent, " \t")); isF {
			st.inFence = true
			st.fenceChar = fChar
			st.fenceLen = fLen
		}
		return
	}
	if fChar, fLen, isF := parseFenceOpen(trimmed); isF {
		st.inFence = true
		st.fenceChar = fChar
		st.fenceLen = fLen
	}
}

// clampTableLinePrefix 在 <table> 行前导缩进达到当前容器缩进代码块阈值（>= curCol+4）
// 或列表标记后存在超限空白时，将前缀裁回容器有效列，保留合法引用/列表延续缩进。
func (t *mdContainerTracker) clampTableLinePrefix(linePrefix string) string {
	qDepth, afterQ, _ := stripQuotePrefixN(linePrefix, -1)
	t.ensureDepth(qDepth)
	st := &t.levels[qDepth]
	rem := linePrefix[afterQ:]
	indentCols, wsBytes := countLeadingIndent(rem)
	afterWS := rem[wsBytes:]
	if afterWS == "" {
		curCol := t.activeCol(st, indentCols)
		if indentCols >= curCol+4 {
			return linePrefix[:afterQ] + strings.Repeat(" ", curCol)
		}
		return linePrefix
	}
	if _, afterContent, startsIndentedCode, ok := listMarkerContentCol(indentCols, afterWS+"x"); ok && startsIndentedCode && afterContent == "x" {
		trimmedMarker := strings.TrimRight(afterWS, " \t")
		return linePrefix[:afterQ+wsBytes] + trimmedMarker + " "
	}
	return linePrefix
}

func replaceBalancedHTMLTablesWithCtx(md string, fn func(block, before, linePrefix, after string) string) string {
	var out strings.Builder
	var tracker mdContainerTracker
	prevTail := ""
	pos := 0
	for pos < len(md) {
		loc := tableOpenRe.FindStringIndex(md[pos:])
		if loc == nil {
			out.WriteString(md[pos:])
			break
		}
		start := pos + loc[0]
		lineStart := strings.LastIndexByte(md[:start], '\n') + 1
		tracker.advanceLines(md, lineStart)
		gap := md[pos:start]
		end := findBalancedHTMLTableEnd(md, start)
		if end < 0 {
			// 未闭合的 <table> 按普通文本保留，避免截断后续正文。
			lit := md[start : start+6]
			out.WriteString(gap)
			out.WriteString(lit)
			prevTail = trailingBytes(gap+lit, 8)
			pos = start + 6
			continue
		}
		rawPrefix := md[lineStart:start]
		sameLineAfterPrev := pos > lineStart
		var linePrefix string
		if sameLineAfterPrev {
			// 同行相邻多表：复用该行的容器前缀（仅保留引用/列表前缀），避免把前一张表的 HTML 原文当成 hasProseBefore。
			contPfx, _, _ := parseMarkdownContainerPrefix(md[lineStart:pos])
			linePrefix = contPfx + md[pos:start]
		} else {
			linePrefix = tracker.clampTableLinePrefix(rawPrefix)
			if linePrefix != rawPrefix && len(gap) >= len(rawPrefix) {
				gap = gap[:len(gap)-len(rawPrefix)] + linePrefix
			}
		}
		out.WriteString(gap)
		beforeCtx := prevTail
		if gap != "" {
			if len(gap) >= 8 {
				beforeCtx = gap[len(gap)-8:]
			} else {
				beforeCtx = trailingBytes(prevTail+gap, 8)
			}
		}
		afterCtx := md[end:]
		if len(afterCtx) > 64 {
			afterCtx = afterCtx[:64]
		}
		rep := fn(md[start:end], beforeCtx, linePrefix, afterCtx)
		out.WriteString(rep)
		prevTail = trailingBytes(rep, 8)
		// 单行表格（如 "- <table>...</table>"）在 skipPast 跳行前先喂入容器前缀，
		// 避免丢失该行开启的列表内容列状态。
		if !sameLineAfterPrev && !strings.Contains(md[start:end], "\n") {
			tracker.feedLine(linePrefix + "x")
		}
		tracker.skipPast(md, end)
		pos = end
	}
	return out.String()
}

func hasHTMLTableTagPrefix(s string, tableOnly bool) bool {
	if len(s) < 2 || s[0] != '<' {
		return false
	}
	i := 1
	if s[i] == '/' {
		i++
	}
	start := i
	for i < len(s) && isASCIIAlpha(s[i]) {
		i++
	}
	if i == start {
		return false
	}
	name := strings.ToLower(s[start:i])
	if i < len(s) {
		c := s[i]
		if c != '>' && c != '/' && c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '\f' {
			return false
		}
	}
	if tableOnly {
		return name == "table"
	}
	switch name {
	case "table", "caption", "thead", "tbody", "tfoot", "tr", "td", "th":
		return true
	default:
		return false
	}
}

func findBalancedHTMLTableEnd(s string, start int) int {
	depth := 0
	i := start
	for i < len(s) {
		if s[i] != '<' {
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "<!--") {
			if closeRel := strings.Index(s[i+4:], "-->"); closeRel >= 0 {
				i += 4 + closeRel + 3
				continue
			}
			return -1
		}
		if hasFoldPrefix(s[i:], "<eq>") {
			if closeRel := indexFold(s[i+4:], "</eq>"); closeRel >= 0 {
				i += 4 + closeRel + 5
				continue
			}
		}
		if !isHTMLTagStart(s, i) {
			i++
			continue
		}
		tagEnd := scanHTMLTagEnd(s, i)
		if tagEnd < 0 {
			if hasHTMLTableTagPrefix(s[i:], true) {
				return -1
			}
			i++
			continue
		}
		rawTag := s[i:tagEnd]
		name := htmlTagName(rawTag)
		switch name {
		case "table":
			depth++
		case "/table":
			depth--
			if depth == 0 {
				return tagEnd
			}
		}
		i = tagEnd
	}
	return -1
}

func scanHTMLTagEnd(s string, start int) int {
	var quote byte
	inName := true
	afterEq := false
	for i := start + 1; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				afterEq = false
			}
			continue
		}
		if inName {
			if c == '>' {
				return i + 1
			}
			if c == '<' {
				return -1
			}
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
				inName = false
			}
			continue
		}
		if afterEq && (c == '"' || c == '\'') {
			quote = c
			continue
		}
		switch c {
		case '=':
			afterEq = true
		case ' ', '\t', '\n', '\r', '\f', '/':
			// Preserve afterEq across whitespace between '=' and opening quote.
		case '<':
			return -1
		case '>':
			return i + 1
		default:
			afterEq = false
		}
	}
	return -1
}

func htmlTagName(tag string) string {
	s := strings.TrimSpace(strings.TrimPrefix(tag, "<"))
	s = strings.TrimSuffix(s, ">")
	closing := strings.HasPrefix(s, "/")
	if closing {
		s = strings.TrimSpace(s[1:])
	}
	end := 0
	for end < len(s) && ((s[end] >= 'a' && s[end] <= 'z') || (s[end] >= 'A' && s[end] <= 'Z') || (s[end] >= '0' && s[end] <= '9')) {
		end++
	}
	name := strings.ToLower(s[:end])
	if closing {
		return "/" + name
	}
	return name
}

func parseHTMLTablePlanWithBudget(block string, prot map[string]string, remainingDocGrid *int, sparseBudget *SparseBudget, indent int) htmlTablePlan {
	rawBudget := maxHTMLRawTableCells
	res := scanHTMLTableStructure(block, prot, 0, &rawBudget)
	var plan htmlTablePlan
	if res.capRaw != "" {
		plan.caption = cleanCell(unfreezeIfNeeded(res.capRaw, prot))
		plan.hasCaption = plan.caption != ""
	}

	var warns []string
	addWarn := func(msg string) {
		for _, w := range warns {
			if w == msg {
				return
			}
		}
		warns = append(warns, msg)
	}
	if res.rawBudgetExceeded || res.depthExceeded {
		plan.rejected = true
		if res.rawBudgetExceeded {
			addWarn(warnRawLimit)
		}
		if res.depthExceeded {
			addWarn(warnNestLimit)
		}
		// Keep a bounded, non-publishable text preview for exceptionally deep input.
		if !res.rawBudgetExceeded {
			plan.sparseRows, _ = sparseHTMLRows(res.rows, sparseBudget, indent)
		}
		plan.warning = strings.Join(warns, "；")
		return plan
	}
	if res.nested {
		addWarn(warnNested)
	}
	if res.malformed {
		addWarn(warnMalformed)
	}
	if res.spanClamped {
		addWarn(warnSpanClamp)
	}
	if res.theadAfterBody {
		addWarn(warnLateHead)
	}

	if len(res.rows) == 0 {
		if res.nested || res.malformed {
			addWarn(warnNoRows)
		}
		plan.warning = strings.Join(warns, "；")
		return plan
	}

	sparsePlan := func(reason string) htmlTablePlan {
		var problem string
		// A capped span cannot be used to infer a downstream coordinate.
		if res.spanClamped {
			problem = warnSparsePlacement
		} else {
			plan.sparseRows, problem = sparseHTMLRows(res.rows, sparseBudget, indent)
		}
		if problem != "" {
			plan.rejected = true
			addWarn(problem)
		} else {
			addWarn(reason)
		}
		plan.warning = strings.Join(warns, "；")
		return plan
	}
	actualCells, estCols, theoCells, mulOK := estimateHTMLTableGrid(res.rows)
	sparseBloat := theoCells > 4096 && theoCells > max(actualCells, 1)*8
	if !mulOK || estCols > maxHTMLTableCols || theoCells > maxHTMLTableGridCells || theoCells > *remainingDocGrid || sparseBloat {
		return sparsePlan(warnSparseGrid)
	}
	*remainingDocGrid -= theoCells

	if !res.nested && !res.malformed && !res.spanClamped && !res.theadAfterBody && !res.depthExceeded {
		grid, spans, headerRows, issue := tryPlaceVerifiedTable(res.rows)
		switch issue {
		case "":
			plan.grid = grid
			plan.spans = spans
			plan.headerRows = headerRows
			plan.warning = strings.Join(warns, "；")
			return plan
		case "overlap":
			addWarn(warnSpanOverlap)
		case "cross_group":
			addWarn(warnCrossGroup)
		case "oob_span":
			addWarn(warnSpanBounds)
		case "budget":
			return sparsePlan(warnSparseSpan)
		}
	}

	// 安全降级：在预算内逐行保留每个真实单元格，绝不静默丢表、重复复制公式/图片或伪造列头。
	plan.grid = linearizeTableRows(res.rows)
	plan.headerRows = detectSemanticHeaderRows(res.rows)
	plan.warning = strings.Join(warns, "；")
	return plan
}

func estimateHTMLTableGrid(rows []parsedHTMLRow) (actualCells, estMaxCols, theoCells int, ok bool) {
	nRows := len(rows)
	if nRows == 0 {
		return 0, 0, 0, true
	}
	diff := make([]int, nRows+1)
	active := 0
	for r, row := range rows {
		active += diff[r]
		rowWidth := active
		for _, c := range row.cells {
			actualCells++
			cs := c.colspan
			if cs < 1 {
				cs = 1
			}
			rowWidth += cs
			if c.rowspan > 1 {
				stop := r + c.rowspan
				if stop > nRows {
					stop = nRows
				}
				diff[r+1] += cs
				diff[stop] -= cs
			}
		}
		if rowWidth > estMaxCols {
			estMaxCols = rowWidth
		}
	}
	theoCells, ok = safeMulInt(nRows, estMaxCols)
	return actualCells, estMaxCols, theoCells, ok
}

func unfreezeIfNeeded(s string, prot map[string]string) string {
	if len(prot) > 0 && strings.ContainsRune(s, 0) {
		return unfreeze(s, prot)
	}
	return s
}

func flattenSingleNestedTable(sub string, prot map[string]string, depth int, remRawBudget *int) (flattened string, limits tableLimits) {
	if depth > maxHTMLTableNestDepth {
		stripped := stripRe.ReplaceAllString(sub, " ")
		stripped = nestedTableTagStripRe.ReplaceAllString(stripped, " ")
		return cleanCell(unfreezeIfNeeded(stripped, prot)), tableLimits{depthExceeded: true}
	}
	subRes := scanHTMLTableStructure(sub, prot, depth, remRawBudget)
	if subRes.rawBudgetExceeded {
		return "", subRes.tableLimits
	}
	var parts []string
	if subRes.capRaw != "" {
		if capClean := cleanCell(unfreezeIfNeeded(subRes.capRaw, prot)); capClean != "" {
			parts = append(parts, capClean)
		}
	}
	for ri, r := range subRes.rows {
		hasNonEmpty := false
		for _, c := range r.cells {
			if c.text != "" {
				hasNonEmpty = true
				break
			}
		}
		if !hasNonEmpty {
			parts = append(parts, fmt.Sprintf("（空行 R%d，%d 格）", ri+1, len(r.cells)))
			continue
		}
		cs := make([]string, 0, len(r.cells))
		for _, c := range r.cells {
			if c.text == "" {
				if len(r.cells) > 1 {
					cs = append(cs, "[空]")
				}
				continue
			}
			cs = append(cs, c.text)
		}
		if len(cs) > 0 {
			parts = append(parts, strings.Join(cs, " / "))
		}
	}
	return strings.Join(parts, "<br>"), subRes.tableLimits
}

// cleanCellWithNestedTables 把外层单元格内的纯内容与内嵌 <table> 严格分层：
// 嵌套子表单元格在递归扫描中已做过一次 cleanCell，外层绝不再对其二次实体解码或反斜杠转义。
func cleanCellWithNestedTables(frozenCell string, prot map[string]string, depth int, remRawBudget *int) (text string, limits tableLimits) {
	var segs []string
	pos := 0
	for pos < len(frozenCell) {
		loc := tableOpenRe.FindStringIndex(frozenCell[pos:])
		if loc == nil {
			if seg := cleanCell(unfreezeIfNeeded(frozenCell[pos:], prot)); seg != "" {
				segs = append(segs, seg)
			}
			break
		}
		start := pos + loc[0]
		if start > pos {
			if seg := cleanCell(unfreezeIfNeeded(frozenCell[pos:start], prot)); seg != "" {
				segs = append(segs, seg)
			}
		}
		end := findBalancedHTMLTableEnd(frozenCell, start)
		if end < 0 {
			if seg := cleanCell(unfreezeIfNeeded(frozenCell[start:], prot)); seg != "" {
				segs = append(segs, seg)
			}
			break
		}
		flat, child := flattenSingleNestedTable(frozenCell[start:end], prot, depth+1, remRawBudget)
		limits.merge(child)
		if limits.rawBudgetExceeded {
			return "", limits
		}
		if flat != "" {
			segs = append(segs, flat)
		}
		pos = end
	}
	return strings.TrimSpace(strings.Join(segs, " ")), limits
}

type tableLimits struct{ depthExceeded, rawBudgetExceeded bool }

func (l *tableLimits) merge(child tableLimits) {
	l.depthExceeded = l.depthExceeded || child.depthExceeded
	l.rawBudgetExceeded = l.rawBudgetExceeded || child.rawBudgetExceeded
}

type htmlScanResult struct {
	rows           []parsedHTMLRow
	capRaw         string
	nested         bool
	malformed      bool
	spanClamped    bool
	theadAfterBody bool
	tableLimits
}

func scanHTMLTableStructure(block string, prot map[string]string, depth int, remRawBudget *int) htmlScanResult {
	var res htmlScanResult
	openEnd := scanHTMLTagEnd(block, 0)
	if openEnd < 0 {
		res.malformed = true
		return res
	}
	closeLoc := tableCloseRe.FindAllStringIndex(block, -1)
	if len(closeLoc) == 0 {
		res.malformed = true
		return res
	}
	inner := block[openEnd:closeLoc[len(closeLoc)-1][0]]

	sectionID := 0
	inSectionThead := false
	inSectionTfoot := false
	hadBodyOrFoot := false
	inRow := false
	curRow := parsedHTMLRow{}
	inCell := false
	cellIsTH := false
	cellScope := ""
	cellRowspan, cellColspan := 1, 1
	cellStart := -1
	inCap := false
	capStart := -1
	rawCellsScanned := 0

	// 先对冻结态单元格检测嵌套 <table>，避免反引号代码片段中的字面 `<table>` 被误判为嵌套子表；
	// 确认非嵌套后再解冻交由 cleanCell 清洗并转义竖线。
	flushCell := func(endPos int) {
		if !inCell {
			return
		}
		frozenCell := inner[cellStart:endPos]
		var cellText string
		if tableOpenRe.MatchString(frozenCell) {
			res.nested = true
			var child tableLimits
			cellText, child = cleanCellWithNestedTables(frozenCell, prot, depth, remRawBudget)
			res.tableLimits.merge(child)
		} else {
			cellText = cleanCell(unfreezeIfNeeded(frozenCell, prot))
		}
		curRow.cells = append(curRow.cells, parsedHTMLCell{
			text:    cellText,
			rowspan: cellRowspan,
			colspan: cellColspan,
			isTH:    cellIsTH,
			scope:   cellScope,
		})
		inCell = false
		cellScope = ""
		cellStart = -1
	}
	flushRow := func(endPos int) {
		flushCell(endPos)
		if !inRow {
			return
		}
		res.rows = append(res.rows, curRow)
		inRow = false
		curRow = parsedHTMLRow{}
	}

	i := 0
	for i < len(inner) && !res.rawBudgetExceeded {
		if inner[i] != '<' {
			i++
			continue
		}
		if strings.HasPrefix(inner[i:], "<!--") {
			if end := strings.Index(inner[i+4:], "-->"); end >= 0 {
				i += 4 + end + 3
				continue
			}
			break
		}
		if hasFoldPrefix(inner[i:], "<eq>") {
			if closeRel := indexFold(inner[i+4:], "</eq>"); closeRel >= 0 {
				i += 4 + closeRel + 5
				continue
			}
		}
		if !isHTMLTagStart(inner, i) {
			i++
			continue
		}
		tagEnd := scanHTMLTagEnd(inner, i)
		if tagEnd < 0 {
			if hasHTMLTableTagPrefix(inner[i:], false) {
				res.malformed = true
				break
			}
			i++
			continue
		}
		rawTag := inner[i:tagEnd]
		name := htmlTagName(rawTag)
		switch name {
		case "table":
			res.nested = true
			subEnd := findBalancedHTMLTableEnd(inner, i)
			if subEnd < 0 {
				res.malformed = true
				i = len(inner)
				continue
			}
			if !inCell {
				if depth+1 > maxHTMLTableNestDepth {
					res.depthExceeded = true
				} else {
					subRes := scanHTMLTableStructure(inner[i:subEnd], prot, depth+1, remRawBudget)
					if subRes.capRaw != "" && res.capRaw == "" {
						res.capRaw = subRes.capRaw
					}
					res.tableLimits.merge(subRes.tableLimits)
					res.rows = append(res.rows, subRes.rows...)
				}
			}
			i = subEnd
			continue
		case "caption":
			if !inRow && !inCell && !inCap {
				inCap = true
				capStart = tagEnd
			}
		case "/caption":
			if inCap {
				if res.capRaw == "" {
					res.capRaw = inner[capStart:i]
				}
				inCap = false
			}
		case "thead":
			if !inRow {
				if len(res.rows) > 0 && !inSectionThead {
					sectionID++
				}
				if hadBodyOrFoot {
					res.theadAfterBody = true
				}
				inSectionThead = true
				inSectionTfoot = false
			}
		case "/thead", "/tbody", "/tfoot":
			flushRow(i)
			inSectionThead = false
			inSectionTfoot = false
			sectionID++
		case "tbody":
			flushRow(i)
			if len(res.rows) > 0 {
				sectionID++
			}
			inSectionThead = false
			inSectionTfoot = false
			hadBodyOrFoot = true
		case "tfoot":
			flushRow(i)
			if len(res.rows) > 0 {
				sectionID++
			}
			inSectionThead = false
			inSectionTfoot = true
			hadBodyOrFoot = true
		case "tr":
			if inRow {
				res.malformed = true
				flushRow(i)
			}
			if len(res.rows) >= maxHTMLTableRawRows {
				res.rawBudgetExceeded = true
				i = len(inner)
				continue
			}
			inRow = true
			curRow = parsedHTMLRow{sectionID: sectionID, inThead: inSectionThead, inTfoot: inSectionTfoot}
		case "/tr":
			flushRow(i)
		case "td", "th":
			rawCellsScanned++
			if rawCellsScanned > maxHTMLRawTableCells || (remRawBudget != nil && *remRawBudget <= 0) {
				res.rawBudgetExceeded = true
				i = len(inner)
				continue
			}
			if remRawBudget != nil {
				*remRawBudget--
			}
			if !inRow {
				res.malformed = true
				inRow = true
				curRow = parsedHTMLRow{sectionID: sectionID, inThead: inSectionThead, inTfoot: inSectionTfoot}
			}
			if inCell {
				res.malformed = true
				flushCell(i)
			}
			inCell = true
			cellIsTH = name == "th"
			cellScope = attrLowerVal(rawTag, "scope")
			cellStart = tagEnd
			var rsClamped, csClamped bool
			cellRowspan, rsClamped = attrSpanNum(rawTag, "rowspan")
			cellColspan, csClamped = attrSpanNum(rawTag, "colspan")
			if rsClamped || csClamped {
				res.spanClamped = true
			}
		case "/td", "/th":
			if inCell {
				flushCell(i)
			} else {
				res.malformed = true
			}
		}
		i = tagEnd
	}
	if !res.rawBudgetExceeded && (inCell || inRow || inCap) {
		res.malformed = true
	}
	flushRow(len(inner))
	if !res.rawBudgetExceeded && depth == 0 && len(res.rows) <= maxHTMLTableRawRows {
		res.rows = trimTrailingUnspannedEmptyRows(res.rows)
	}
	return res
}

func trimTrailingUnspannedEmptyRows(rows []parsedHTMLRow) []parsedHTMLRow {
	// Compute the last structurally occupied row once, including covered rows.
	end := 0
	for i, r := range rows {
		for _, c := range r.cells {
			end = max(end, i+max(1, c.rowspan))
		}
	}
	return rows[:min(len(rows), end)]
}

func detectSemanticHeaderRows(rows []parsedHTMLRow) int {
	nRows := len(rows)
	if nRows == 0 {
		return 0
	}
	headCount := 0
	for headCount < nRows && rows[headCount].inThead {
		headCount++
	}
	if headCount > 0 {
		for r := headCount; r < nRows; r++ {
			if rows[r].inThead {
				return 0
			}
		}
		allRowScope := true
		for r := 0; r < headCount; r++ {
			for _, c := range rows[r].cells {
				if c.scope != "row" && c.scope != "rowgroup" {
					allRowScope = false
					break
				}
			}
		}
		if allRowScope {
			return 0
		}
		return headCount
	}
	// 无 <thead> 时，仅当连续首行所有单元格均为列向 <th>（非显式 scope="row"/"rowgroup"）
	// 且后续存在非全 <th> 表体行时才判定为语义列头；纯 <td> 表与显式行标题均返回 0。
	allTHRows := 0
	for allTHRows < nRows && !rows[allTHRows].inTfoot {
		row := rows[allTHRows]
		if len(row.cells) == 0 {
			break
		}
		rowAllColTH := true
		for _, c := range row.cells {
			if !c.isTH || c.scope == "row" || c.scope == "rowgroup" {
				rowAllColTH = false
				break
			}
		}
		if !rowAllColTH {
			break
		}
		allTHRows++
	}
	if allTHRows > 0 && allTHRows < nRows {
		return allTHRows
	}
	return 0
}

func tryPlaceVerifiedTable(rows []parsedHTMLRow) (grid [][]string, spans []htmlTableSpan, headerRows int, issue string) {
	nRows := len(rows)
	if nRows == 0 {
		return nil, nil, 0, ""
	}
	grid = make([][]string, nRows)
	occ := make([][]bool, nRows)
	maxCols := 0
	ensureCol := func(endCol int) bool {
		if endCol > maxHTMLTableCols || endCol > maxHTMLTableGridCells/nRows {
			return false
		}
		if endCol > maxCols {
			maxCols = endCol
		}
		return true
	}

	for r, row := range rows {
		col := 0
		for _, cell := range row.cells {
			for col < len(occ[r]) && occ[r][col] {
				col++
			}
			endCol := col + cell.colspan
			if !ensureCol(endCol) {
				return nil, nil, 0, "budget"
			}
			stopRow := r + cell.rowspan
			if stopRow > nRows {
				return nil, nil, 0, "oob_span"
			}
			for rr := r; rr < stopRow; rr++ {
				if rows[rr].sectionID != row.sectionID {
					return nil, nil, 0, "cross_group"
				}
				for len(occ[rr]) < endCol {
					occ[rr] = append(occ[rr], false)
				}
				for j := col; j < endCol; j++ {
					if occ[rr][j] {
						return nil, nil, 0, "overlap"
					}
				}
			}
			for rr := r; rr < stopRow; rr++ {
				for len(grid[rr]) < endCol {
					grid[rr] = append(grid[rr], "")
				}
				for j := col; j < endCol; j++ {
					occ[rr][j] = true
				}
			}
			grid[r][col] = cell.text
			if stopRow-r > 1 || endCol-col > 1 {
				spans = append(spans, htmlTableSpan{
					row:     r,
					col:     col,
					rowspan: stopRow - r,
					colspan: endCol - col,
				})
			}
			col = endCol
		}
	}
	if maxCols == 0 {
		return nil, nil, 0, ""
	}
	for r := range grid {
		for len(grid[r]) < maxCols {
			grid[r] = append(grid[r], "")
		}
	}

	headerRows = detectSemanticHeaderRows(rows)
	if headerRows > 0 {
		for _, s := range spans {
			if s.row < headerRows && s.row+s.rowspan > headerRows {
				return nil, nil, 0, "cross_group"
			}
		}
	}
	return grid, spans, headerRows, ""
}

func linearizeTableRows(rows []parsedHTMLRow) [][]string {
	maxCols := 0
	var out [][]string
	for _, row := range rows {
		if len(row.cells) == 0 {
			continue
		}
		capCols := len(row.cells)
		if capCols > maxHTMLTableCols {
			capCols = maxHTMLTableCols
		}
		line := make([]string, capCols)
		for c := 0; c < capCols; c++ {
			line[c] = row.cells[c].text
		}
		if len(row.cells) > maxHTMLTableCols {
			tail := make([]string, 0, len(row.cells)-maxHTMLTableCols+1)
			tail = append(tail, line[maxHTMLTableCols-1])
			for c := maxHTMLTableCols; c < len(row.cells); c++ {
				if row.cells[c].text != "" {
					tail = append(tail, row.cells[c].text)
				}
			}
			line[maxHTMLTableCols-1] = strings.Join(tail, " ; ")
		}
		if len(line) > maxCols {
			maxCols = len(line)
		}
		out = append(out, line)
	}
	if maxCols == 0 {
		return nil
	}
	for r := range out {
		for len(out[r]) < maxCols {
			out[r] = append(out[r], "")
		}
	}
	return out
}

func attrLowerVal(openTag, name string) string {
	if len(openTag) <= 4 || (!strings.Contains(openTag, name) && !strings.Contains(strings.ToLower(openTag), name)) {
		return ""
	}
	z := xhtml.NewTokenizer(strings.NewReader(openTag))
	tok := z.Next()
	if tok != xhtml.StartTagToken && tok != xhtml.SelfClosingTagToken {
		return ""
	}
	for _, a := range z.Token().Attr {
		if strings.EqualFold(a.Key, name) {
			return strings.ToLower(strings.TrimSpace(a.Val))
		}
	}
	return ""
}

func formatSafeInlineCodeSpan(code string) string {
	code = strings.ReplaceAll(code, "\r\n", " ")
	code = strings.ReplaceAll(code, "\r", " ")
	code = strings.ReplaceAll(code, "\n", " ")
	maxRun, cur := 0, 0
	for i := 0; i < len(code); i++ {
		if code[i] == '`' {
			cur++
			if cur > maxRun {
				maxRun = cur
			}
		} else {
			cur = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	if len(code) > 0 && (code[0] == '`' || code[len(code)-1] == '`' || (strings.TrimSpace(code) != "" && code[0] == ' ' && code[len(code)-1] == ' ')) {
		return fence + " " + code + " " + fence
	}
	return fence + code + fence
}

func attrSpanNum(openTag, name string) (val int, invalid bool) {
	if len(openTag) <= 4 || (!strings.Contains(openTag, name) && !strings.Contains(strings.ToLower(openTag), name)) {
		return 1, false
	}
	z := xhtml.NewTokenizer(strings.NewReader(openTag))
	tok := z.Next()
	if tok != xhtml.StartTagToken && tok != xhtml.SelfClosingTagToken {
		return 1, false
	}
	for _, a := range z.Token().Attr {
		if !strings.EqualFold(a.Key, name) {
			continue
		}
		s := strings.TrimSpace(a.Val)
		if s == "" {
			return 1, true
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return 1, true
		}
		if n > maxHTMLCellSpan {
			return maxHTMLCellSpan, true
		}
		return n, false
	}
	return 1, false
}

// Keep only the image path, never HTML attributes. Do not expand remote,
// absolute, parent, data or executable references into new Markdown links.
func cellMarkup(raw, tag string) string {
	switch tag {
	case "br":
		return "<br>"
	case "img":
		z := xhtml.NewTokenizer(strings.NewReader(raw))
		if t := z.Next(); t == xhtml.StartTagToken || t == xhtml.SelfClosingTagToken {
			for _, a := range z.Token().Attr {
				if a.Key == "src" && localCellImage.MatchString(a.Val) {
					return "![](" + a.Val + ")"
				}
			}
		}
		return "【图片未嵌入】"
	default:
		return "<" + tag + ">"
	}
}

// cleanCell 单元格文本化：先保护公式（<eq>、$$…$$、$…$、\[…\]、\(…\)）并单次解码
// HTML 实体与安全剥离 TeX 注释/换行，普通文字再剥内联标签、解码实体并按代码块上下文转义竖线与标签字符；
// 已识别为货币的 `$` 同步转义为 `\$`，防止渲染侧因表格 `\|` 二次冻结成公式。
func cleanCell(s string) string {
	if !strings.ContainsAny(s, "<>&$\\`|\t\n\f\r\u00a0") {
		trimmed := strings.Trim(s, " ")
		if !strings.Contains(trimmed, "  ") {
			return trimmed
		}
	}
	const (
		partPlain uint8 = iota
		partMarkup
		partCode
		partCurrDollar
	)
	type part struct {
		kind uint8
		text string
	}
	var parts []part
	var plain strings.Builder
	var currencyDollars map[int]bool
	flushPlain := func() {
		if plain.Len() == 0 {
			return
		}
		parts = append(parts, part{kind: partPlain, text: plain.String()})
		plain.Reset()
	}

	for i := 0; i < len(s); {
		if s[i] == '`' && countPrevBackslashes(s, i)%2 == 0 {
			k := 1
			for i+k < len(s) && s[i+k] == '`' {
				k++
			}
			if end := scanCodeSpanClose(s, i+k, k, 0); end >= 0 {
				flushPlain()
				rawInner := s[i+k : end-k]
				decodedCode := unescapeHTMLOnce(rawInner)
				if len(decodedCode) >= 2 && decodedCode[0] == ' ' && decodedCode[len(decodedCode)-1] == ' ' && strings.Trim(decodedCode, " ") != "" && strings.ContainsRune(decodedCode, '`') {
					decodedCode = decodedCode[1 : len(decodedCode)-1]
				}
				safeCode := formatSafeInlineCodeSpan(decodedCode)
				parts = append(parts, part{kind: partMarkup, text: escapeCellMarkdownPlain(safeCode, nil, true)})
				i = end
				continue
			}
			plain.WriteString(s[i : i+k])
			i += k
			continue
		}
		if s[i] == '<' {
			// 安全 HTML <code>...</code>（不含嵌套标签）转为 Markdown 反引号行内代码，不开启不安全 HTML。
			if hasFoldPrefix(s[i:], "<code") && (i+5 < len(s) && (s[i+5] == '>' || s[i+5] == ' ' || s[i+5] == '\t')) {
				openEnd := scanHTMLTagEnd(s, i)
				if openEnd > i {
					if closeRel := indexFold(s[openEnd:], "</code"); closeRel >= 0 {
						closeEnd := scanHTMLTagEnd(s, openEnd+closeRel)
						innerCode := s[openEnd : openEnd+closeRel]
						if closeEnd > openEnd+closeRel && !strings.Contains(innerCode, "<") {
							flushPlain()
							decoded := unescapeHTMLOnce(innerCode)
							if decoded != "" {
								parts = append(parts, part{kind: partCode, text: decoded})
							}
							i = closeEnd
							continue
						}
					}
				}
			}
			if m := cellTag.FindStringSubmatch(s[i:]); m != nil {
				flushPlain()
				parts = append(parts, part{kind: partMarkup, text: cellMarkup(m[0], strings.ToLower(m[1]))})
				i += len(m[0])
				continue
			}
		}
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
					parts = append(parts, part{kind: partMarkup, text: "$" + inner + "$"})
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
						parts = append(parts, part{kind: partMarkup, text: "$$" + inner + "$$"})
					}
					i = end + 2
					continue
				}
				// 单元格内未闭合的 `$$` 不可跨格并入后续公式，逐个转义为字面 `$`
				flushPlain()
				parts = append(parts, part{kind: partCurrDollar, text: "$"}, part{kind: partCurrDollar, text: "$"})
				i += 2
				continue
			} else if end := scanTeXMathClose(s, i+1, "$"); end >= 0 {
				if isCellCurrency(s, i, end+1) {
					flushPlain()
					parts = append(parts, part{kind: partCurrDollar, text: "$"})
					if end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' {
						// 若 end 处的 $ 本身开启了一条合法数学公式（如 "$50 (see $1+x$)"），
						// 不得将其误标为货币符号而破坏后续公式。
						startsMath := false
						if nextEnd := scanTeXMathClose(s, end+1, "$"); nextEnd >= 0 && !isCellCurrency(s, end, nextEnd+1) {
							startsMath = true
						}
						if !startsMath {
							if currencyDollars == nil {
								currencyDollars = map[int]bool{}
							}
							currencyDollars[end] = true
						}
					}
					i++
					continue
				}
				flushPlain()
				inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+1 : end]))
				if strings.TrimSpace(inner) != "" {
					parts = append(parts, part{kind: partMarkup, text: "$" + inner + "$"})
				}
				i = end + 1
				continue
			} else {
				// 单元格内未闭合的单 `$`（如 "$billion"）不可能是合法跨格公式；
				// 转义为 `\$` 避免拼进管道表同一行后并入后续单元格公式。
				flushPlain()
				parts = append(parts, part{kind: partCurrDollar, text: "$"})
				i++
				continue
			}
		}
		// 2b. 独立数学环境 \begin{equation|align|alignat|gather}[*]...\end{...}
		if s[i] == '\\' && strings.HasPrefix(s[i:], `\begin{`) && countPrevBackslashes(s, i)%2 == 0 {
			if end := bareMathEnd(s, i, 0); end > i {
				flushPlain()
				inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i:end]))
				if strings.TrimSpace(inner) != "" {
					parts = append(parts, part{kind: partMarkup, text: inner})
				}
				i = end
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
						parts = append(parts, part{kind: partMarkup, text: `\[` + inner + `\]`})
					}
					i = end + 2
					continue
				}
			} else if s[i+1] == '(' {
				if end := scanTeXMathClose(s, i+2, `\)`); end >= 0 {
					flushPlain()
					inner := flattenSingleLineTeX(unescapeHTMLOnce(s[i+2 : end]))
					if strings.TrimSpace(inner) != "" {
						parts = append(parts, part{kind: partMarkup, text: `\(` + inner + `\)`})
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
	var currPos map[int]bool
	flushPlainRun := func() {
		if runBuf.Len() == 0 {
			return
		}
		chunk := escapeCellMarkdownPlain(runBuf.String(), currPos, false)
		runBuf.Reset()
		if currPos != nil {
			clear(currPos)
		}
		if prevSpace {
			chunk = strings.TrimLeft(chunk, " ")
		}
		if chunk == "" {
			return
		}
		out.WriteString(chunk)
		prevSpace = chunk[len(chunk)-1] == ' '
	}
	for idx := 0; idx < len(parts); idx++ {
		p := parts[idx]
		if p.kind == partCode {
			// Encode a run only once: adjacent closing/opening backticks would
			// otherwise become literal characters inside one Markdown code span.
			var code strings.Builder
			code.WriteString(p.text)
			for idx+1 < len(parts) && parts[idx+1].kind == partCode {
				idx++
				code.WriteString(parts[idx].text)
			}
			p = part{kind: partMarkup, text: escapeCellMarkdownPlain(formatSafeInlineCodeSpan(code.String()), nil, true)}
		}
		if p.kind == partMarkup {
			flushPlainRun()
			out.WriteString(p.text)
			prevSpace = false
			continue
		}
		if p.kind == partCurrDollar {
			if currPos == nil {
				currPos = map[int]bool{}
			}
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
// - 反引号代码行内片段（`...`）内保留 `<`/`&entity;`/`$` 原样，但对 `|` 补一个前导 `\`（配合 GFM 表格拆格规则）；
// - 代码片段外转义 `|`、`<`、HTML 实体与货币 `$`，并按 `2k+1` / `2k` 保持前置反斜杠的字面数量。
func escapeCellMarkdownPlain(s string, currDollars map[int]bool, allowCodeSpan bool) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	btCloseEnd := -1
	for i := 0; i < len(s); {
		if allowCodeSpan && i < btCloseEnd {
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
		if allowCodeSpan && s[i] == '`' {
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
		if !allowCodeSpan && s[i] == '`' {
			b.WriteString("\\`")
			i++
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
			if j < len(s) && (s[j] == '|' || s[j] == '<' || (!allowCodeSpan && s[j] == '`')) {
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
			// 单 `$` 行内公式允许单元格内的单行折行，但禁止跨越空行段落边界（\n\s*\n），
			// 避免未闭合货币符号并入后续跨段内容。
			if closeDelim == "$" && c == '\n' {
				j := i + 1
				for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r') {
					j++
				}
				if j < len(s) && s[j] == '\n' {
					return -1
				}
			}
			i++
			continue
		}
		if c == '%' {
			j := i + 1
			for j < len(s) && s[j] != '\n' {
				j++
			}
			if j < len(s) {
				i = j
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
// 跳过代码片段与公式内部（包含表格单元内已在 flushCell 提前解冻的行内反引号代码段），
// 单次解码 HTML 实体、剥除注释后压平换行；空内容直接丢弃，避免产出字面 $$ 吞正文。
func eqToMath(md string, st *Stats) string {
	if !strings.Contains(md, "<") {
		return md
	}
	n := 0
	replaceSeg := func(seg string) string {
		if !strings.Contains(seg, "<") {
			return seg
		}
		return eqInnerRe.ReplaceAllStringFunc(seg, func(m string) string {
			inner := flattenSingleLineTeX(unescapeHTMLOnce(eqInnerRe.FindStringSubmatch(m)[1]))
			if strings.TrimSpace(inner) == "" {
				return ""
			}
			n++
			return "$" + inner + "$"
		})
	}
	spans := MarkdownSpans(md)
	var b strings.Builder
	pos := 0
	changed := false
	for _, s := range spans {
		if s.Kind != CodeSpan && s.Kind != DisplayMath && s.Kind != InlineMath {
			continue
		}
		if s.Start > pos {
			seg := md[pos:s.Start]
			rep := replaceSeg(seg)
			if rep != seg {
				changed = true
			}
			b.WriteString(rep)
		}
		if s.End > pos {
			b.WriteString(md[max(pos, s.Start):s.End])
			pos = s.End
		}
	}
	if pos < len(md) {
		seg := md[pos:]
		rep := replaceSeg(seg)
		if rep != seg {
			changed = true
		}
		b.WriteString(rep)
	}
	if !changed {
		return md
	}
	if n > 0 {
		st.Syms += n
		st.detail(fmt.Sprintf("<eq> 标签 → $…$ 公式 ×%d", n))
	}
	return b.String()
}
