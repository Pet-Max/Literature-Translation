package render

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"
	gmutil "github.com/yuin/goldmark/util"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"
)

// Document 是一段 Markdown 经共用前端处理后的结果：封面标题、冻结后解析出的文档树、
// 占位符对照与公式清洗。HTML 路线与 Typst 路线都从它出发，所以两条路线拿到的标题、
// 分段结构与清洗后的公式是同一份；区别只在之后——HTML 路线渲染成 HTML（html），
// Typst 路线把同一棵文档树转换成 Typst。
type Document struct {
	// Title 是封面标题：文档开头一级标题的行内原文，未转义；
	// 没有一级标题、或 Options.NoCoverTitle 为真时，是 Options.Title 去掉首尾空白。
	Title string

	hasCoverH1 bool
	md         string            // 解析前的输入，渲染失败时原样输出
	gm         goldmark.Markdown // 解析与渲染用同一份配置
	tree       ast.Node
	source     []byte
	spans      map[string]string // 占位符 → 冻结区段原文
	pairs      map[string]string // 占位符 → 双语范围标记
	fx         *texFixer         // 公式清洗及其命中统计
}

// Parse 是共用前端的入口：取封面标题，把公式、代码、上下标与双语范围标记冻结成
// 占位符，再解析成文档树（图片路径已改成相对于文档页面的形式）。只解析一次、不产出
// HTML，调用方按各自的路线使用返回的 Document。
func Parse(md string, opt Options) *Document {
	d := &Document{Title: strings.TrimSpace(opt.Title), fx: &texFixer{stats: TexFixStats{}}}
	// 封面标题优先取 MD 自身的一级标题（译文的真实标题），
	// 并从正文移除避免与 doc-title 重复；没有一级标题才退回文件名。
	// 整份文档只解析一次；打印分段从生成后的 HTML 拆分，不重新提取章标题。
	// 双语范围标记不参与标题识别，但仍须保留在正文里。
	pairPrefix := ""
	if trimmed := strings.TrimLeft(md, "\r\n"); strings.HasPrefix(trimmed, markdownmeta.BilingualStart+"\n") || strings.HasPrefix(trimmed, markdownmeta.BilingualStart+"\r\n") {
		pairPrefix = markdownmeta.BilingualStart + "\n\n"
		md = strings.TrimLeft(strings.TrimPrefix(trimmed, markdownmeta.BilingualStart), "\r\n")
	}
	if !opt.NoCoverTitle {
		if m := firstH1Re.FindStringSubmatchIndex(md); m != nil {
			if t := strings.TrimSpace(md[m[2]:m[3]]); t != "" {
				d.Title = t
				d.hasCoverH1 = true
				md = strings.TrimLeft(md[m[1]:], "\n")
			}
		}
	}
	d.parse(pairPrefix + md)
	return d
}

// 渲染占位符使用 U+27E6/U+27E7，编号空间独立于翻译引擎。
var renderPhRe = regexp.MustCompile(`⟦M\d+⟧`)

// IsFencedCodeSpan 报告冻结区段是否为顶层围栏代码块（以 ``` 或 ~~~ 开头）。
func IsFencedCodeSpan(raw string) bool {
	return strings.HasPrefix(raw, "```") || strings.HasPrefix(raw, "~~~")
}

// UnpackFencedCode 按开围栏实际长度提取首个语言标记与正文内容，并仅剥离与之匹配的末尾闭合围栏行。
func UnpackFencedCode(raw string) (lang, code string) {
	if !IsFencedCodeSpan(raw) {
		return "", raw
	}
	fChar := raw[0]
	fLen := 0
	for fLen < len(raw) && raw[fLen] == fChar {
		fLen++
	}
	body := raw[fLen:]
	if nl := strings.IndexByte(body, '\n'); nl >= 0 {
		info := strings.TrimSpace(strings.TrimSuffix(body[:nl], "\r"))
		if fields := strings.Fields(info); len(fields) > 0 {
			lang = fields[0]
		}
		body = body[nl+1:]
	} else {
		return "", ""
	}
	lastNL := strings.LastIndexByte(body, '\n')
	lastLine := strings.TrimRight(body[lastNL+1:], "\r")
	cnt := 0
	for cnt < len(lastLine) && lastLine[cnt] == fChar {
		cnt++
	}
	if cnt >= fLen && strings.Trim(lastLine[cnt:], " \t") == "" {
		if lastNL >= 0 {
			body = strings.TrimSuffix(body[:lastNL], "\r")
		} else {
			body = ""
		}
	}
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	return lang, body
}

