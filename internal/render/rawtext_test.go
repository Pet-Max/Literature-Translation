package render

import (
	"strings"
	"testing"
)

const rawTextSVG = `<svg width="40" height="20"><rect width="40" height="20" fill="red"/><script>alert(1)</script></svg>`

func count(s, sub string) int { return strings.Count(s, sub) }

// 行内脚本正文被删；起始和闭合标签仍各留一个省略标记，计数与修改前相同（5 个标签 5 个标记）。
func TestRawTextBodyRemovedFromInlineHTML(t *testing.T) {
	cases := []struct {
		name, md        string
		wantAbsent      []string
		wantPresent     []string
		wantOmittedMark int
	}{
		{"single-line-svg", rawTextSVG, []string{"alert(1)"}, nil, 5},
		{"upper-case", "<SVG><SCRIPT>alert(4)</SCRIPT></SVG>", []string{"alert(4)"}, nil, 4},
		// 不闭合：<script> 之后的全部兄弟节点都算脚本正文（包括后面的 </svg> 标签），删到容器末尾。
		{"unclosed", "<svg><script>alert(5)</svg>", []string{"alert(5)"}, nil, 2},
		{"before-after", "BEFORE<svg><script>alert(6)</script></svg>AFTER", []string{"alert(6)"}, []string{"BEFORE", "AFTER"}, 4},
		{"two-fragments", "A<script>x1</script>B<SCRIPT>x2</SCRIPT>C", []string{"x1", "x2"}, []string{">A", ">B<", ">C<"}, 4},
		{"style", "x<style>p{color:red}</style>y", []string{"p{color:red}"}, []string{"x", "y"}, 2},
		{"textarea", "x<textarea>草稿内容</textarea>y", []string{"草稿内容"}, []string{"x", "y"}, 2},
		{"title", "x<title>标题内容</title>y", []string{"标题内容"}, []string{"x", "y"}, 2},
		{"lookalike-tag", "x<scripty>alert(9)</scripty>y", []string{}, []string{"alert(9)"}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			html := Build(tc.md, Options{})
			for _, s := range tc.wantAbsent {
				if strings.Contains(html, s) {
					t.Fatalf("成品不应包含 %q:\n%s", s, html)
				}
			}
			for _, s := range tc.wantPresent {
				if !strings.Contains(html, s) {
					t.Fatalf("成品应保留 %q:\n%s", s, html)
				}
			}
			if got := count(html, "<!-- raw HTML omitted -->"); got != tc.wantOmittedMark {
				t.Fatalf("省略标记个数 = %d，应为 %d:\n%s", got, tc.wantOmittedMark, html)
			}
		})
	}
}

// 块形态（整段是 HTML 块）本来就被 goldmark 整块省略，行为不变。
func TestRawTextBlockFormUnchanged(t *testing.T) {
	for name, md := range map[string]string{
		"script-at-line-start": "<script>alert(2)</script>",
		"multiline-svg":        "<svg>\n<script>\nalert(3)\n</script>\n</svg>",
		"style-block":          "<p>x</p>\n<style>p{color:red}</style>",
	} {
		html := Build(md, Options{})
		if strings.Contains(html, "alert(") || strings.Contains(html, "p{color:red}") {
			t.Fatalf("%s: 块形态不应泄漏正文:\n%s", name, html)
		}
		if !strings.Contains(html, "<!-- raw HTML omitted -->") {
			t.Fatalf("%s: 块形态应保留省略标记:\n%s", name, html)
		}
	}
}

// 围栏代码和行内代码里的字面示例是合法内容，必须原样保留。
func TestRawTextLiteralExamplesPreserved(t *testing.T) {
	fenced := "```\n<svg><script>alert(7)</script></svg>\n```"
	html := Build(fenced, Options{})
	if !strings.Contains(html, "&lt;svg&gt;&lt;script&gt;alert(7)&lt;/script&gt;&lt;/svg&gt;") {
		t.Fatalf("围栏代码里的字面示例应原样保留:\n%s", html)
	}
	html = Build("`<svg><script>alert(8)</script></svg>`", Options{})
	if !strings.Contains(html, "<code>&lt;svg&gt;&lt;script&gt;alert(8)&lt;/script&gt;&lt;/svg&gt;</code>") {
		t.Fatalf("行内代码里的字面示例应原样保留:\n%s", html)
	}
}

