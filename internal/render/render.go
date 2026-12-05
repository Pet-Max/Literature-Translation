// Package render 把译文 Markdown 组装成学术排版的 HTML（KaTeX 渲染公式）。
//
// 数学公式（$…$ / $$…$$）在交给 goldmark 之前先替换为 ⟦Mn⟧ 占位符，
// 防止 Markdown 解析器把公式里的 *、_、& 等符号当作语法；HTML 生成后
// 再以 KaTeX 定界符 \( … \) / \[ … \] 原样回填（内容做 HTML 转义，
// 浏览器解码后 KaTeX 收到原始 LaTeX；回填前公式 TeX 先经 texfix.go
// 的窄清洗修复损伤，规则与门禁见该文件头注释）。
package render

import (
	"embed"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"
)

//go:embed assets
var Assets embed.FS

// AssetsSub 返回 assets 子文件系统（导出模块挂到 /assets/ 路由）。
func AssetsSub() fs.FS {
	sub, err := fs.Sub(Assets, "assets")
	if err != nil {
		panic(err) // 编译期已保证存在
	}
	return sub
}

// RelativeImageURL 将旧式文档根路径转为相对于文档页面的 URL。
// 资源校验与 Markdown 渲染必须使用同样的转换；协议相对的外部 URL 不变。
func RelativeImageURL(src string) string {
	if strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "//") {
		return "./" + src[1:]
	}
	return src
}

// Options 控制最终 HTML 组装。
type Options struct {
	Title        string // 文档标题（取文件名）
	NoCoverTitle bool   // 保留开头的一级标题在正文中，不生成封面标题
	FontCSS      string // 正文 font-family 声明
	UserFontCSS  string // 用户导入字体的 @font-face 片段（空=无）
	EnBg         string // 双语对照英文引用块配色预设键，空或 paper=默认米白
	ZhBg         string // 中文正文纸色/墨色预设键，空或 paper=默认白底黑字
	TOC          bool   // 是否生成目录
	TwoColumn    bool   // 双栏排版
}

// Build 把 Markdown 转为完整可打印的 HTML 文档（不含 KaTeX 脚本挂载）。
func Build(md string, opt Options) string {
	html, _ := BuildWithStats(md, opt)
	return html
}

// BuildStats 排版构建的清洗统计：Fixes 为规则命中明细（次数口径），
// Affected 为命中过至少一条规则的公式数（公式口径），RawHTMLOmitted 为
// 被 goldmark 安全转义过滤掉的原始 HTML 块数量。
type BuildStats struct {
	Fixes          TexFixStats
	Affected       int
	RawHTMLOmitted int
}