// UnwrapSupSubSpan 严格成对解包 <sup>...</sup> 或 <sub>...</sub> 冻结片段，避免链式 TrimPrefix 误剥异名标签。
func UnwrapSupSubSpan(raw string) (openTag, inner string, ok bool) {
	switch {
	case strings.HasPrefix(raw, "<sup>") && strings.HasSuffix(raw, "</sup>"):
		return "<sup>", strings.TrimSuffix(strings.TrimPrefix(raw, "<sup>"), "</sup>"), true
	case strings.HasPrefix(raw, "<sub>") && strings.HasSuffix(raw, "</sub>"):
		return "<sub>", strings.TrimSuffix(strings.TrimPrefix(raw, "<sub>"), "</sub>"), true
	default:
		return "", raw, false
	}
}

// IsDisplayMathSpan 报告冻结区段是否为行间公式（$$…$$ 或 \[…\]）。
func IsDisplayMathSpan(raw string) bool {
	return strings.HasPrefix(raw, "$$") || strings.HasPrefix(raw, `\[`)
}

// IsMathSpan 报告冻结区段是否为数学公式（$$…$$、$…$、\[…\] 或 \(…\)）。
func IsMathSpan(raw string) bool {
	return strings.HasPrefix(raw, "$") || strings.HasPrefix(raw, `\[`) || strings.HasPrefix(raw, `\(`)
}

