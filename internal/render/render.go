// Package render 把译文 Markdown 组装成学术排版的 HTML（KaTeX 渲染公式）。
//
// 封面标题、冻结与解析是两条导出路线共用的前端，见 parse.go 的 Parse；
// 本文件把它解析出的文档渲染成完整的 HTML 页面。
//
// 数学公式（$…$ / $$…$$）在交给 goldmark 之前先替换为 ⟦Mn⟧ 占位符，
// 防止 Markdown 解析器把公式里的 *、_、& 等符号当作语法；HTML 生成后
// 再以 `<span class="ktx|ktx-disp" data-tex="..."></span>` 占位元素回填（内容做 HTML 属性转义，
// 前端脚本读取 data-tex 交给 KaTeX 渲染；回填前公式 TeX 先经 texfix.go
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

// BuildStats 排版构建的完整统计：Scientific/RestrictedFormulas 为科学命令与受限命令审计，
// TableAudit/FigureWarnings 为表格与图文防拆散告警，Fixes/Affected 为 TeX 窄清洗命中明细与公式数，
// RawHTMLOmitted 为正文及封面片段中被 goldmark 默认安全配置省略的原始 HTML 数量。
type BuildStats struct {
	Scientific         ScientificAudit
	RestrictedFormulas int
	TableAudit         TableAudit
	FigureWarnings     []string
	Fixes              TexFixStats
	Affected           int
	RawHTMLOmitted     int
}

// BuildWithStats 同 Build，但额外返回 TeX 清洗统计。
// 透明性：自动修复必须可观察——干净文档应当零命中，干净书大量命中
// 即暴露管线自身出了损伤。
func BuildWithStats(md string, opt Options) (string, BuildStats) {
	doc := Parse(md, opt)
	body := doc.html()
	var titleMeta, coverHTML string
	coverRawOmitted := 0
	if !opt.NoCoverTitle && doc.HasCoverH1() && doc.Title != "" {
		var coverPlain string
		coverHTML, coverPlain, coverRawOmitted = doc.coverHTMLAndPlain()
		titleMeta = html.EscapeString(coverPlain)
	} else {
		titleMeta = html.EscapeString(doc.Title)
		coverHTML = titleMeta
	}
	stats := BuildStats{Scientific: doc.ScientificAudit(), RestrictedFormulas: doc.RestrictedFormulas(), TableAudit: doc.TableAudit, FigureWarnings: doc.FigureWarnings, Fixes: doc.fx.stats, Affected: doc.fx.affected, RawHTMLOmitted: strings.Count(body, "<!-- raw HTML omitted -->") + coverRawOmitted}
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

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n")
	// CSP：只放行本地资源与内联样式（<style> 块与 KaTeX 的行内字号）。
	// 脚本一律外链自 /assets，源 Markdown 的原始 HTML 默认被 goldmark 省略为注释。
	b.WriteString(`<meta http-equiv="Content-Security-Policy" content="default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'">` + "\n")
	b.WriteString("<title>" + titleMeta + "</title>\n")
	b.WriteString(`<link rel="stylesheet" href="/assets/katex/katex.min.css">` + "\n")
	// 霞鹜文楷随软件内嵌（unicode-range 切片按需加载），
	// 供选择 lxgw 预设时在 WebView2/浏览器路线直接使用。
	b.WriteString(`<link rel="stylesheet" href="/assets/lxgw/lxgwwenkai-regular.css">` + "\n")
	b.WriteString(`<link rel="stylesheet" href="/assets/lxgw/lxgwwenkai-bold.css">` + "\n")
	// 公式横线减细：Chromium/WebView2 打印会把 KaTeX 默认 0.75pt 横线取整得偏粗，视觉上
	// 明显重于 LaTeX 标准（0.476pt）。scaleY(0.6) 实测压到 ~0.45pt
	// 该样式仅调整横线视觉厚度。
	// 在尾部通用字体族（serif/sans-serif/monospace 等）之前插入 Cambria Math / Segoe UI Symbol，
	// 避免回退栈落在通用族之后失效。
	fontWithFallback := injectMathFallbackFont(font)
	b.WriteString("<style>\n" + css + "\n" + twoCol + "\n" + quoteCSS +
		"\n.mfrac .frac-line,.overline .overline-line{transform:scaleY(0.6);transform-origin:bottom}" +
		"\nbody{font-family:" + fontWithFallback + "}\n" + opt.UserFontCSS + "\n</style>\n")
	b.WriteString("</head>\n<body>\n")
	if coverHTML != "" && !opt.NoCoverTitle {
		b.WriteString("<h1 class=\"doc-title\">" + coverHTML + "</h1>\n")
	}
	if toc != "" {
		b.WriteString("<nav class=\"toc\"><div class=\"toc-head\">目录</div>\n" + toc + "</nav>\n")
	}
	b.WriteString("<article class=\"content\">\n" + body + "\n</article>\n")
	b.WriteString(scriptTag)
	b.WriteString("</body>\n</html>\n")
	return b.String(), stats
}

