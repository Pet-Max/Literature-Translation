package render

import (
	"html"
	"io/fs"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"
)

var placeholderRe = regexp.MustCompile(`⟦M\d+⟧`)

// sampleMD 把各种冻结区段凑齐：双语范围标记、行内与行间公式、代码块、上下标，
// 外加正文里原本就有的占位符字样（⟦M7⟧，不是冻结出来的）。
var sampleMD = strings.Join([]string{
	markdownmeta.BilingualStart,
	"",
	"译文段落，行内 $a \\hdots b$ 与向量 $\\pmb{x}$。",
	"",
	"$$",
	"\\tag{1} c^2 = a^2 + b^2",
	"$$",
	"",
	"```go",
	`fmt.Println("x")`,
	"```",
	"",
	"H<sub>2</sub>O 与 x<sup>2</sup>，以及正文里本来就有的 ⟦M7⟧。",
	"",
	markdownmeta.BilingualEnd,
	"",
}, "\n")

// treeText 按出现顺序收集文档树里的全部文本节点，占位符也在其中。
// 文本节点（ast.Text）用 Segment 记录它在 Source() 里的位置。
func treeText(d *Document) string {
	var b strings.Builder
	_ = ast.Walk(d.Tree(), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if t, ok := node.(*ast.Text); ok && entering {
			b.Write(t.Value(d.Source()))
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func TestParseCoverTitle(t *testing.T) {
	cases := []struct {
		name, md, want string
		opt            Options
		wantH1InBody   bool
	}{
		{"首个一级标题成为封面标题，取行内原文、不转义", "# 量子力学 **导论**\n\n正文", "量子力学 **导论**", Options{Title: "文件名"}, false},
		{"NoCoverTitle 时不取一级标题，标题留在正文", "# 标题\n\n正文", "文件名", Options{Title: "文件名", NoCoverTitle: true}, true},
		{"没有一级标题时退回文件名（去掉首尾空白）", "正文", "文件名", Options{Title: " 文件名 "}, false},
		{"文档以双语范围标记开头时照样取一级标题", markdownmeta.BilingualStart + "\n# 标题\n\n正文", "标题", Options{Title: "文件名"}, false},
		{"没有一级标题也没有文件名时为空", "正文", "", Options{}, false},
	}
	for _, tc := range cases {
		d := Parse(tc.md, tc.opt)
		if d.Title != tc.want {
			t.Errorf("%s：Title = %q，期望 %q", tc.name, d.Title, tc.want)
		}
		if got := strings.Contains(d.html(), "<h1"); got != tc.wantH1InBody {
			t.Errorf("%s：正文里有一级标题 = %v，期望 %v", tc.name, got, tc.wantH1InBody)
		}
	}
	// 双语范围标记不参与标题识别，但必须留在正文里。
	d := Parse(markdownmeta.BilingualStart+"\n# 标题\n\n正文", Options{})
	if out := d.html(); !strings.Contains(out, markdownmeta.BilingualStart) {
		t.Errorf("正文里丢了双语范围标记：%q", out)
	}
}

func TestParseSpansMarkersAndLiteral(t *testing.T) {
	d := Parse(sampleMD, Options{Title: "样例"})
	var raws []string
	markers := 0
	for _, key := range placeholderRe.FindAllString(treeText(d), -1) {
		switch raw, ok := d.Span(key); {
		case ok:
			raws = append(raws, raw)
		case d.IsMarker(key):
			markers++
		default:
			// 正文里原本就有的字样：不是冻结区段，也不是标记，按普通文字保留。
			if key != "⟦M7⟧" {
				t.Errorf("来历不明的占位符：%s", key)
			}
		}
	}
	want := []string{
		"```go\nfmt.Println(\"x\")\n```",
		"$$\n\\tag{1} c^2 = a^2 + b^2\n$$",
		"$a \\hdots b$",
		"$\\pmb{x}$",
		"<sup>2</sup>",
		"<sub>2</sub>",
	}
	sort.Strings(raws)
	sort.Strings(want)
	if !reflect.DeepEqual(raws, want) {
		t.Errorf("冻结区段不符：\n得到 %q\n期望 %q", raws, want)
	}
	if markers != 2 {
		t.Errorf("双语范围标记应有 2 个（开始、结束），实际 %d", markers)
	}
	// 正文里原本就有的字样：不是冻结区段，也不是标记，HTML 路线按普通文字保留。
	if raw, ok := d.Span("⟦M7⟧"); ok || raw != "" {
		t.Errorf("正文里的 ⟦M7⟧ 不应被当成冻结区段：%q %v", raw, ok)
	}
	if d.IsMarker("⟦M7⟧") {
		t.Error("正文里的 ⟦M7⟧ 不应被当成双语范围标记")
	}
	// 源文本里公式定界符都已换成占位符；定界符原文只存在 Span 的结果里。
	if src := string(d.Source()); strings.Contains(src, "$") || !strings.Contains(src, "⟦M") {
		t.Errorf("Source() 应为占位符形式：%q", src)
	}

	// 公式清洗入口：行内/行间、固定改写、texfix 清洗。
	for _, tc := range []struct {
		raw, want string
		display   bool
	}{
		{"$a \\hdots b$", "a \\dots b", false},
		{"$\\pmb{x}$", `\boldsymbol{x}`, false},
		{"$$\n\\tag{1} c^2 = a^2 + b^2\n$$", "\n\\tag{1} c^2 = a^2 + b^2\n", true},
	} {
		display, tex := d.TeX(tc.raw)
		if display != tc.display || tex != tc.want {
			t.Errorf("TeX(%q) = (%v, %q)，期望 (%v, %q)", tc.raw, display, tex, tc.display, tc.want)
		}
	}
	// HTML 路线走的是同一个入口：清洗结果与统计都和上面一致。
	out, st := BuildWithStats(sampleMD, Options{})
	wantFixes := TexFixStats{"映射 \\hdots→\\dots": 1}
	if !reflect.DeepEqual(st.Fixes, wantFixes) || st.Affected != 1 || !reflect.DeepEqual(d.fx.stats, wantFixes) || d.fx.affected != 1 {
		t.Errorf("清洗统计不一致：HTML 路线 %+v / %d，清洗入口 %+v / %d", st.Fixes, st.Affected, d.fx.stats, d.fx.affected)
	}
	for _, want := range []string{"a \\dots b", `\boldsymbol{x}`, "\n\\tag{1} c^2 = a^2 + b^2\n"} {
		if !strings.Contains(out, `data-tex="`+html.EscapeString(want)+`"`) {
			t.Errorf("HTML 里没有清洗后的公式 %q", want)
		}
	}
	if !strings.Contains(out, `<span class="ktx-disp" data-tex="`) || !strings.Contains(out, "<pre><code>fmt.Println(&#34;x&#34;)</code></pre>") {
		t.Errorf("行间公式或代码块没有还原：%q", out)
	}
}

func TestDocumentTeXUnescapesDollar(t *testing.T) {
	// 冻结区段里的 \$ 经 Span 与 TeX 导出时都应还原，不泄漏内部哨兵。
	d := Parse("正文", Options{})
	display, tex := d.TeX("$a \x00ESC\x00 b$")
	if display || tex != `a \$ b` {
		t.Errorf("TeX 应还原转义的美元符：(%v, %q)", display, tex)
	}
}

func TestDocumentSpanUnescapesDollarAndCoverCodeLiteral(t *testing.T) {
	md := "# Title with `$x$` and `<sup>2</sup>` and `\\$5` plus $\\bm{\\alpha}$\n\n" +
		"```sh\necho \\$HOME\n```\n\n" +
		"H<sub>\\$2</sub>O 与 x<sup>\\$1</sup> 与 $a \\$ b$。\n"
	d := Parse(md, Options{})
	if d.SpanCount() < 4 {
		t.Fatalf("unexpected span count: %d", d.SpanCount())
	}
	for k := range d.spans {
		if d.IsMarker(k) {
			continue
		}
		raw, ok := d.Span(k)
		if !ok {
			t.Fatalf("Span(%q) returned !ok", k)
		}
		if strings.ContainsRune(raw, '\x00') {
			t.Fatalf("Span(%q) leaked NUL sentinel: %q", k, raw)
		}
	}
	out, st := BuildWithStats(md, Options{})
	if strings.Contains(out, "⟦M") {
		t.Fatalf("HTML leaked placeholder:\n%s", out)
	}
	wantTitle := `<title>Title with $x$ and &lt;sup&gt;2&lt;/sup&gt; and \$5 plus \boldsymbol{\alpha}</title>`
	if !strings.Contains(out, wantTitle) {
		t.Fatalf("cover <title> mismatch:\ngot HTML: %s\nwant substr: %s", out, wantTitle)
	}
	if st.Affected != 0 {
		t.Fatalf("expected 0 texfix hits, got %d (%+v)", st.Affected, st.Fixes)
	}
}

func TestDecodeMarkdownTextSinglePass(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`\&amp;`, `&amp;`},
		{`&amp;amp;`, `&amp;`},
		{`&#65; &#x42;`, `A B`},
		{`&#12345678; &#x1234567;`, `&#12345678; &#x1234567;`},
		{"a\x00b", "a\uFFFDb"},
		{`\*bold\*`, `*bold*`},
	}
	for _, tc := range cases {
		if got := DecodeMarkdownText(tc.in); got != tc.want {
			t.Errorf("DecodeMarkdownText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStripMathModeNestedDelims(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"strip_bare_math", `\(x^2 + y\)`, `x^2 + y`},
		{"keep_text", `\text{\(x^2\)}`, `\text{\(x^2\)}`},
		{"keep_textbf", `\textbf{\(\alpha\)}`, `\textbf{\(\alpha\)}`},
		{"keep_tag", `\tag{\(\sigma_{11}(t)\)} x`, `\tag{\(\sigma_{11}(t)\)} x`},
		{"keep_tag_star", `\tag*{\(a_1\)} x`, `\tag*{\(a_1\)} x`},
		{"keep_fbox", `\fbox{\(x^2\)}`, `\fbox{\(x^2\)}`},
		{"keep_underbar", `\underbar{\(x^2\)}`, `\underbar{\(x^2\)}`},
		{"keep_raisebox", `\raisebox{2pt}{\(x^2\)}`, `\raisebox{2pt}{\(x^2\)}`},
		{"keep_colorbox", `\colorbox{red}{\(x^2\)}`, `\colorbox{red}{\(x^2\)}`},
		{"keep_fcolorbox", `\fcolorbox{red}{blue}{\(x^2\)}`, `\fcolorbox{red}{blue}{\(x^2\)}`},
		{"keep_hbox", `\hbox{\(x^2\)}`, `\hbox{\(x^2\)}`},
		{"keep_llap_rlap_clap", `\llap{\(a\)}\rlap{\(b\)}\clap{\(c\)}`, `\llap{\(a\)}\rlap{\(b\)}\clap{\(c\)}`},
		{"keep_angl", `\angl{\(n\)}`, `\angl{\(n\)}`},
		{"strip_inside_text_boxed", `\text{\boxed{\(x^2\)}}`, `\text{\boxed{x^2}}`},
		{"strip_double_wrapped_in_text", `\text{\(\(x^2\)\)}`, `\text{\(x^2\)}`},
		{"keep_deep_nested", `\text{\(\text{\(x^2\)}\)}`, `\text{\(\text{\(x^2\)}\)}`},
		{"keep_comment", "x % \\(y\\)\n + \\(z\\)", "x % \\(y\\)\n + z"},
		{"keep_verb", `\verb|\(x\)| + \(y\)`, `\verb|\(x\)| + y`},
		{"keep_url_href", `\url{https://example.com/\(a\)} + \href{https://example.com/\(b\)}{\(c\)}`, `\url{https://example.com/\(a\)} + \href{https://example.com/\(b\)}{c}`},
		{"keep_escaped_linebreak_paren", `a \\(b\\)`, `a \\(b\\)`},
		{"keep_unmatched_close_in_text", `\text{a\)b}`, `\text{a\)b}`},
		{"strip_outer_keep_inner_text_paren", `\(\text{\(x\)}\)`, `\text{\(x\)}`},
		{"strip_outer_and_double_inner_paren", `\(\text{\(\(x\)\)}\)`, `\text{\(x\)}`},
		{"strip_outer_keep_inner_dollar", `\(\text{$x$}\)`, `\text{$x$}`},
		{"strip_inner_paren_inside_text_dollar", `\text{$\(x\)$}`, `\text{$x$}`},
		{"strip_two_sibling_parens", `\(a\) + \(b\)`, `a + b`},
		{"strip_outer_preserve_unclosed_inner", `\(\text{\(x}\)`, `\text{\(x}`},
		{"strip_outer_preserve_text_close", `\(\text{a\)b}\)`, `\text{a\)b}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stripMathModeNestedDelims(tc.in)
			if got != tc.want {
				t.Fatalf("stripMathModeNestedDelims(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// 幂等性校验
			if got2 := stripMathModeNestedDelims(got); got2 != got {
				t.Fatalf("not idempotent: once=%q twice=%q", got, got2)
			}
		})
	}
	// 验证 Document.TeX 端到端保留合法 \tag{\(...\)} 与 \text{\(...\)}
	d := Parse("正文", Options{})
	if _, got := d.TeX(`$$\tag{\(\sigma_{11}(t)\)} x$$`); got != `\tag{\(\sigma_{11}(t)\)} x` {
		t.Fatalf("TeX stripped valid tag nested math: %q", got)
	}
	if _, got := d.TeX(`$\text{\(x^2\)}$`); got != `\text{\(x^2\)}` {
		t.Fatalf("TeX stripped valid text nested math: %q", got)
	}
}

func TestEndToEndMarkdownMathAndCodeBoundaries(t *testing.T) {
	// W1: 清洗为空的公式不产出空 .ktx；\phantom / \mathstrut 保留
	emptyHTML := Build(`$\normalfont$ $\(\)$ $&$ $\end&{}$ $   $ $\phantom{x}$ $\mathstrut$`, Options{NoCoverTitle: true})
	if strings.Contains(emptyHTML, `data-tex=""`) {
		t.Fatalf("empty data-tex emitted: %s", emptyHTML)
	}
	if !strings.Contains(emptyHTML, `data-tex="\phantom{x}"`) || !strings.Contains(emptyHTML, `data-tex="\mathstrut"`) {
		t.Fatalf("invisible sized math dropped: %s", emptyHTML)
	}

	// S2: 单/双/跨行反引号、1-3 空格缩进围栏、引用块围栏、4 空格缩进代码块均不冻结数学
	codeMD := strings.Join([]string{
		"Inline `$x$` and `$HOME` and `$PATH` and ``$y$`` and `span\n$z$`.",
		"",
		"   ```text",
		"   $indentedFence$",
		"   ```",
		"",
		"> ```",
		"> $quotedFence$",
		"> ```",
		"",
		"    $indentedCode$",
		"",
		"Normal para",
		"    $paraCont$",
		"",
		"- list item",
		"",
		"    $listCont$",
	}, "\n")
	codeHTML := Build(codeMD, Options{NoCoverTitle: true})
	for _, mustSkip := range []string{`data-tex="x"`, `data-tex="y"`, `data-tex="z"`, `data-tex="indentedFence"`, `data-tex="quotedFence"`, `data-tex="indentedCode"`} {
		if strings.Contains(codeHTML, mustSkip) {
			t.Errorf("code region wrongly treated as math (%s) in:\n%s", mustSkip, codeHTML)
		}
	}
	for _, mustKeep := range []string{`<code>$x$</code>`, `<code>$HOME</code>`, `<code>$PATH</code>`, `data-tex="paraCont"`, `data-tex="listCont"`} {
		if !strings.Contains(codeHTML, mustKeep) {
			t.Errorf("missing %q in:\n%s", mustKeep, codeHTML)
		}
	}

	// 公式内嵌文本公式、\verb 定界符、顶层 \[...\] / \(...\)、末尾双反斜杠与引用块含空行 $$
	n1MD := strings.Join([]string{
		`$\text{$x$}$ and $\verb|$|+x$ and $a\\$ after $b$ and \(c+d\) and \(\text{\(e\)}\).`,
		"",
		`$$\verb|$$|+x$$`,
		"",
		`\[f+g\]`,
		"",
		"> $$",
		"> u = 1",
		"",
		"> + 2",
		"> $$",
	}, "\n")
	n1HTML := Build(n1MD, Options{NoCoverTitle: true})
	for _, want := range []string{
		`data-tex="\text{$x$}"`,
		`data-tex="\verb|$|+x"`,
		`data-tex="a\\"`,
		`after <span class="ktx" data-tex="b"></span>`,
		`data-tex="c+d"`,
		`data-tex="\text{\(e\)}"`,
		`class="ktx-disp" data-tex="\verb|$$|+x"`,
		`class="ktx-disp" data-tex="f+g"`,
	} {
		if !strings.Contains(n1HTML, want) {
			t.Errorf("missing %q in:\n%s", want, n1HTML)
		}
	}
	if strings.Contains(n1HTML, `data-tex="`+"\n&gt; u") || strings.Contains(n1HTML, "&gt; + 2") {
		t.Errorf("blockquote blank-line display math retained '>' prefix:\n%s", n1HTML)
	}

	// 图片 alt、链接 title 按纯文本安全转义；URL 还原原始字面，不泄漏占位符
	n2HTML := Build("![plot $x$ and H<sub>2</sub>O](missing.png)\n\n[go](https://example.invalid/$x$ \"formula $x$\")", Options{NoCoverTitle: true})
	if strings.Contains(n2HTML, `alt="plot <span`) || strings.Contains(n2HTML, `title="formula <span`) {
		t.Fatalf("HTML span leaked into attribute:\n%s", n2HTML)
	}
	if !strings.Contains(n2HTML, `alt="plot x and H2O"`) || !strings.Contains(n2HTML, `title="formula x"`) {
		t.Fatalf("attribute plain-text restore mismatch:\n%s", n2HTML)
	}
	if strings.Contains(n2HTML, "⟦M") || strings.Contains(n2HTML, "%E2%9F%A6") {
		t.Fatalf("placeholder leaked into URL:\n%s", n2HTML)
	}

	// TOC 复制公式标记 data-toc-copy="1"；独立双计数器注入
	tocHTML := Build("# 标题 $x$\n\n正文 $y$", Options{NoCoverTitle: true, TOC: true})
	if !strings.Contains(tocHTML, `data-toc-copy="1"`) {
		t.Fatalf("TOC math clone missing data-toc-copy:\n%s", tocHTML)
	}
	resetHTML := InjectEqnCounterReset(tocHTML, 4, 5)
	if !strings.Contains(resetHTML, `counter-reset:katexEqnNo 4 mmlEqnNo 5`) {
		t.Fatalf("InjectEqnCounterReset missing expected rule")
	}

	// NormalizeStructure -> BuildWithStats 完整端到端：表格公式竖线/实体/空 <eq>
	rawMD := "<table><tr><td>$\\begin{array}{c|c}a&amp;b\\end{array}$</td><td>a | b</td></tr></table>\n\n<eq></eq> keep <eq>x&lt;y</eq> <eq></eq>"
	normMD, _ := repair.NormalizeStructure(rawMD)
	e2eHTML, _ := BuildWithStats(normMD, Options{NoCoverTitle: true})
	if !strings.Contains(e2eHTML, `data-tex="\begin{array}{c|c}a&amp;b\end{array}"`) || !strings.Contains(e2eHTML, `data-tex="x&lt;y"`) || !strings.Contains(e2eHTML, "keep") {
		t.Fatalf("E2E NormalizeStructure->BuildWithStats mismatch:\n%s", e2eHTML)
	}
}

func TestKaTeXWoff2AssetsComplete(t *testing.T) {
	cssBytes, err := fs.ReadFile(AssetsSub(), "katex/katex.min.css")
	if err != nil {
		t.Fatalf("read katex.min.css: %v", err)
	}
	re := regexp.MustCompile(`url\(fonts/([^)]+\.woff2)\)`)
	matches := re.FindAllSubmatch(cssBytes, -1)
	if len(matches) == 0 {
		t.Fatal("no .woff2 references found in katex.min.css")
	}
	seen := map[string]bool{}
	for _, m := range matches {
		name := string(m[1])
		seen[name] = true
		info, err := fs.Stat(AssetsSub(), "katex/fonts/"+name)
		if err != nil || info.Size() == 0 {
			t.Errorf("missing or empty embedded font katex/fonts/%s: %v", name, err)
		}
	}
	if len(seen) < 20 {
		t.Errorf("expected at least 20 distinct .woff2 faces, got %d", len(seen))
	}
	// W5: @media print 下的 .ktx-disp { overflow:visible } 必须在基础规则之后，避免同优先级被覆盖
	baseIdx := strings.Index(css, "overflow-x:auto; overflow-y:hidden;")
	printIdx := strings.Index(css, ".ktx-disp { overflow:visible; padding:0; }")
	if baseIdx < 0 || printIdx < 0 || printIdx <= baseIdx {
		t.Fatalf("print .ktx-disp overflow:visible must come after base rule (base=%d print=%d)", baseIdx, printIdx)
	}
	// TOC 自动编号递增位于 ::before 伪元素，必须同时设 content:none 与 counter-increment:none
	if !strings.Contains(css, ".toc .katex .eqn-num::before") || !strings.Contains(css, ".toc .katex .mml-eqn-num::before { content:none; counter-increment:none; }") {
		t.Fatalf("missing TOC ::before counter suppression rule in css")
	}
}

func TestMarkdownBoundaryAndTeXIsolation(t *testing.T) {
	// \TextOrMath 分支、URL 字面 %（\htmlStyle 中 % 仍是注释）
	p03 := Build(`$\TextOrMath{$x$}{y}$ and $\text{\TextOrMath{a}{$b$}}$ and $\url{a%b}$ and $\href{a%b}{x}$ and $\includegraphics[width=1em]{a%b.png}$`, Options{NoCoverTitle: true})
	for _, want := range []string{
		`data-tex="\TextOrMath{$x$}{y}"`,
		`data-tex="\text{\TextOrMath{a}{$b$}}"`,
		`data-tex="\url{a%b}"`,
		`data-tex="\href{a%b}{x}"`,
		`data-tex="\includegraphics[width=1em]{a%b.png}"`,
	} {
		if !strings.Contains(p03, want) {
			t.Errorf("TextOrMath/URL branch missing %q in:\n%s", want, p03)
		}
	}
	if strings.Contains(Build(`$\htmlStyle{width:50%}{x}$`, Options{NoCoverTitle: true}), `data-tex="\htmlStyle{width:50%}{x}"`) {
		t.Errorf("htmlStyle %% must remain a TeX comment, not literal")
	}

	// 顶层围栏不得被 `> ~~~` / `> ``` ` 提前闭合；反引号不得跨 ATX 标题；列表内缩进代码保持原缩进
	fenceMD := "~~~\na\n> ~~~\n$notMath$\n~~~\n\n```\nb\n> ```\n$notMath2$\n```\n\n`hello\n# heading $realMath$`\n\n- item\n\n      $listCode$\n        indent2\n"
	fenceHTML := Build(fenceMD, Options{NoCoverTitle: true})
	for _, bad := range []string{`data-tex="notMath"`, `data-tex="notMath2"`, `data-tex="listCode"`, `<p><pre>`} {
		if strings.Contains(fenceHTML, bad) {
			t.Errorf("fence boundary unexpected %q in:\n%s", bad, fenceHTML)
		}
	}
	if !strings.Contains(fenceHTML, `data-tex="realMath"`) {
		t.Errorf("heading math swallowed across block boundary:\n%s", fenceHTML)
	}
	if !strings.Contains(fenceHTML, "$listCode$\n  indent2") {
		t.Errorf("list indented code indentation distorted:\n%s", fenceHTML)
	}

	// 1–3 前导空格引用块公式剥除对应层 `>`；保留更深层与顶层数学大于号 `>`
	qMD := "  > $$\n  > x\n  > $$\n\n> > $$\n> > > y\n> > $$\n\n$$\n> z\n$$\n"
	qHTML := Build(qMD, Options{NoCoverTitle: true})
	if strings.Contains(qHTML, "&gt; x") {
		t.Errorf("leading-space quote prefix not stripped:\n%s", qHTML)
	}
	if !strings.Contains(qHTML, "&gt; y") || !strings.Contains(qHTML, "&gt; z") {
		t.Errorf("genuine math '>' relation stripped:\n%s", qHTML)
	}

	// HTML 表格普通文本经 HTML->MD->HTML 全链路只解码一次（不丢字面 <b>）
	tblRaw := `<table><tr><td>&amp;lt;</td><td>&#x3C;b&#x3E;X&#x3C;/b&#x3E;</td></tr></table>`
	tblNorm, _ := repair.NormalizeStructure(tblRaw)
	tblHTML, tblStats := BuildWithStats(tblNorm, Options{NoCoverTitle: true})
	if tblStats.RawHTMLOmitted != 0 {
		t.Errorf("encoded HTML tag omitted as raw HTML (%d):\n%s", tblStats.RawHTMLOmitted, tblHTML)
	}
	if !strings.Contains(tblHTML, `<td>&amp;lt;</td>`) || !strings.Contains(tblHTML, `<td>&lt;b&gt;X&lt;/b&gt;</td>`) {
		t.Errorf("double entity decode detected:\nnorm=%q\nhtml=%s", tblNorm, tblHTML)
	}

	// 同名嵌套 <sup> / <sub> 平衡匹配，不残留字面 <sup>
	supHTML := Build(`<sup>a<sup>$x$</sup>b</sup> and <sub>c<sub>d</sub>e</sub>`, Options{NoCoverTitle: true})
	if !strings.Contains(supHTML, `<sup>a<sup><span class="ktx" data-tex="x"></span></sup>b</sup>`) ||
		!strings.Contains(supHTML, `<sub>c<sub>d</sub>e</sub>`) {
		t.Errorf("nested sup/sub broken:\n%s", supHTML)
	}

	// 空顶层 \(\) 与 \[\] 按空公式统一丢弃，不输出字面 () / [] 或空 .ktx
	emptyDelimsHTML := Build(`before \(\) mid \[\] after`, Options{NoCoverTitle: true})
	if strings.Contains(emptyDelimsHTML, "()") || strings.Contains(emptyDelimsHTML, "[]") || strings.Contains(emptyDelimsHTML, `data-tex=""`) {
		t.Errorf("empty top-level backslash delims not dropped:\n%s", emptyDelimsHTML)
	}
	if !strings.Contains(emptyDelimsHTML, "before  mid  after") {
		t.Errorf("surrounding prose altered:\n%s", emptyDelimsHTML)
	}
}

func TestSharedScannerCurrencyAndBranchBounds(t *testing.T) {
	// HTML 表格内 "$50 | $100" 与 "$0 < p < 0.05" 往返渲染：货币不二次冻结，比较公式完整保留，代码块内 `a\|b` 还原为 `a|b`
	rawTbl := `<table><tr><th>Price</th><th>Math</th><th>Code</th></tr><tr><td>$50 | $100</td><td>$0 &lt; p &lt; 0.05$</td><td>` + "`a|b` `a\\|b` `&amp;lt;`" + `</td></tr></table>`
	norm, _ := repair.NormalizeStructure(rawTbl)
	doc := Parse(norm, Options{NoCoverTitle: true})
	htmlOut := doc.html()
	if doc.SpanCount() != 1 || strings.Count(htmlOut, `class="ktx`) != 1 {
		t.Fatalf("expected exactly 1 formula (math only, no currency freeze), got spans=%d:\nnorm=%s\nhtml=%s", doc.SpanCount(), norm, htmlOut)
	}
	if !strings.Contains(htmlOut, `<td>$50 | $100</td>`) {
		t.Errorf("currency cell distorted:\n%s", htmlOut)
	}
	if !strings.Contains(htmlOut, `<code>a|b</code> <code>a\|b</code> <code>&amp;lt;</code>`) {
		t.Errorf("code span in table cell distorted:\n%s", htmlOut)
	}

	// 单行 $...$ 与 \(...\) 不得通过 \TextOrMath 跨行或跨空行吞并后续引用/段落
	noSwallow := Build("$\\text{\\TextOrMath{a}{x\ny}}$\n\n> quoted after", Options{NoCoverTitle: true})
	if !strings.Contains(noSwallow, "<blockquote>") {
		t.Errorf("single-line $ swallowed newline via TextOrMath:\n%s", noSwallow)
	}
	noBlank := Build(`\(\text{\TextOrMath{a}{x`+"\n\n"+`y}}\)`+"\n\nafter \\)\n", Options{NoCoverTitle: true})
	if strings.Contains(noBlank, `data-tex=`) {
		t.Errorf("inline paren math must not cross blank line via TextOrMath:\n%s", noBlank)
	}
	verbAt := Build(`$\verb@a$b@$`+" and "+`\( \verb\na\n \)`, Options{NoCoverTitle: true})
	if !strings.Contains(verbAt, `data-tex="\verb@a$b@"`) || !strings.Contains(verbAt, `\verb`) {
		t.Errorf("verb delimiters not preserved:\n%s", verbAt)
	}
}

func TestDocumentStructureAndFenceHardening(t *testing.T) {
	// 18 层嵌套 <sup> 不得残留占位符，且 <sup>$$x$$</sup> 不误拆内层行内公式
	deep := strings.Repeat("<sup>", 18) + "$x$" + strings.Repeat("</sup>", 18) + " and <sup>$$x$$</sup>"
	deepHTML := Build(deep, Options{NoCoverTitle: true})
	if strings.Contains(deepHTML, "⟦M") {
		t.Fatalf("deep nested sup leaked placeholder:\n%s", deepHTML)
	}
	if !strings.Contains(deepHTML, `data-tex="x"`) || !strings.Contains(deepHTML, `<sup>$$x$$</sup>`) {
		t.Fatalf("unexpected deep/double-dollar sup output:\n%s", deepHTML)
	}

	// 四反引号与含内部 ~~~ 行、尾随空白闭合行、打断段落的顶层围栏代码块
	fenceMD := "intro\n````go title=\"demo\"\n~~~\n````   \noutro\n\n- outer\n  - inner\n  $cont$\n\n- item\n  ```\n  inside\n$outsideMath$\n\n-\t $tabListMath$\n1.\t $ordTabMath$\n\n    " + markdownmeta.BilingualStart + "\n\n<https://example.com/$raw$>\n\n* * *\n\n`a\r\nb`"
	fOut := Build(fenceMD, Options{NoCoverTitle: true})
	for _, want := range []string{
		"<pre><code>~~~</code></pre>",
		`data-tex="cont"`,
		`data-tex="outsideMath"`,
		`data-tex="tabListMath"`,
		`data-tex="ordTabMath"`,
		`href="https://example.com/$raw$"`,
		`&lt;!--lit-bilingual:start--&gt;`,
	} {
		if !strings.Contains(fOut, want) {
			t.Errorf("missing %q in:\n%s", want, fOut)
		}
	}
	for _, bad := range []string{"<p><pre>", "%E2%9F%A6", "````", `data-tex="raw"`} {
		if strings.Contains(fOut, bad) {
			t.Errorf("unexpected %q in:\n%s", bad, fOut)
		}
	}
	docPlain := Parse("`a\r\nb`", Options{NoCoverTitle: true})
	var pb strings.Builder
	docPlain.collectPlain(&pb, docPlain.Tree())
	if got := strings.TrimSpace(pb.String()); got != "a b" {
		t.Errorf("CRLF multiline codespan collectPlain = %q, want %q", got, "a b")
	}
}

func TestFastPathPlainTextAndCaptionEquivalence(t *testing.T) {
	doc := Parse("hello $x$", Options{NoCoverTitle: true})

	var b1 strings.Builder
	doc.collectPlainText(&b1, "", true)
	if b1.String() != "" {
		t.Fatalf("empty input = %q, want empty", b1.String())
	}

	var b2 strings.Builder
	doc.collectPlainText(&b2, `a \&amp; b &lt; \!`, true)
	if got, want := b2.String(), `a &amp; b < !`; got != want {
		t.Fatalf("decoded fast path = %q, want %q", got, want)
	}

	var b3 strings.Builder
	doc.collectPlainText(&b3, `a \&amp; b`, false)
	if got, want := b3.String(), `a \&amp; b`; got != want {
		t.Fatalf("raw fast path = %q, want %q", got, want)
	}

	var b4 strings.Builder
	doc.collectPlainText(&b4, "val ⟦M1⟧ &amp; end", true)
	if got, want := b4.String(), "val x & end"; got != want {
		t.Fatalf("placeholder path = %q, want %q", got, want)
	}

	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"fig 1: demo", true},
		{"FIG. 2 overview", true},
		{"Figure A-1 spectrum", true},
		{"图 3 结果", true},
		{"图1 概览", true},
		{"  figure (a) sub", true},
		{"see fig 1", false},
		{"", false},
	} {
		if got := IsFigureCaptionText(tc.in); got != tc.want {
			t.Errorf("IsFigureCaptionText(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"table 1 summary", true},
		{"TABLE II metrics", true},
		{"表 2 对比", true},
		{"表A-1 参数", true},
		{"see table 1", false},
		{"", false},
	} {
		if got := IsTableCaptionText(tc.in); got != tc.want {
			t.Errorf("IsTableCaptionText(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