// SVG 图片资源（data URI 或 .svg 文件）不是行内 HTML：地址里即使带着 script 字样，也不会触发脚本正文的删除；
// 图片元素和前后的正文原样保留。SVG data URI 的地址本来就会被 goldmark 的危险地址规则清空（data:image/ 只放行
// png/gif/jpeg/webp），这是既有的资源限制，这次不放宽，这里一并钉住。真正跟在图片后面的行内脚本照常被删，说明两者互不影响。
func TestRawTextLeavesSVGImageResourcesAlone(t *testing.T) {
	const uri = "data:image/svg+xml,%3Csvg%20xmlns='http://www.w3.org/2000/svg'%20width='20'%20height='10'%3E" +
		"%3Cscript%3Ealert(11)%3C/script%3E%3Crect%20width='20'%20height='10'/%3E%3C/svg%3E"
	cases := map[string]struct {
		md, img         string
		wantOmittedMark int
	}{
		"data-uri": {"前文 KEEPDATASET\n\n![图示](" + uri + ")\n\n后文 KEEPDATALATER\n", `<img src="" alt="图示">`, 0},
		"svg-file": {"前文 KEEPSVGFILE\n\n![图示](charts/figure.svg)\n\n后文 KEEPSVGLATER\n", `<img src="charts/figure.svg" alt="图示">`, 0},
		"mixed":    {"前文 KEEPMIXEDBEFORE ![图示](charts/figure.svg) <svg><script>DROPMIXED</script></svg> 后文 KEEPMIXEDAFTER\n", `<img src="charts/figure.svg" alt="图示">`, 4},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			doc := Parse(tc.md, Options{})
			if got := doc.OmittedSpans(); got != nil {
				t.Fatalf("图片资源不应触发任何省略: %v", got)
			}
			html := Build(tc.md, Options{})
			if count(html, "<img ") != 1 || !strings.Contains(html, tc.img) {
				t.Fatalf("SVG 图片元素应保持原样:\n%s", html)
			}
			for _, keep := range []string{"前文", "后文"} {
				if !strings.Contains(html, keep) {
					t.Fatalf("图片前后的正文应保留 %q:\n%s", keep, html)
				}
			}
			if strings.Contains(html, uri) || strings.Contains(html, "alert(11)") {
				t.Fatalf("SVG data URI 不得进入成品的图片地址:\n%s", html)
			}
			// 页面模板自己用 <script src> 加载 KaTeX，所以只看正文容器里的标签。
			_, body, ok := strings.Cut(html, `<article class="content">`)
			if !ok {
				t.Fatalf("成品缺少正文容器:\n%s", html)
			}
			if body, _, _ = strings.Cut(body, "</article>"); strings.Contains(body, "<script") || strings.Contains(body, "DROPMIXED") {
				t.Fatalf("行内脚本的正文应被删除，且不得以标签形式出现:\n%s", html)
			}
			if got := count(html, "<!-- raw HTML omitted -->"); got != tc.wantOmittedMark {
				t.Fatalf("省略标记个数 = %d，应为 %d:\n%s", got, tc.wantOmittedMark, html)
			}
		})
	}
}