// BuildWithStats 同 Build，但额外返回 TeX 清洗统计。
// 透明性：自动修复必须可观察——干净文档应当零命中，干净书大量命中
// 即暴露管线自身出了损伤。
func BuildWithStats(md string, opt Options) (string, BuildStats) {
	fx := &texFixer{stats: TexFixStats{}}
	// 封面标题优先取 MD 自身的一级标题（译文的真实标题），
	// 并从正文移除避免与 doc-title 重复；没有一级标题才退回文件名。
	// 整份文档只解析一次；打印分段从生成后的 HTML 拆分，不重新提取章标题。
	// 双语范围标记不参与标题识别，但仍须保留在正文里。
	pairPrefix := ""
	if trimmed := strings.TrimLeft(md, "\r\n"); strings.HasPrefix(trimmed, markdownmeta.BilingualStart+"\n") || strings.HasPrefix(trimmed, markdownmeta.BilingualStart+"\r\n") {
		pairPrefix = markdownmeta.BilingualStart + "\n\n"
		md = strings.TrimLeft(strings.TrimPrefix(trimmed, markdownmeta.BilingualStart), "\r\n")
	}
	title := strings.TrimSpace(opt.Title)
	if !opt.NoCoverTitle {
		if m := firstH1Re.FindStringSubmatchIndex(md); m != nil {
			if t := strings.TrimSpace(md[m[2]:m[3]]); t != "" {
				title = t
				md = strings.TrimLeft(md[m[1]:], "\n")
			}
		}
	}
	body := markdownToHTML(pairPrefix+md, fx)
	rawOmitted := strings.Count(body, "<!-- raw HTML omitted -->")
	toc := ""
	if opt.TOC {
		toc = buildTOC(body)
	}

	twoCol := ""
	if opt.TwoColumn {
		twoCol = ".content{columns:2;column-gap:2.2em}"
	}
	quoteCSS := enQuoteCSS(opt.EnBg) + "\n" + zhBodyCSS(opt.ZhBg)
	font := opt.FontCSS
	if strings.TrimSpace(font) == "" {
		font = `"Microsoft YaHei", sans-serif`
	}
	title = html.EscapeString(title)

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n")
	// CSP：只放行本地资源与内联样式（<style> 块与 KaTeX 的行内字号）。
	// 脚本一律外链自 /assets，源 Markdown 的原始 HTML 已被 goldmark
	// 默认转义——即使译文混入恶意标签也只剩纯文本。
	b.WriteString(`<meta http-equiv="Content-Security-Policy" content="default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'">` + "\n")
	b.WriteString("<title>" + title + "</title>\n")
	b.WriteString(`<link rel="stylesheet" href="/assets/katex/katex.min.css">` + "\n")
	// 霞鹜文楷随软件内嵌（unicode-range 切片按需加载）：
	// 任何机器上正文/标题都命中 "LXGW WenKai"，不再回退到系统字体
	b.WriteString(`<link rel="stylesheet" href="/assets/lxgw/lxgwwenkai-regular.css">` + "\n")
	b.WriteString(`<link rel="stylesheet" href="/assets/lxgw/lxgwwenkai-bold.css">` + "\n")
	// 公式横线减细：Chromium/WebView2 打印会把 KaTeX 默认 0.75pt 横线取整得偏粗，视觉上
	// 明显重于 LaTeX 标准（0.476pt）。scaleY(0.6) 实测压到 ~0.45pt
	// 该样式仅调整横线视觉厚度。
	b.WriteString("<style>\n" + css + "\n" + twoCol + "\n" + quoteCSS +
		"\n.mfrac .frac-line,.overline .overline-line{transform:scaleY(0.6);transform-origin:bottom}" +
		"\nbody{font-family:" + font + "}\n" + opt.UserFontCSS + "\n</style>\n")
	b.WriteString("</head>\n<body>\n")
	if title != "" && !opt.NoCoverTitle {
		b.WriteString("<h1 class=\"doc-title\">" + title + "</h1>\n")
	}
	if toc != "" {
		b.WriteString("<nav class=\"toc\"><div class=\"toc-head\">目录</div>\n" + toc + "</nav>\n")
	}
	b.WriteString("<article class=\"content\">\n" + body + "\n</article>\n")
	b.WriteString(scriptTag)
	b.WriteString("</body>\n</html>\n")
	return b.String(), BuildStats{Fixes: fx.stats, Affected: fx.affected, RawHTMLOmitted: rawOmitted}
}

// 渲染占位符使用 U+27E6/U+27E7，编号空间独立于翻译引擎。
var (
	fenceRe        = regexp.MustCompile("(?ms)^(?:```|~~~)[^\n]*\n.*?^(?:```|~~~)")
	dispRe         = regexp.MustCompile(`(?s)\$\$.+?\$\$`)
	inlineRenderRe = regexp.MustCompile(`\$[^$\n]+?\$`)
	renderPhRe     = regexp.MustCompile(`⟦M\d+⟧`)
	escDollar      = strings.NewReplacer(`\$`, "\x00ESC\x00")
	unescape       = strings.NewReplacer("\x00ESC\x00", `\$`)
)

// 上下标（MinerU 用行内 HTML 表达：作者角标 <sup>2</sup>、化学式
// <sub>2</sub>）。goldmark 默认把原始 HTML 换成 <!-- raw HTML omitted -->
// 注释，标签剥掉后 "x²" 退化成 "x2"——与公式同构的冻结-回填通道放行
// 这两个标签，回填时内容整体转义，不放宽 Unsafe（见 restoreMath）。
var (
	supRe = regexp.MustCompile(`<sup>(.*?)</sup>`)
	subRe = regexp.MustCompile(`<sub>(.*?)</sub>`)
)

