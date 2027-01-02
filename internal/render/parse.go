package render

import (
	"bytes"
	"encoding/base64"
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
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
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

	TableAudit        TableAudit
	FigureWarnings    []string
	hasCoverH1        bool
	fallbackTitle     string            // Options.Title 去掉首尾空白；当封面 H1 全由被过滤原始标签组成时作为安全回退
	md                string            // 解析前的输入，渲染失败时原样输出
	gm                goldmark.Markdown // 解析与渲染用同一份配置
	tree              ast.Node
	coverDoc          *Document // 缓存封面标题子文档，统一参与引用/标签索引且不重复解析
	source            []byte
	numbering         map[string]string // 有前后编号佐证的公式修复，不覆盖原文
	spans             map[string]string // 占位符 → 冻结区段原文
	pairs             map[string]string // 占位符 → 双语范围标记
	fx                *texFixer         // 公式清洗及其命中统计
	tablePlans        map[*extast.Table]*TablePlan
	tableCaptionNodes map[ast.Node]bool
	keepNext          map[ast.Node]bool
	htmlRowMeta       map[ast.Node]htmlRowRenderMeta
	htmlCellMeta      map[*extast.TableCell]htmlCellRenderMeta
	// omittedSpans 是随原始 HTML 的 script/style/textarea/title 正文一起被删除的冻结占位符，
	// 经 OmittedSpans 交给调用方在冻结/还原核对时核销。
	omittedSpans map[string]bool
}

// Parse 是共用前端的入口：取封面标题，把公式、代码、上下标与双语范围标记冻结成
// 占位符，再解析成文档树（图片路径已改成相对于文档页面的形式）。调用方按各自路线
// 使用返回的 Document（若文档含封面一级标题，会单独解析一次封面小树；若触发宽表拓宽，
// 会按修整后的 Markdown 源重新解析一次）。
func Parse(md string, opt Options) *Document {
	md = strings.TrimPrefix(md, "\xEF\xBB\xBF")
	fallback := strings.TrimSpace(opt.Title)
	d := &Document{Title: fallback, fallbackTitle: fallback, fx: &texFixer{stats: TexFixStats{}}}
	// 封面标题优先取 MD 自身的一级标题（译文的真实标题），并从正文移除避免与 doc-title 重复；
	// 没有一级标题才退回文件名。若文首为双语起始标记，需先暂存到 pairPrefix 再匹配封面 H1，
	// 随后用空行拼回正文开头，避免标记阻断 H1 识别或被并入普通段落。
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
				md = strings.TrimLeft(md[m[1]:], "\r\n")
			}
		}
	}
	d.parse(pairPrefix + md)
	if d.hasCoverH1 && d.Title != "" {
		sub := &Document{fx: d.fx}
		sub.parse("# " + d.Title)
		d.coverDoc = sub
	}
	d.indexLabels()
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

// IsDisplayMathSpan 识别 $$…$$、\[…\] 和完整的独立数学环境。
func IsDisplayMathSpan(raw string) bool {
	return strings.HasPrefix(raw, "$$") || strings.HasPrefix(raw, `\[`) || strings.HasPrefix(raw, `\begin{`)
}

// IsMathSpan 报告冻结区段是否为数学公式（$$…$$、$…$、\[…\]、\(…\) 或独立数学环境 \begin{...}）。
func IsMathSpan(raw string) bool {
	return IsDisplayMathSpan(raw) || strings.HasPrefix(raw, "$") || strings.HasPrefix(raw, `\(`)
}

// stripMathModeNestedDelims 仅剥离数学模式里多余的 \( \)（如部分上游解析结果偶发在 $...$ 内再套一层 \(...\)），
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