// 表格单元格、列表项、标题里的行内脚本：文字被删，其余内容保留。
func TestRawTextInsideContainers(t *testing.T) {
	cases := map[string]struct{ md, keep, drop string }{
		"table-cell": {"| 列一 | 列二 |\n|---|---|\n| 保留甲<svg><script>DROPMARKONE</script></svg> | 保留乙 |\n", "保留甲", "DROPMARKONE"},
		"list-item":  {"- 保留丙<svg><script>DROPMARKTWO</script></svg>\n- 第二项\n", "保留丙", "DROPMARKTWO"},
		"heading":    {"# 标题丁<svg><script>DROPMARKTHREE</script></svg>\n", "标题丁", "DROPMARKTHREE"},
	}
	for name, tc := range cases {
		html := Build(tc.md, Options{})
		if !strings.Contains(html, tc.keep) || strings.Contains(html, tc.drop) {
			t.Fatalf("%s: 应保留 %q 并删除 %q:\n%s", name, tc.keep, tc.drop, html)
		}
	}
}

// 脚本正文里的公式随之删除：冻结占位符被记为已省略，HTML 里既没有脚本文本也没有残留占位符。
func TestRawTextDropsFrozenMathAndAccountsForIt(t *testing.T) {
	doc := Parse("<svg><script>alert($x_1$)</script></svg>", Options{})
	if n := doc.SpanCount(); n != 1 {
		t.Fatalf("应冻结 1 段公式，实际 %d", n)
	}
	omitted := doc.OmittedSpans()
	if len(omitted) != 1 {
		t.Fatalf("脚本正文里的公式应记为已省略，实际 %v", omitted)
	}
	for key := range doc.spans {
		if _, isMarker := doc.pairs[key]; !isMarker && !omitted[key] {
			t.Fatalf("冻结片段 %q 未被核销", key)
		}
	}
	html := Build("<svg><script>alert($x_1$)</script></svg>", Options{})
	if strings.Contains(html, "alert(") || strings.Contains(html, "⟦M") || strings.Contains(html, `class="ktx"`) {
		t.Fatalf("成品不应包含脚本文本、残留占位符或其中的公式:\n%s", html)
	}
	// 脚本外的公式不受影响。
	html = Build("前 $x_1$ 中<svg><script>s</script></svg> 后 $y^2$", Options{})
	if count(html, `class="ktx"`) != 2 || strings.Contains(html, "⟦M") {
		t.Fatalf("脚本外的公式应正常渲染:\n%s", html)
	}
}

// 不含此类标签的普通文档不受影响。
func TestRawTextNoChangeForOrdinaryDocuments(t *testing.T) {
	md := "# 标题\n\n正文 $E=mc^2$。\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n![图](data:image/png;base64,iVBORw0KGgo=)\n\n```go\nx := 1\n```\n"
	doc := Parse(md, Options{})
	if got := doc.OmittedSpans(); got != nil {
		t.Fatalf("普通文档不应有被省略的占位符: %v", got)
	}
	html := Build(md, Options{})
	for _, s := range []string{"<h1", `class="ktx"`, "<table>", "<pre", "<img"} {
		if !strings.Contains(html, s) {
			t.Fatalf("普通文档应包含 %q:\n%s", s, html)
		}
	}
}