// boldCmdRe 把 \pmb / \bm（KaTeX 里是微弱的 text-shadow 假粗体）统一改写为
// \boldsymbol（真粗体数学字形）。向量粗体承载语义（向量 vs 标量），
// 假粗体在打印 PDF 里几乎不可见，等于把语义弄丢。
var boldCmdRe = regexp.MustCompile(`\\(?:pmb|bm)\b`)

// nestedMathDelimRe 剥离公式内嵌套的 \( \)：MinerU 偶发把定界符写进
// \tag 参数（如 \tag{\(\sigma_{11}(t)\)}），KaTeX 解析不了会让整条
// 公式变红字/裸文本；在已是数学模式的上下文里 \( \) 本就无意义。
var nestedMathDelimRe = regexp.MustCompile(`\\[()]`)

// quotePrefixRe 匹配行首引用标记；`(?:…)+` 兼容多层（英文原文自带引用块
// 时，双语拼装会再包一层变成「> > 」）。
var quotePrefixRe = regexp.MustCompile(`^(?:>[ \t]*)+`)

// stripQuotePrefix 仅当行间公式捕获段内所有内部行都以引用标记开头（即
// 整段处于双语对照拼出的引用块内）时，剥掉每行行首的引用标记——否则它们
// 会混进 TeX 源码，被 KaTeX 当关系符号画进公式（双语导出公式两端多出
// 「>」的根因）。混合型 TeX（部分行首恰为 >，如单独成行的不等式）不满足
// 全量条件，原样保留。首行从 $$ 起（捕获边界决定），其行首引用标记留在
// md 里交给 goldmark 解析引用块。
func stripQuotePrefix(s string) string {
	lines := strings.Split(s, "\n")
	for _, ln := range lines[1:] {
		if !quotePrefixRe.MatchString(ln) {
			return s
		}
	}
	for i, ln := range lines[1:] {
		lines[i+1] = quotePrefixRe.ReplaceAllString(ln, "")
	}
	return strings.Join(lines, "\n")
}