// parse：跳过代码区段并单趟冻结数学公式、上下标、顶层围栏代码与双语范围标记 → goldmark 解析。
// 冻结区段以占位符进入文档树，原文记在 spans、pairs 里；fx 为 nil 时只清洗不统计。
func (d *Document) parse(md string) {
	freezeMap := map[string]string{}
	var numbered []string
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
		if IsDisplayMathSpan(s) && strings.Contains(s, `\tag`) {
			numbered = append(numbered, s)
		}
		return key
	}
	add := func(s string) string {
		if hasSentinel && strings.Contains(s, "⟦M") && renderPhRe.MatchString(s) {
			return s
		}
		return freezeSpan(s)
	}
	pairKeys := map[string]string{}
	text := repair.FreezeMarkdown(md, add, freezeSpan, pairKeys)

	gm := goldmark.New(
		goldmark.WithExtensions(extension.Table),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(renderer.WithNodeRenderers(gmutil.Prioritized(newLitTableHTMLRenderer(d), 100))),
	)
	// 不开 gmhtml.WithUnsafe()：默认配置会省略源 Markdown 里的原始 HTML
	// （<script>、<img onerror> 等），替换为 <!-- raw HTML omitted --> 注释。
	// 数学/代码回填发生在转换之后、由本包自行拼接可信 HTML，不依赖原始 HTML 透传。
	source := []byte(text)
	source = separateLitTableMetadataComments(source)
	var preAudit TableAudit
	source, preAudit = precheckMarkdownTableBudget(source)
	doc := gm.Parser().Parse(gmtext.NewReader(source))
	var widenAudit TableAudit
	if !preAudit.Incomplete {
		source, widenAudit = widenTables(doc, source)
		if widenAudit.Widened > 0 && !widenAudit.Incomplete {
			doc = gm.Parser().Parse(gmtext.NewReader(source))
			_, check := widenTables(doc, source)
			widenAudit.Incomplete = check.Incomplete || check.Widened > 0
		}
	}
	d.TableAudit = mergeTableAudits(preAudit, widenAudit)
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
	// 原始 HTML 的脚本/样式正文在这里删除：要在树定稿之后、任何遍历之前。
	d.dropRawTextBodies()
	d.numbering = resolveNumbering(numbered)
	d.resolveTableMetadata()
	d.markFigureAndCaptionKeeps()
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

// TeX 是公式的清洗入口：把冻结的公式（含定界符）变成交给排版引擎的 TeX 源，
// display 为真表示行间公式。依次执行引用解析（resolveRefs）、嵌套定界符/粗体改写与
// texfix 窄清洗（含科学命令展开），命中计入本文档统计。
// 编号修复在整篇解析时确定，清洗结果与调用顺序无关；
// 每条公式只调用一次，统计才与成品里的公式对应。
func (d *Document) TeX(raw string) (display bool, tex string) {
	if corrected, ok := d.numbering[raw]; ok {
		if d.fx == nil {
			return cleanTeXSpan(corrected, nil)
		}
		before := d.fx.affected
		display, tex = cleanTeXSpan(corrected, d.fx)
		if d.fx.affected == before {
			d.fx.affected++
		}
		if d.fx.stats == nil {
			d.fx.stats = TexFixStats{}
		}
		d.fx.stats["按连续编号修复重复前缀"]++
		return display, tex
	}
	return cleanTeXSpan(raw, d.fx)
}

// TeXNoStats 仅按与 TeX 相同的规则清洗公式但不计入统计（供纯文本元数据提取使用，避免重复计数）。
func (d *Document) TeXNoStats(raw string) (display bool, tex string) {
	if corrected, ok := d.numbering[raw]; ok {
		raw = corrected
	}
	if d.fx != nil && len(d.fx.labels) > 0 {
		return cleanTeXSpan(raw, &texFixer{labels: d.fx.labels})
	}
	return cleanTeXSpan(raw, nil)
}