// 引号属性里合法出现的 `<`/`>`、多行属性、以及 HTML5 语境下的自闭合写法（<script/>、<script src="x"/>）
// 与嵌套容器：统一按 HTML 原始文本元素 fail-closed 规则清除正文，不泄漏脚本文本，同时保护代码示例。
func TestRawTextQuotedAttributesAndSelfClosingSemantics(t *testing.T) {
	cases := []struct {
		name        string
		md          string
		wantAbsent  []string
		wantPresent []string
		wantOmitted int // 期望被核销的冻结占位符个数
	}{
		{
			name:        "double-quoted-greater",
			md:          `BEFORE<svg><script data-note="a>b">LEAKMARK42</script></svg>AFTER`,
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "single-quoted-less",
			md:          `BEFORE<svg><script data-note='a<b'>LEAKMARK42</script></svg>AFTER`,
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "style-quoted-greater",
			md:          `BEFORE<style data-note="a>b">LEAKMARK42</style>AFTER`,
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "title-quoted-greater",
			md:          `BEFORE<title data-note="a>b">LEAKMARK42</title>AFTER`,
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "textarea-quoted-both",
			md:          `BEFORE<textarea data-note="a<b && c>d">LEAKMARK42</textarea>AFTER`,
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "multiline-attribute-quoted-angle",
			md:          "BEFORE<script\ndata-note=\"a>b\">LEAKMARK42</script>AFTER",
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "self-closing-with-closer",
			md:          `BEFORE<script/>LEAKMARK42</script>AFTER`,
			wantAbsent:  []string{"LEAKMARK42"},
			wantPresent: []string{"BEFORE", "AFTER"},
		},
		{
			name:        "self-closing-unclosed-fail-closed",
			md:          `BEFORE<script src="x"/>TAIL_IN_SAME_PARA` + "\n\nNEXT_PARA_KEPT\n",
			wantAbsent:  []string{"TAIL_IN_SAME_PARA"},
			wantPresent: []string{"BEFORE", "NEXT_PARA_KEPT"},
		},
		{
			name:        "quoted-with-nested-emphasis-and-math",
			md:          `BEFORE<script data-note="a>b">alert(*bold* $x_1$)</script>AFTER`,
			wantAbsent:  []string{"alert(", "bold", "⟦M"},
			wantPresent: []string{"BEFORE", "AFTER"},
			wantOmitted: 1,
		},
		{
			name:        "quoted-inside-blockquote-and-list",
			md:          "> 引用前<script data-note=\"a>b\">LEAKQ</script>引用后\n\n- 列表前<script data-note='a<b'>LEAKL</script>列表后\n",
			wantAbsent:  []string{"LEAKQ", "LEAKL"},
			wantPresent: []string{"引用前", "引用后", "列表前", "列表后"},
		},
		{
			name:        "literal-quoted-example-in-code-preserved",
			md:          "```html\n<script data-note=\"a>b\">alert(1)</script>\n```\n\n行内 `<script data-note='a<b'>alert(2)</script>` END\n",
			wantPresent: []string{"alert(1)", "alert(2)", "END"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := Parse(tc.md, Options{})
			if got := len(doc.OmittedSpans()); got != tc.wantOmitted {
				t.Fatalf("被核销的冻结占位符 = %d，应为 %d (%v)", got, tc.wantOmitted, doc.OmittedSpans())
			}
			html := Build(tc.md, Options{})
			_, body, ok := strings.Cut(html, `<article class="content">`)
			if !ok {
				t.Fatalf("缺少正文容器:\n%s", html)
			}
			body, _, _ = strings.Cut(body, "</article>")
			for _, bad := range tc.wantAbsent {
				if strings.Contains(body, bad) {
					t.Fatalf("正文不应包含 %q:\n%s", bad, body)
				}
			}
			for _, want := range tc.wantPresent {
				if !strings.Contains(body, want) {
					t.Fatalf("正文应保留 %q:\n%s", want, body)
				}
			}
		})
	}
}

// 封面一级标题全部由被省略的脚本构成时，<title> 应回退到安全文件名标题，不得把原始 <script> 文本回填进 <title>。
func TestPureScriptCoverH1DoesNotLeakIntoTitle(t *testing.T) {
	html := Build("# <script>alert(1)</script>\n\n正文 OK。\n", Options{Title: "SafeDocTitle"})
	start := strings.Index(html, "<title>")
	end := strings.Index(html, "</title>")
	if start < 0 || end <= start {
		t.Fatalf("缺少 <title>:\n%s", html)
	}
	title := html[start+len("<title>") : end]
	if title != "SafeDocTitle" {
		t.Fatalf("<title> = %q，应回退为 SafeDocTitle", title)
	}
	if strings.Contains(html, "alert(1)") {
		t.Fatalf("成品不应包含脚本文本 alert(1):\n%s", html)
	}

	// 未提供 fallback Title 时也不得泄漏脚本正文。
	htmlEmpty := Build("# <script data-note=\"a>b\">alert(9)</script>\n\n正文 OK。\n", Options{})
	if strings.Contains(htmlEmpty, "alert(9)") {
		t.Fatalf("无 fallback 标题时成品也不应包含 alert(9):\n%s", htmlEmpty)
	}
}