// markdownToHTML：冻结数学/代码/上下标 → goldmark → 回填（KaTeX 定界符）。
// fx 承接公式清洗命中统计，nil 安全。
func markdownToHTML(md string, fx *texFixer) string {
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

	// \$ 不是定界符，临时替换避免干扰匹配
	text := escDollar.Replace(md)
	// 冻结顺序：围栏代码 → 行间公式 → 行内公式 → 上下标（先长后短）。
	// 已含占位符的匹配不再冻结（如 $$…$$ 夹住代码围栏时，那不是公式，
	// 嵌套冻结曾让回填顺序错乱、占位符以字面量泄漏进正文）。
	// 上下标冻结不能用 add：内含公式的 <sub>$…$</sub> 已持有占位符，
	// 跳过会让 goldmark 剥掉标签；此处允许嵌套，回填先外后内自然解开。
	// 行间公式捕获段先经 stripQuotePrefix 剥除双语对照引用块的行首标记
	// （围栏正则锚定行首，带前缀本就不命中，无需处理）。
	text = fenceRe.ReplaceAllStringFunc(text, add)
	// 仅放行本项目的两个完整注释标记；代码围栏已冻结，其他原始 HTML 仍由
	// goldmark 过滤。标记独立成段，避免产生不平衡的 HTML 容器。
	pairKeys := map[string]string{}
	text = pairMarkerRe.ReplaceAllStringFunc(text, func(raw string) string {
		marker := strings.TrimSpace(raw)
		key := freezeSpan(marker)
		pairKeys[key] = marker
		return "\n\n" + key + "\n\n"
	})
	text = dispRe.ReplaceAllStringFunc(text, func(s string) string { return add(stripQuotePrefix(s)) })
	text = replaceInlineMathRender(text, add)
	text = supRe.ReplaceAllStringFunc(text, freezeSpan)
	text = subRe.ReplaceAllStringFunc(text, freezeSpan)
	text = unescape.Replace(text)

	gm := goldmark.New(
		goldmark.WithExtensions(extension.Table),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	// 不开 gmhtml.WithUnsafe()：默认配置会把源 Markdown 里的原始 HTML
	// （<script>、<img onerror> 等）转义成纯文本。数学/代码回填发生在
	// 转换之后、由本包自己拼接可信 HTML，不依赖 raw pass-through。
	var buf strings.Builder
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
	if err := gm.Renderer().Render(&buf, source, doc); err != nil {
		return "<pre>" + html.EscapeString(md) + "</pre>"
	}
	out := buf.String()
	for key, marker := range pairKeys {
		out = strings.ReplaceAll(out, "<p>"+key+"</p>", marker)
	}

	// 正则单趟线性回填（外层 sup/sub 内含公式时最多补扫一趟），保持与文档长度和
	// 公式总数呈线性时间复杂度，避免长文档场景下的 O(N²) 退化。
	for pass := 0; pass < 4 && strings.Contains(out, "⟦M"); pass++ {
		changed := false
		out = renderPhRe.ReplaceAllStringFunc(out, func(key string) string {
			if raw, ok := freezeMap[key]; ok {
				changed = true
				return restoreMath(key, raw, fx)
			}
			return key
		})
		if !changed {
			break
		}
	}
	return out
}

var pairMarkerRe = regexp.MustCompile("(?m)^[ \\t]*(?:" + regexp.QuoteMeta(markdownmeta.BilingualStart) + "|" + regexp.QuoteMeta(markdownmeta.BilingualEnd) + ")[ \\t]*\\r?$")

// replaceInlineMathRender 在跳过货币符号误匹配后逐个冻结行内公式。
func replaceInlineMathRender(text string, sub func(string) string) string {
	var b strings.Builder
	pos := 0
	for pos < len(text) {
		loc := inlineRenderRe.FindStringIndex(text[pos:])
		if loc == nil {
			b.WriteString(text[pos:])
			break
		}
		start, end := pos+loc[0], pos+loc[1]
		if isCurrencyPairRender(text, start, end) {
			b.WriteString(text[pos : end-1])
			pos = end - 1
			if pos <= start {
				pos = start + 1
			}
			continue
		}
		b.WriteString(text[pos:start])
		b.WriteString(sub(text[start:end]))
		pos = end
	}
	return b.String()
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

// restoreMath 把单个冻结区段还原为 HTML（代码块/ KaTeX 占位 span/上下标）。
// 数学分支在拼接 data-tex 前先经 texfix 窄清洗（fx 为 nil 时只清洗不统计）。
// 入口先还原冻结前转义的 \$：冻结发生在 \$→占位符替换之后，冻结区捕获
// 的内容里残留 NUL+"ESC"+NUL 标记，不还原会以乱码进导出 HTML。
func restoreMath(key, raw string, fx *texFixer) string {
	raw = unescape.Replace(raw)
	if strings.HasPrefix(raw, "```") || strings.HasPrefix(raw, "~~~") {
		langAndCode := strings.TrimPrefix(strings.TrimPrefix(raw, "```"), "~~~")
		nl := strings.IndexByte(langAndCode, '\n')
		code := langAndCode
		if nl >= 0 {
			code = langAndCode[nl+1:]
		}
		// fenceRe 的匹配包含闭合围栏行，剥掉（否则代码块末尾显示 ```）
		for _, closer := range []string{"\n```", "\n~~~", "```", "~~~"} {
			code = strings.TrimSuffix(code, closer)
			code = strings.TrimRight(code, " \t")
		}
		return "<pre><code>" + html.EscapeString(strings.TrimSuffix(code, "\n")) + "</code></pre>"
	}
	// 上下标白名单回填：只放行标签名本身，内容整体 HTML 转义——
	// 源 MD 混入的 <script> 等只会以纯文本出现，CSP/安全姿态不变。
	// 内容里可能还嵌着内层公式的占位符（⟦Mn⟧ 不在转义范围），外层
	// 先还原、内层数学由恢复循环的下一轮处理。
	// 散文级内容（repair.IsProseSupSub 同判据）去标签保留纯文本：
	// 这是最后一道网——翻译输出/旧归档 md 里的整句 sup/sub（LLM 把
	// 下标内容也译了等）不在此处拦截，就会排成小号下标。
	if strings.HasPrefix(raw, "<sup>") || strings.HasPrefix(raw, "<sub>") {
		open, close := "<sup>", "</sup>"
		if strings.HasPrefix(raw, "<sub>") {
			open, close = "<sub>", "</sub>"
		}
		content := strings.TrimSuffix(strings.TrimPrefix(raw, open), close)
		if repair.IsProseSupSub(content) {
			return html.EscapeString(content)
		}
		return open + html.EscapeString(content) + close
	}
	if strings.HasPrefix(raw, "$$") {
		tex := strings.TrimSuffix(strings.TrimPrefix(raw, "$$"), "$$")
		tex = nestedMathDelimRe.ReplaceAllString(boldCmdRe.ReplaceAllString(tex, `\boldsymbol`), "")
		return `<span class="ktx-disp" data-tex="` + html.EscapeString(fx.fix(tex)) + `"></span>`
	}
	tex := strings.TrimPrefix(raw, "$")
	tex = strings.TrimSuffix(tex, "$")
	tex = nestedMathDelimRe.ReplaceAllString(boldCmdRe.ReplaceAllString(tex, `\boldsymbol`), "")
	return `<span class="ktx" data-tex="` + html.EscapeString(fx.fix(tex)) + `"></span>`
}

var headingRe = regexp.MustCompile(`<h([1-3]) id="([^"]*)"[^>]*>(.*?)</h[1-3]>`)

// firstH1Re 匹配 MD 开头（允许前导空行）的一级标题。
var firstH1Re = regexp.MustCompile(`\A\s*#\s+(.+)`)

// buildTOC 从生成的 HTML 里抓 h1-h3 构建目录（缩进按层级）。无标题时返回空串。
func buildTOC(body string) string {
	matches := headingRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<ul>\n")
	for _, m := range matches {
		level := int(m[1][0] - '0')
		id, text := m[2], m[3]
		indent := ""
		switch level {
		case 1:
			indent = ` class="lv1"`
		case 2:
			indent = ` class="lv2"`
		default:
			indent = ` class="lv3"`
		}
		b.WriteString(`<li` + indent + `><a href="#` + id + `">` + text + `</a></li>` + "\n")
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// KaTeX 挂载脚本：全部外链（katex.min.js + render.js），渲染完成后
// 置 __ktxDone 供导出模块轮询。逻辑见 assets/katex/render.js。
const scriptTag = `<script src="/assets/katex/katex.min.js"></script>
<script src="/assets/katex/render.js"></script>
`

// enQuoteCSS 双语对照英文引用块的配色覆盖。键与前端设置页的色板一一对应；
// paper（默认米白）即 const css 里的默认值，无需覆盖。未知键一律回落默认，
// 手改配置文件填了预设外的值时不至于产出无样式引用块。
func enQuoteCSS(key string) string {
	switch key {
	case "cool":
		return "blockquote{background:#f0f4f7;color:#3e4c54}"
	case "teal":
		return "blockquote{background:#eef3f1;color:#2E5A57}"
	case "warm":
		return "blockquote{background:#f5f3ee;color:#4a4640}"
	case "none":
		return "blockquote{background:none}"
	default:
		return ""
	}
}

// zhBodyCSS 中文正文纸色/墨色覆盖：中文区没有独立容器，逐段上色会出斑马纹，
// 故整页纸色落在 body 上（PrintBackground 已开，PDF 同步）；墨色走 body color
// 继承到标题/目录文字，英文引用块有独立 color 不受影响。paper 为默认白底黑字，
// 不覆盖。色板键同样与前端一一对应。
func zhBodyCSS(key string) string {
	switch key {
	case "cream":
		return "body{background:#fafaf7;color:#4a4436}"
	case "cool":
		return "body{background:#f0f4f7;color:#33414e}"
	case "teal":
		return "body{background:#eef3f1;color:#1f4a44}"
	case "warm":
		return "body{background:#f5f3ee;color:#4e453a}"
	default:
		return ""
	}
}

const css = `
:root { --ink:#1e2320; --ink2:#555b55; --line:#d8dad2; --teal:#2E5A57; }
html { font-size:15px; }
body {
  color:var(--ink); line-height:1.75; margin:0;
}
.doc-title {
  font-size:1.55em; text-align:center; margin:0 0 .4em;
  letter-spacing:.02em;
}
.toc {
  border:1px solid var(--line); border-radius:6px; background:#fafaf7;
  padding:.7em 1.2em .8em; margin:0 auto 1.8em; max-width:44em;
}
.toc-head { font-weight:600; margin-bottom:.3em; color:var(--teal); }
.toc ul { list-style:none; margin:.2em 0; padding-left:0; }
.toc li { margin:.14em 0; }
.toc li.lv2 { padding-left:1.3em; }
.toc li.lv3 { padding-left:2.6em; font-size:.95em; color:var(--ink2); }
.toc a { color:inherit; text-decoration:none; }
.toc a:hover { color:var(--teal); text-decoration:underline; }
/* 44em ≈ A4 去页边距后的可排宽度（6.87in×96dpi/15px），屏幕与打印同宽，
   公式的宽度自适应结果在 printToPDF 重排版后依然成立 */
.content { max-width:44em; margin:0 auto; }
h1, h2, h3, h4, h5, h6 { line-height:1.35; margin:1.5em 0 .55em; }
h1, h2, h3, h4, h5, h6, strong, b { font-weight:700; }
.doc-title { font-weight:700; }
h1 { font-size:1.35em; } h2 { font-size:1.2em; } h3 { font-size:1.08em; }
p { margin:.55em 0; text-align:justify; }
blockquote {
  margin:.6em 0; padding:.35em 1em;
  color:var(--ink2); background:#fafaf7; border-radius:0 4px 4px 0;
  font-size:.94em;
}
blockquote p { margin:.25em 0; }
img { max-width:100%; display:block; margin:1em auto; }
@media print {
  img { max-height:8.8in; width:auto; height:auto; object-fit:contain; break-inside:avoid; }
  blockquote > :first-child { margin-top:0; }
  blockquote > :last-child { margin-bottom:0; }
}
table { border-collapse:collapse; margin:1em auto; font-size:.95em; }
th, td { border:1px solid var(--line); padding:.4em .8em; }
th { background:#f1f2ec; }
thead { display:table-header-group; }
.content { overflow-wrap:anywhere; }
pre, pre code { overflow-wrap:normal; }
.tbl-fit { font-size:.72em; }
.tbl-fit th, .tbl-fit td { padding:.15em .25em; }
pre {
  background:#f4f4ef; border:1px solid var(--line); border-radius:5px;
  padding:.7em 1em; overflow-x:auto; font-size:.88em;
}
code { font-family:Consolas, monospace; }
pre code { padding:0; background:none; }
/* 上标不撑大行距：作者角标密集的标题区，默认 sup 会把该行 line-height
   拉高，打印后与邻行疏密不均 */
sup, sub { line-height:0; }
.ktx { white-space:nowrap; }
.ktx-disp {
  display:block; text-align:center; margin:.7em 0;
  overflow-x:auto; overflow-y:hidden;
}
.katex { font-size:1.06em; }
.formula-error { color:#b42318; white-space:pre-wrap; }
.katex-display { margin:0; }
a { color:var(--teal); }
hr { border:none; border-top:1px solid var(--line); margin:1.6em 0; }
`

// AssetHandler 把嵌入的 katex/lxgw 资产以 /assets/ 前缀暴露，
// 供 GUI 预览与导出共用同一份字体与样式（同源预览）。
func AssetHandler() http.Handler {
	return http.StripPrefix("/assets/", http.FileServer(http.FS(AssetsSub())))
}