// stripMathModeNestedDelims 仅剥离数学模式里多余的 \( \)（如 MinerU 偶发在 $...$ 内再套一层 \(...\)），
// 同时保留 \text/\textbf/\tag/\fbox/\underbar/\raisebox/\colorbox/\fcolorbox/\hbox/\llap/\rlap/\clap/\angl
// 等文本参数内部合法的 \(...\)，并跳过 % 注释、\verb 与 \\ 转义换行。
func stripMathModeNestedDelims(tex string) string {
	if !strings.Contains(tex, `\(`) && !strings.Contains(tex, `\)`) {
		return tex
	}
	const (
		pendNone = 0
		pendText = 1
		pendMath = 2
	)
	var out strings.Builder
	out.Grow(len(tex))
	type braceFrame struct {
		inText   bool
		delimLen int
		skipNext bool
	}
	type delimEntry struct {
		kind byte // '$' 或 ')'
		keep bool // true：合法文本内嵌数学定界符；false：数学模式多余 \(
	}
	inText := false
	pending := pendNone
	pendingSkipNext := false
	var braceStack []braceFrame
	var delimStack []delimEntry

	for i := 0; i < len(tex); {
		c := tex[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			out.WriteByte(c)
			i++
			continue
		}
		if c == '%' {
			j := strings.IndexByte(tex[i:], '\n')
			if j < 0 {
				out.WriteString(tex[i:])
				break
			}
			out.WriteString(tex[i : i+j+1])
			i += j + 1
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
			out.WriteByte('{')
			i++
			continue
		}
		if c == '}' {
			pending = pendNone
			pendingSkipNext = false
			out.WriteByte('}')
			i++
			if len(braceStack) > 0 {
				frame := braceStack[len(braceStack)-1]
				braceStack = braceStack[:len(braceStack)-1]
				inText = frame.inText
				if len(delimStack) > frame.delimLen {
					delimStack = delimStack[:frame.delimLen]
				}
				if frame.skipNext {
					skipEnd := repair.SkipTeXSingleArg(tex, i)
					out.WriteString(tex[i:skipEnd])
					i = skipEnd
				}
			}
			continue
		}
		if c == '$' {
			pending = pendNone
			if inText {
				delimStack = append(delimStack, delimEntry{kind: '$', keep: true})
				inText = false
			} else if len(delimStack) > 0 && delimStack[len(delimStack)-1].kind == '$' {
				delimStack = delimStack[:len(delimStack)-1]
				inText = true
			}
			out.WriteByte('$')
			i++
			continue
		}
		if c == '\\' {
			if i+1 >= len(tex) {
				pending = pendNone
				out.WriteByte('\\')
				break
			}
			next := tex[i+1]
			if !isASCIILetterByte(next) && next != '@' {
				pending = pendNone
				if next == '(' {
					if inText {
						delimStack = append(delimStack, delimEntry{kind: ')', keep: true})
						inText = false
						out.WriteString(`\(`)
					} else {
						delimStack = append(delimStack, delimEntry{kind: ')', keep: false})
					}
					i += 2
					continue
				}
				if next == ')' {
					if !inText {
						if len(delimStack) > 0 && delimStack[len(delimStack)-1].kind == ')' {
							top := delimStack[len(delimStack)-1]
							delimStack = delimStack[:len(delimStack)-1]
							if top.keep {
								inText = true
								out.WriteString(`\)`)
							}
						}
					} else {
						out.WriteString(`\)`)
					}
					i += 2
					continue
				}
				out.WriteByte('\\')
				_, sz := utf8.DecodeRuneInString(tex[i+1:])
				out.WriteString(tex[i+1 : i+1+sz])
				i += 1 + sz
				continue
			}
			cmdSlash := i
			name, j, isVerb := repair.ReadTeXCtrlWord(tex, cmdSlash)
			out.WriteString(tex[cmdSlash:j])
			i = j
			pending = pendNone
			if isVerb {
				continue
			}
			nextPos, tail, hasTail := repair.SkipTeXPrefixRawArgs(tex, name, i)
			if nextPos > i {
				out.WriteString(tex[i:nextPos])
				i = nextPos
			}
			if hasTail {
				switch tail {
				case repair.TeXArgText:
					pending = pendText
				case repair.TeXArgMath:
					pending = pendMath
				case repair.TeXArgBranch:
					// \TextOrMath{text}{math}：仅在生效分支内剥离冗余 \( \)，未生效分支原样拷贝
					if !inText {
						skipEnd := repair.SkipTeXSingleArg(tex, i)
						out.WriteString(tex[i:skipEnd])
						i = skipEnd
						pending = pendMath
					} else {
						k := repair.SkipTeXSpaceAndComments(tex, i)
						if k < len(tex) && tex[k] == '{' {
							pending = pendText
							pendingSkipNext = true
						} else {
							skipEnd := repair.SkipTeXSingleArg(tex, repair.SkipTeXSingleArg(tex, i))
							out.WriteString(tex[i:skipEnd])
							i = skipEnd
						}
					}
				}
			}
			continue
		}
		pending = pendNone
		_, sz := utf8.DecodeRuneInString(tex[i:])
		out.WriteString(tex[i : i+sz])
		i += sz
	}
	return out.String()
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

// parse：跳过代码区段并单趟冻结数学公式、上下标、顶层围栏代码与双语范围标记 → goldmark 解析。
// 冻结区段以占位符进入文档树，原文记在 spans、pairs 里；fx 为 nil 时只清洗不统计。
func (d *Document) parse(md string) {
	freezeMap := map[string]string{}
	// 预检输入是否自带 ⟦M 前缀，避免每次冻结公式都执行全文字符串扫描（保持 O(1) 编号生成）。
	hasSentinel := strings.Contains(md, "⟦M")
	n := 0
	freezeSpan := func(s string) string {
		var key string
		for {
			n++
			key = fmt.Sprintf("⟦M%d⟧", n)
			if !hasSentinel || !strings.Contains(md, key) {
				break
			}
		}
		freezeMap[key] = s
		return key
	}
	add := func(s string) string {
		if strings.Contains(s, "⟦M") {
			return s
		}
		return freezeSpan(s)
	}
	pairKeys := map[string]string{}
	text := freezeMarkdown(md, add, freezeSpan, pairKeys)

	gm := goldmark.New(
		goldmark.WithExtensions(extension.Table),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	// 不开 gmhtml.WithUnsafe()：默认配置会省略源 Markdown 里的原始 HTML
	// （<script>、<img onerror> 等），替换为 <!-- raw HTML omitted --> 注释。
	// 数学/代码回填发生在转换之后、由本包自行拼接可信 HTML，不依赖原始 HTML 透传。
	source := []byte(text)
	doc := gm.Parser().Parse(gmtext.NewReader(source))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if img, ok := node.(*ast.Image); entering && ok {
			if src := string(img.Destination); strings.HasPrefix(src, "/") {
				img.Destination = []byte(RelativeImageURL(src))
			}
		}
		return ast.WalkContinue, nil
	})
	d.md, d.gm, d.source, d.tree = md, gm, source, doc
	d.spans, d.pairs = freezeMap, pairKeys
}