// injectMathFallbackFont 在字体栈的尾部通用字体族之前插入数学与符号回退字体。
func injectMathFallbackFont(fontStack string) string {
	if strings.Contains(fontStack, "Cambria Math") {
		return fontStack
	}
	const fallback = `"Cambria Math", "Segoe UI Symbol"`
	parts := strings.Split(fontStack, ",")
	insertAt := len(parts)
	for insertAt > 0 {
		last := strings.ToLower(strings.TrimSpace(parts[insertAt-1]))
		switch last {
		case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui", "ui-serif", "ui-sans-serif", "ui-monospace":
			insertAt--
		default:
			goto done
		}
	}
done:
	if insertAt == len(parts) {
		return fontStack + ", " + fallback
	}
	head := strings.TrimSpace(strings.Join(parts[:insertAt], ","))
	tail := strings.TrimSpace(strings.Join(parts[insertAt:], ","))
	if head == "" {
		return fallback + ", " + tail
	}
	return head + ", " + fallback + ", " + tail
}

var headingRe = regexp.MustCompile(`<h([1-3]) id="([^"]*)"[^>]*>(.*?)</h[1-3]>`)
var tocMathSpanRe = regexp.MustCompile(`<span class="(ktx(?:-disp)?)"`)

// buildTOC 从生成的 HTML 里抓 h1-h3 构建目录（缩进按层级）。无标题时返回空串。
// 目录中复制出的公式节点标记 data-toc-copy="1"，既不推进正文自动编号，也不重复计入源公式错误。
func buildTOC(body string) string {
	matches := headingRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<ul>\n")
	for _, m := range matches {
		level := int(m[1][0] - '0')
		id, text := m[2], tocMathSpanRe.ReplaceAllString(m[3], `<span class="$1" data-toc-copy="1"`)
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

// InjectEqnCounterReset 为分段导出的续段注入独立的 HTML / MathML 公式计数器初值
// （katexEqnNo 与 mmlEqnNo 在含显式 \tag 时增量可能不同，必须分别累加传递）。
func InjectEqnCounterReset(htmlDoc string, htmlOffset, mmlOffset int) string {
	if htmlOffset <= 0 && mmlOffset <= 0 {
		return htmlDoc
	}
	if htmlOffset < 0 {
		htmlOffset = 0
	}
	if mmlOffset < 0 {
		mmlOffset = 0
	}
	rule := fmt.Sprintf("<style>body{counter-reset:katexEqnNo %d mmlEqnNo %d}</style>\n", htmlOffset, mmlOffset)
	if idx := strings.Index(strings.ToLower(htmlDoc), "</head>"); idx >= 0 {
		return htmlDoc[:idx] + rule + htmlDoc[idx:]
	}
	return htmlDoc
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
.toc .katex .eqn-num::before,
.toc .katex .mml-eqn-num::before { content:none; counter-increment:none; }
/* 44em ≈ A4 去页边距后的可排宽度（6.87in×96dpi/15px），屏幕与打印同宽，
   公式的宽度自适应结果在 printToPDF 重排版后依然成立 */
.content { max-width:44em; margin:0 auto; }
h1, h2, h3, h4, h5, h6 { line-height:1.35; margin:1.5em 0 .55em; }
h1, h2, h3, h4, h5, h6, strong, b { font-weight:700; }
.doc-title { font-weight:700; }
h1, h2, h3, h4, h5, h6, .doc-title, .toc-head { font-synthesis-weight:none; }
h1 strong, h1 b, h2 strong, h2 b, h3 strong, h3 b, h4 strong, h4 b, h5 strong, h5 b, h6 strong, h6 b, .doc-title strong, .doc-title b, .toc-head strong, .toc-head b, .katex, .katex * { font-synthesis-weight:auto; }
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
  .lit-keep-next { break-after:avoid; page-break-after:avoid; break-inside:avoid; page-break-inside:avoid; }
  tr { break-inside:avoid; page-break-inside:avoid; }
  blockquote > :first-child { margin-top:0; }
  blockquote > :last-child { margin-bottom:0; }
}
table { border-collapse:collapse; margin:1em auto; font-size:.95em; }
th, td { border:1px solid var(--line); padding:.4em .8em; }
th { background:#f1f2ec; }
thead { display:table-header-group; }
.content { overflow-wrap:anywhere; }
pre { overflow-wrap:normal; }
.tbl-math:not(.tbl-wrap) th, .tbl-math:not(.tbl-wrap) td { overflow-wrap:normal; }
/* 横页宽表以正文栏为基准对称越出；10.23in 与 export/pdf.go @page lit-table-wide 可用宽度（11.69in - 2*0.70in = 10.29in）对齐并留 0.06in 余量；具体偏移由 render.js 实测后写入行内样式 */
.tbl-math.lit-table-wide-page { box-sizing:border-box; width:10.23in; max-width:none; margin-left:calc((44rem - 10.23in) / 2); margin-right:0; }
.tbl-compact th, .tbl-compact td { padding-inline:.4em; }
.tbl-dense th, .tbl-dense td { padding-inline:.25em; }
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
.ktx-wrap, .ktx-wrap .katex, .ktx-wrap .katex-html, .ktx-wrap .katex .base, .ktx-wrap .katex .mord.text { white-space:normal; overflow-wrap:break-word; }
.ktx-wrap .katex .base { display:inline; }
.ktx-disp {
  display:block; text-align:center; margin:.7em 0; padding:.15em 0;
  overflow-x:auto; overflow-y:hidden;
}
.ktx-disp-tag-left,
.ktx-disp-tag-left .katex-display,
.ktx-disp-tag-left .katex-display > .katex { text-align:left; }
.ktx-span-all,
.lit-table-wide-page,
.lit-table-wide-intro { column-span:all; -webkit-column-span:all; }
.content.lit-wide-host { columns:auto; }
blockquote.ktx-bq-split { margin:.3em 0; }
@media print {
  /* 必须位于 .ktx-disp 基础规则之后（同优先级），且同时放开 X/Y 避免 CSS 折算为 auto/auto */
  .ktx-disp { overflow:visible; padding:0; }
  /* 浏览器导出器在表内公式过小后给表格单独申请横向页。命名页会在前后恢复默认竖页。 */
  .lit-table-wide-page {
    page: lit-table-wide;
    break-after: page;
    page-break-after: always;
  }
  .lit-table-wide-intro { page: lit-table-wide; break-after:avoid; break-inside:avoid; page-break-after:avoid; page-break-inside:avoid; }
  .lit-table-wide-quote { background:transparent; }
}
.katex { font-size:1.06em; }
.formula-error { color:#b42318; white-space:pre-wrap; overflow-wrap:anywhere; word-break:break-word; }
.katex-display { margin:0; }
a { color:var(--teal); }
hr { border:none; border-top:1px solid var(--line); margin:1.6em 0; }
`

// AssetHandler 把嵌入的 katex/lxgw 资产以 /assets/ 前缀暴露，
// 供 GUI 预览与导出共用同一份字体与样式（同源预览）。
func AssetHandler() http.Handler {
	return http.StripPrefix("/assets/", http.FileServer(http.FS(AssetsSub())))
}