func unwrapTeX(raw string) (display bool, tex string) {
	if strings.Contains(raw, "\x00ESC\x00") {
		raw = strings.ReplaceAll(raw, "\x00ESC\x00", `\$`)
	}
	switch {
	case strings.HasPrefix(raw, `\begin{`):
		display = true
		tex = raw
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
	return display, tex
}

func cleanTeXSpan(raw string, fx *texFixer) (display bool, tex string) {
	display, tex = unwrapTeX(raw)
	if strings.TrimSpace(tex) == "" {
		return display, tex
	}
	if fx != nil {
		tex = fx.resolveRefs(tex, display)
	}
	tex = stripMathModeNestedDelims(rewriteBoldCmds(tex))
	tex = fx.fix(tex)
	if fx != nil && strings.TrimSpace(tex) != "" {
		fx.audit.Formulas++
	}
	return display, tex
}

// CoverDocument 返回封面一级标题的解析小树，共享正文的标签索引与公式统计器，但占位符空间独立。
// 当 coverDoc 尚未预先生成时按需解析 "# " + Title（不重新建立编号修复或正文标签索引）。
func (d *Document) CoverDocument() *Document {
	if d.coverDoc != nil {
		return d.coverDoc
	}
	sub := &Document{fx: d.fx}
	sub.parse("# " + d.Title)
	return sub
}

var coverH1OuterRe = regexp.MustCompile(`(?s)\A<h1[^>]*>(.*)</h1>\z`)

// coverHTMLAndPlain 复用正文的安全行内解析、渲染与公式清洗链输出封面标题的安全 HTML 与纯文本元数据。
// 以 ATX 一级标题（"# " + Title）解析，避免 "1. 引言" 或 "- 概述" 被误解析成列表；
// 共享当前文档的 d.fx 清洗统计器，确保封面公式只计数一次；不开 WithUnsafe，原始 HTML 与危险链接按正文同策略过滤。
func (d *Document) coverHTMLAndPlain() (coverHTML, coverPlain string, rawOmitted int) {
	sub := d.CoverDocument()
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
		if rawOmitted > 0 {
			// H1 全部由被省略的原始 HTML/脚本正文构成时，不得把未净化的原始 H1 文本回退进 <title>，
			// 同时清空 coverHTML，避免在网页/PDF 中渲染出空白 <h1 class="doc-title">（与 Typst 路线一致）。
			coverPlain = d.fallbackTitle
			coverHTML = ""
		} else {
			coverPlain = strings.TrimSpace(d.Title)
		}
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
	if s == "" {
		return
	}
	if !strings.Contains(s, "⟦M") {
		if decodeMD {
			s = DecodeMarkdownText(s)
		}
		b.WriteString(s)
		return
	}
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
			if raw == "<br>" {
				b.WriteByte(' ')
			} else if _, inner, isSup := UnwrapSupSubSpan(raw); isSup {
				d.collectPlainText(b, inner, false)
			} else if v, ok := d.ReferenceText(raw, false); ok {
				b.WriteString(v)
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
			if v, ok := d.ReferenceText(raw, false); ok {
				return v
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
	if v, ok := d.ReferenceText(raw, true); ok {
		return html.EscapeString(v)
	}
	if raw == "<br>" {
		return "<br>"
	}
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
	defaultRaw := "$" + tex + "$"
	if display {
		class = "ktx-disp"
		defaultRaw = "$$" + tex + "$$"
	}
	rawAttr := ""
	if raw != "" && raw != defaultRaw {
		rawAttr = ` data-raw-b64="` + base64.StdEncoding.EncodeToString([]byte(raw)) + `"`
	}
	return `<span class="` + class + `" data-tex="` + html.EscapeString(tex) + `"` + rawAttr + `></span>`
}

// firstH1Re 匹配 MD 开头（允许前导空行及 CommonMark 0–3 空格缩进，不匹配 >=4 空格/Tab 的缩进代码块）的一级标题。
var firstH1Re = regexp.MustCompile(`\A(?:[ \t]*\r?\n)* {0,3}#\s+(.+)`)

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