// html：文档树 → HTML → 上下文安全回填。
// - 链接/图片 Destination 在 goldmark URL 编码与安全检查前还原原始字面文本，防占位符泄漏；
// - HTML 属性值（图片 alt、链接 title 等）以纯文本回填并做属性转义，不注入 <span> 标签；
// - <code>/<pre> 内如有残留占位符按原样字面还原；
// - 仅在普通正文文本节点回填 KaTeX 占位 span / 代码块 / 上下标。
func (d *Document) html() string {
	type savedDest struct {
		link *ast.Link
		img  *ast.Image
		orig []byte
	}
	var saved []savedDest
	_ = ast.Walk(d.tree, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := node.(type) {
		case *ast.Link:
			if bytes.Contains(v.Destination, []byte("⟦M")) {
				saved = append(saved, savedDest{link: v, orig: v.Destination})
				v.Destination = []byte(d.restoreCodeLiteral(string(v.Destination)))
			}
		case *ast.Image:
			if bytes.Contains(v.Destination, []byte("⟦M")) {
				saved = append(saved, savedDest{img: v, orig: v.Destination})
				v.Destination = []byte(d.restoreCodeLiteral(string(v.Destination)))
			}
		}
		return ast.WalkContinue, nil
	})
	defer func() {
		for _, s := range saved {
			if s.link != nil {
				s.link.Destination = s.orig
			} else if s.img != nil {
				s.img.Destination = s.orig
			}
		}
	}()

	var buf strings.Builder
	if err := d.gm.Renderer().Render(&buf, d.source, d.tree); err != nil {
		return "<pre>" + html.EscapeString(d.md) + "</pre>"
	}
	out := buf.String()
	for key, marker := range d.pairs {
		out = strings.ReplaceAll(out, "<p>"+key+"</p>", marker)
	}
	// 顶层冻结围栏代码块避免被 goldmark 包成不合法的 <p><pre><code>...</code></pre></p>
	for key, raw := range d.spans {
		if IsFencedCodeSpan(raw) {
			out = strings.ReplaceAll(out, "<p>"+key+"</p>", d.restore(raw))
		}
	}
	if !strings.Contains(out, "⟦M") {
		return out
	}

	z := xhtml.NewTokenizer(strings.NewReader(out))
	var res strings.Builder
	res.Grow(len(out))
	codeDepth := 0
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			if z.Err() != io.EOF {
				return out
			}
			break
		}
		rawTok := z.Raw()
		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			hasPh := bytes.Contains(rawTok, []byte("⟦M"))
			tagNameBytes, hasAttr := z.TagName()
			tagName := string(tagNameBytes)
			if tt == xhtml.StartTagToken && (tagName == "code" || tagName == "pre") {
				codeDepth++
			}
			if !hasPh {
				res.Write(rawTok)
				continue
			}
			res.WriteByte('<')
			res.WriteString(tagName)
			for hasAttr {
				var k, v []byte
				k, v, hasAttr = z.TagAttr()
				res.WriteByte(' ')
				res.Write(k)
				res.WriteString(`="`)
				val := string(v)
				if strings.Contains(val, "⟦M") {
					var pb strings.Builder
					d.collectPlainText(&pb, val, false)
					val = pb.String()
				}
				res.WriteString(html.EscapeString(val))
				res.WriteByte('"')
			}
			if tt == xhtml.SelfClosingTagToken {
				res.WriteString(" />")
			} else {
				res.WriteByte('>')
			}
		case xhtml.EndTagToken:
			tagNameBytes, _ := z.TagName()
			tagName := string(tagNameBytes)
			if (tagName == "code" || tagName == "pre") && codeDepth > 0 {
				codeDepth--
			}
			res.Write(rawTok)
		case xhtml.TextToken:
			if !bytes.Contains(rawTok, []byte("⟦M")) {
				res.Write(rawTok)
				continue
			}
			if codeDepth > 0 {
				res.WriteString(html.EscapeString(d.restoreCodeLiteral(string(z.Text()))))
				continue
			}
			chunk := string(rawTok)
			maxPass := len(d.spans) + 1
			for pass := 0; pass < maxPass && strings.Contains(chunk, "⟦M"); pass++ {
				changed := false
				chunk = renderPhRe.ReplaceAllStringFunc(chunk, func(key string) string {
					if raw, ok := d.spans[key]; ok {
						changed = true
						return d.restore(raw)
					}
					return key
				})
				if !changed {
					break
				}
			}
			res.WriteString(chunk)
		default:
			res.Write(rawTok)
		}
	}
	return res.String()
}

var pairMarkerRe = regexp.MustCompile("(?m)^[ \\t]*(?:" + regexp.QuoteMeta(markdownmeta.BilingualStart) + "|" + regexp.QuoteMeta(markdownmeta.BilingualEnd) + ")[ \\t]*\\r?$")

// freezeMarkdown 单趟扫描 Markdown：跳过完整代码区（0–3 空格缩进围栏、引用块围栏、
// 4 空格/Tab 缩进代码块、CommonMark 行内反引号），冻结顶层数学公式（$$…$$、$…$、\[…\]、\(…\)）、
// 上下标（<sup>/<sub>）、双语标记及无缩进顶层围栏代码块。
func freezeMarkdown(md string, add, freezeSpan func(string) string, pairKeys map[string]string) string {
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
		if qDepth == 0 && indentCols <= 3 && !inIndentedCode && !(listCol > 0 && indentCols >= listCol+4) && pairMarkerRe.MatchString(lineNoNL) {
			marker := strings.TrimSpace(lineNoNL)
			key := freezeSpan(marker)
			pairKeys[key] = marker
			out.WriteString("\n\n" + key + "\n\n")
			i = nextLine
			afterBlank = true
			listColStack = nil
			continue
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
		if indentCols >= listCol+4 && (afterBlank || inIndentedCode) {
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
				if startsIndentedCode {
					// 列表标记后紧跟 >=5 列空白：首行即缩进代码块，整行原样保留
					out.WriteString(line)
					i = nextLine
					afterBlank = false
					inIndentedCode = true
					continue
				}
				if fChar, fLen, isF := parseFenceOpen(strings.TrimLeft(afterContent, " \t")); isF {
					endPos, _ := scanFenceClose(md, nextLine, qDepth, newCol, fChar, fLen)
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
				if nx == '[' {
					if end := scanMathCloseInMD(md, pos+2, `\]`, true); end >= pos+2 {
						if end > pos+2 {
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
					if isCurrencyPairRender(md, pos, end+1) {
						out.WriteString(md[pos:end])
						pos = end
						continue
					}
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

func scanQuotePrefix(line string) (depth, offset int) {
	i := 0
	for i < len(line) {
		sp := 0
		j := i
		for j < len(line) && line[j] == ' ' && sp < 3 {
			j++
			sp++
		}
		if j < len(line) && line[j] == '>' {
			depth++
			j++
			if j < len(line) && (line[j] == ' ' || line[j] == '\t') {
				j++
			}
			i = j
			continue
		}
		break
	}
	return depth, i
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
		if isASCIILetterByte(inner[0]) {
			validScheme := true
			for k := 1; k < colon; k++ {
				b := inner[k]
				if !isASCIILetterByte(b) && (b < '0' || b > '9') && b != '+' && b != '.' && b != '-' {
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
			if end := scanMathCloseInMD(s, i+1, "$", false); end > i+1 && !isCurrencyPairRender(s, i, end+1) {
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
			_, aq := scanQuotePrefix(ln)
			rest := ln[aq:]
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
					skipEnd := repair.SkipTeXSingleArg(md, i)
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
			if !isASCIILetterByte(nx) && nx != '@' {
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
			name, j, isVerb := repair.ReadTeXCtrlWord(md, cmdSlash)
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
			// 共用 repair.TeXCmdSpec：区分 URL（% 字面）、普通原样（% 注释）、文本/hbox、数学及 \TextOrMath 分支
			nextPos, tail, hasTail := repair.SkipTeXPrefixRawArgs(md, name, i)
			if !validateSkip(i, nextPos) {
				return -1
			}
			i = nextPos
			if hasTail {
				switch tail {
				case repair.TeXArgText:
					pending = pendText
				case repair.TeXArgMath:
					pending = pendMath
				case repair.TeXArgBranch:
					if !inText {
						skipEnd := repair.SkipTeXSingleArg(md, i)
						if !validateSkip(i, skipEnd) {
							return -1
						}
						i = skipEnd
						pending = pendMath
					} else {
						k := repair.SkipTeXSpaceAndComments(md, i)
						if !validateSkip(i, k) {
							return -1
						}
						if k < len(md) && md[k] == '{' {
							pending = pendText
							pendingSkipNext = true
						} else {
							skipEnd := repair.SkipTeXSingleArg(md, repair.SkipTeXSingleArg(md, i))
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

// isCurrencyPairRender 识别渲染侧误跨行货币符号对（如 "$50 to $100"、"$50 ($x+1$)"、"$50-$100"），
// 与 engine.isCurrencyPair 保持一致的货币与纯数公式边界。
func isCurrencyPairRender(s string, start, end int) bool {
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
		case '\\', '^', '_', '=', '<', '>', '{', '}', '|', '+', '*', '/':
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

// TeX 是公式的清洗入口：把冻结的公式（含定界符）变成交给排版引擎的 TeX 源，
// display 为真表示行间公式。两项固定改写之后过 texfix 的窄清洗，命中记进本文档的统计。
// 入口先还原冻结前转义的 \$。清洗逐条公式独立进行，结果与处理顺序无关；
// 每条公式只调用一次，统计才与成品里的公式对应。
func (d *Document) TeX(raw string) (display bool, tex string) {
	return cleanTeXSpan(raw, d.fx)
}

// TeXNoStats 仅按与 TeX 相同的规则清洗公式但不计入统计（供纯文本元数据提取使用，避免重复计数）。
func (d *Document) TeXNoStats(raw string) (display bool, tex string) {
	return cleanTeXSpan(raw, nil)
}

func cleanTeXSpan(raw string, fx *texFixer) (display bool, tex string) {
	if strings.Contains(raw, "\x00ESC\x00") {
		raw = strings.ReplaceAll(raw, "\x00ESC\x00", `\$`)
	}
	switch {
	case strings.HasPrefix(raw, "$$"):
		display = true
		tex = strings.TrimSuffix(strings.TrimPrefix(raw, "$$"), "$$")
	case strings.HasPrefix(raw, `\[`):
		display = true
		tex = strings.TrimSuffix(strings.TrimPrefix(raw, `\[`), `\]`)
	case strings.HasPrefix(raw, `\(`):
		tex = strings.TrimSuffix(strings.TrimPrefix(raw, `\(`), `\)`)
	default:
		tex = strings.TrimSuffix(strings.TrimPrefix(raw, "$"), "$")
	}
	tex = stripMathModeNestedDelims(rewriteBoldCmds(tex))
	return display, fx.fix(tex)
}

var coverH1OuterRe = regexp.MustCompile(`(?s)\A<h1[^>]*>(.*)</h1>\z`)

// coverHTMLAndPlain 复用正文的安全行内解析、渲染与公式清洗链输出封面标题的安全 HTML 与纯文本元数据。
// 以 ATX 一级标题（"# " + Title）解析，避免 "1. 引言" 或 "- 概述" 被误解析成列表；
// 共享当前文档的 d.fx 清洗统计器，确保封面公式只计数一次；不开 WithUnsafe，原始 HTML 与危险链接按正文同策略过滤。
func (d *Document) coverHTMLAndPlain() (coverHTML, coverPlain string, rawOmitted int) {
	sub := &Document{fx: d.fx}
	sub.parse("# " + d.Title)
	rendered := strings.TrimSpace(sub.html())
	if m := coverH1OuterRe.FindStringSubmatch(rendered); m != nil {
		coverHTML = m[1]
	} else {
		coverHTML = html.EscapeString(d.Title)
	}
	rawOmitted = strings.Count(coverHTML, "<!-- raw HTML omitted -->")
	var plainBuf strings.Builder
	sub.collectPlain(&plainBuf, sub.tree)
	coverPlain = strings.TrimSpace(plainBuf.String())
	if coverPlain == "" {
		coverPlain = strings.TrimSpace(d.Title)
	}
	return coverHTML, coverPlain, rawOmitted
}

func (d *Document) collectPlain(b *strings.Builder, n ast.Node) {
	switch v := n.(type) {
	case *ast.Text:
		txt := string(v.Segment.Value(d.source))
		d.collectPlainText(b, txt, !v.IsRaw())
		if v.HardLineBreak() || v.SoftLineBreak() {
			b.WriteByte(' ')
		}
	case *ast.String:
		d.collectPlainText(b, string(v.Value), !v.IsCode() && !v.IsRaw())
	case *ast.CodeSpan:
		var cb strings.Builder
		for ch := v.FirstChild(); ch != nil; ch = ch.NextSibling() {
			if t, ok := ch.(*ast.Text); ok {
				cb.Write(t.Segment.Value(d.source))
			}
		}
		txt := strings.ReplaceAll(strings.ReplaceAll(cb.String(), "\r\n", " "), "\r", " ")
		txt = strings.ReplaceAll(txt, "\n", " ")
		b.WriteString(d.restoreCodeLiteral(txt))
	case *ast.RawHTML:
	default:
		for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
			d.collectPlain(b, ch)
		}
	}
}

// restoreCodeLiteral 只读还原代码字面值内的冻结占位符（保留定界符与标签），
// 跳过双语范围标记且不修改任何统计状态。
func (d *Document) restoreCodeLiteral(s string) string {
	if !strings.Contains(s, "⟦M") {
		return s
	}
	return renderPhRe.ReplaceAllStringFunc(s, func(key string) string {
		if _, marker := d.pairs[key]; marker {
			return ""
		}
		if raw, ok := d.spans[key]; ok {
			return d.restoreCodeLiteral(raw)
		}
		return key
	})
}

func (d *Document) collectPlainText(b *strings.Builder, s string, decodeMD bool) {
	writePlain := func(chunk string) {
		if decodeMD {
			chunk = DecodeMarkdownText(chunk)
		}
		b.WriteString(chunk)
	}
	pos := 0
	for pos < len(s) {
		loc := renderPhRe.FindStringIndex(s[pos:])
		if loc == nil {
			writePlain(s[pos:])
			break
		}
		writePlain(s[pos : pos+loc[0]])
		key := s[pos+loc[0] : pos+loc[1]]
		if _, marker := d.pairs[key]; marker {
		} else if raw, ok := d.spans[key]; ok {
			if _, inner, isSup := UnwrapSupSubSpan(raw); isSup {
				d.collectPlainText(b, inner, false)
			} else if IsMathSpan(raw) {
				_, tex := d.TeXNoStats(raw)
				b.WriteString(tex)
			}
		} else {
			writePlain(key)
		}
		pos += loc[1]
	}
}

// DecodeMarkdownText 复现 Goldmark HTML 渲染器对普通文本节点的单遍还原语义：
// 处理反斜杠标点转义、HTML 命名实体、数字字符引用及 NUL→U+FFFD 替换（保持 \&amp; → &amp;，避免二次反转义）。
func DecodeMarkdownText(s string) string {
	if !strings.ContainsAny(s, "\\&\x00") {
		return s
	}
	src := []byte(s)
	limit := len(src)
	var out strings.Builder
	out.Grow(limit)
	escaped := false
	n := 0
	for i := 0; i < limit; i++ {
		c := src[i]
		if escaped && gmutil.IsPunct(c) {
			out.Write(src[n : i-1])
			n = i
			escaped = false
			continue
		}
		if c == '\x00' {
			out.Write(src[n:i])
			out.WriteRune('\uFFFD')
			n = i + 1
			escaped = false
			continue
		}
		if c == '&' {
			pos := i
			next := i + 1
			if next < limit && src[next] == '#' {
				nnext := next + 1
				if nnext < limit {
					nc := src[nnext]
					if nc == 'x' || nc == 'X' {
						start := nnext + 1
						end, ok := gmutil.ReadWhile(src, [2]int{start, limit}, gmutil.IsHexDecimal)
						if ok && end < limit && src[end] == ';' && end-start < 7 {
							v, _ := strconv.ParseUint(string(src[start:end]), 16, 32)
							out.Write(src[n:pos])
							out.WriteRune(gmutil.ToValidRune(rune(v)))
							n = end + 1
							i = end
							escaped = false
							continue
						}
					} else if nc >= '0' && nc <= '9' {
						start := nnext
						end, ok := gmutil.ReadWhile(src, [2]int{start, limit}, gmutil.IsNumeric)
						if ok && end < limit && end-start < 8 && src[end] == ';' {
							v, _ := strconv.ParseUint(string(src[start:end]), 10, 32)
							out.Write(src[n:pos])
							out.WriteRune(gmutil.ToValidRune(rune(v)))
							n = end + 1
							i = end
							escaped = false
							continue
						}
					}
				}
			} else {
				start := next
				end, ok := gmutil.ReadWhile(src, [2]int{start, limit}, gmutil.IsAlphaNumeric)
				if ok && end < limit && src[end] == ';' {
					if ent, found := gmutil.LookUpHTML5EntityByName(string(src[start:end])); found {
						out.Write(src[n:pos])
						out.Write(ent.Characters)
						n = end + 1
						i = end
						escaped = false
						continue
					}
				}
			}
		}
		if c == '\\' {
			escaped = true
			continue
		}
		escaped = false
	}
	if n < limit {
		out.Write(src[n:])
	}
	return out.String()
}

// restore 把单个冻结区段还原为 HTML（代码块/ KaTeX 占位 span/上下标）。
// 入口先还原冻结前转义的 \$：冻结发生在 \$→占位符替换之后，冻结区捕获
// 的内容里残留 NUL+"ESC"+NUL 标记，不还原会以乱码进导出 HTML。
// IsProseSupSubContent 判别冻结上下标内部是否属于散文级误包：将内嵌公式占位符折算为单符号宽度，
// 避免多公式角标因占位符编码长度误触散文解包上限。
func (d *Document) IsProseSupSubContent(content string) bool {
	if !strings.Contains(content, "⟦M") {
		return repair.IsProseSupSub(content)
	}
	if !repair.IsProseSupSub(content) {
		return false
	}
	var measure func(s string) string
	measure = func(s string) string {
		if !strings.Contains(s, "⟦M") {
			return s
		}
		return renderPhRe.ReplaceAllStringFunc(s, func(key string) string {
			if _, marker := d.pairs[key]; marker {
				return ""
			}
			raw, ok := d.spans[key]
			if !ok {
				return key
			}
			if _, inner, isSup := UnwrapSupSubSpan(raw); isSup {
				return measure(inner)
			}
			if IsMathSpan(raw) {
				return "x"
			}
			return ""
		})
	}
	return repair.IsProseSupSub(measure(content))
}

func (d *Document) restore(raw string) string {
	if IsFencedCodeSpan(raw) {
		_, code := UnpackFencedCode(raw)
		return "<pre><code>" + html.EscapeString(code) + "</code></pre>"
	}
	// 上下标白名单回填：只放行标签名本身，内容整体 HTML 转义——
	// 源 MD 混入的 <script> 等只会以纯文本出现，CSP/安全姿态不变。
	// 内容里可能还嵌着内层公式的占位符（⟦Mn⟧ 不在转义范围），外层
	// 先还原、内层数学由恢复循环的下一轮处理。
	// 散文级内容（与 repair.IsProseSupSub 同判据）去标签保留纯文本：
	// 这是最后一道网——翻译输出/旧归档 md 里的整句 sup/sub 不在此处拦截，就会排成小号下标。
	if open, content, ok := UnwrapSupSubSpan(raw); ok {
		closeTag := "</sup>"
		if open == "<sub>" {
			closeTag = "</sub>"
		}
		if d.IsProseSupSubContent(content) {
			return html.EscapeString(content)
		}
		return open + html.EscapeString(content) + closeTag
	}
	display, tex := d.TeX(raw)
	if strings.TrimSpace(tex) == "" {
		return ""
	}
	class := "ktx"
	if display {
		class = "ktx-disp"
	}
	return `<span class="` + class + `" data-tex="` + html.EscapeString(tex) + `"></span>`
}

// firstH1Re 匹配 MD 开头（允许前导空行）的一级标题。
var firstH1Re = regexp.MustCompile(`\A\s*#\s+(.+)`)

// HasCoverH1 报告封面标题是否来自文档开头提取的一级标题（而非文件名兜底）。
func (d *Document) HasCoverH1() bool { return d.hasCoverH1 }

// SpanCount 返回文档中冻结的区段占位符总数（含公式、代码块、上下标，不含双语标记）。
func (d *Document) SpanCount() int {
	n := 0
	for k := range d.spans {
		if _, marker := d.pairs[k]; !marker {
			n++
		}
	}
	return n
}

// TeXStats 返回当前文档经 TeX 清洗后的规则命中明细与受影响公式数。
func (d *Document) TeXStats() (TexFixStats, int) {
	if d.fx == nil {
		return nil, 0
	}
	cp := make(TexFixStats, len(d.fx.stats))
	for k, v := range d.fx.stats {
		cp[k] = v
	}
	return cp, d.fx.affected
}

// Tree 返回冻结后解析出的文档树。文本里的 ⟦Mn⟧ 是占位符，用 Span、IsMarker 查。
func (d *Document) Tree() ast.Node { return d.tree }

// Source 返回解析文档树时用的源文本（占位符形式）；文档树的文本段按下标引用它。
func (d *Document) Source() []byte { return d.source }

// Span 返回占位符 key 对应的冻结区段原文：公式含定界符，代码块含围栏行，上下标含标签。
// ok 为假时 key 不是冻结区段：可能是双语范围标记（见 IsMarker），
// 也可能是正文里原本就有的同类字样。
func (d *Document) Span(key string) (raw string, ok bool) {
	if _, marker := d.pairs[key]; marker {
		return "", false
	}
	raw, ok = d.spans[key]
	if !ok {
		return "", false
	}
	return raw, true
}

// IsMarker 报告 key 是否是双语范围标记的占位符。
func (d *Document) IsMarker(key string) bool {
	_, ok := d.pairs[key]
	return ok
}
