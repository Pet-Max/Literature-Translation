package render

import (
	"strings"

	"github.com/yuin/goldmark/ast"
)

// 原始 HTML 里 script、style、textarea、title 的正文不能留在成品里。
//
// 不开 Unsafe 时，goldmark 把行内原始 HTML 的每个标签节点各自换成 <!-- raw HTML omitted -->，
// 而夹在 <script> 和 </script> 之间的文字是普通的同级文本节点，会原样输出。对单行
// <svg>…<script>alert(1)</script></svg>，goldmark 解析出的 AST 是在 Paragraph 下依次排列的
// RawHTML、Text、RawHTML 兄弟节点。HTML 块（整段以 <script> 等开头）是另一种节点，goldmark 整块省略，不需要处理。
//
// 处理办法：起始标签和闭合标签两个节点都留着（省略标记的个数不变，已有诊断的计数也不变），
// 只删它们之间的兄弟节点；同一容器里找不到闭合标签时删到该容器末尾，不跨容器。
// 在 HTML 语境下这四类标签都不是空元素，因此按 HTML 原始文本元素的 fail-closed 规则处理：
// 带单/双引号属性（属性值内合法允许 `<`、`>`）以及 `<script/>`、`<script src="x"/>` 均视为起始标签，
// 删至最近的同名闭合标签或容器末尾。被删文字里的冻结占位符记到 Document 上，交给调用方核销。

func isASCIIHTMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

func isASCIITagNameChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-'
}

func isRawTextElementName(name string) bool {
	switch name {
	case "script", "style", "textarea", "title":
		return true
	default:
		return false
	}
}

// rawTextTag 按 HTML / CommonMark §6.6 词法识别原始文本元素的标签：
// 起始标签返回 opening=true，闭合标签返回 opening=false。
// 跳过单/双引号属性内部字符，避免属性值里的 `<` 或 `>` 截断标签识别；
// 非引号区间内若出现额外 `<` 或 `>` 或未闭合引号，则视为无效标签返回 ok=false。
func rawTextTag(raw string) (name string, opening, ok bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 3 || s[0] != '<' || s[len(s)-1] != '>' {
		return "", false, false
	}
	i := 1
	for i < len(s)-1 && isASCIIHTMLSpace(s[i]) {
		i++
	}
	closing := false
	if i < len(s)-1 && s[i] == '/' {
		closing = true
		i++
		for i < len(s)-1 && isASCIIHTMLSpace(s[i]) {
			i++
		}
	}
	nameStart := i
	for i < len(s)-1 && isASCIITagNameChar(s[i]) {
		i++
	}
	if i == nameStart {
		return "", false, false
	}
	tag := strings.ToLower(s[nameStart:i])
	if !isRawTextElementName(tag) {
		return "", false, false
	}
	if closing {
		for i < len(s)-1 && isASCIIHTMLSpace(s[i]) {
			i++
		}
		if i != len(s)-1 {
			return "", false, false
		}
		return tag, false, true
	}
	// 起始标签名之后只能是 >、/ 或空白加属性，避免把 <script:foo> 等误判为 <script>。
	if i < len(s)-1 && s[i] != '/' && !isASCIIHTMLSpace(s[i]) {
		return "", false, false
	}
	var quote byte
	for i < len(s)-1 {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
		} else {
			switch ch {
			case '"', '\'':
				quote = ch
			case '<', '>':
				return "", false, false
			}
		}
		i++
	}
	if quote != 0 {
		return "", false, false
	}
	return tag, true, true
}

// OmittedSpans 返回随原始 HTML 的 script/style/textarea/title 正文一起被删除的冻结占位符。
// 这些片段不会再出现在正文里；做冻结/还原核对的调用方要把它们算作“已省略”。
func (d *Document) OmittedSpans() map[string]bool {
	if len(d.omittedSpans) == 0 {
		return nil
	}
	out := make(map[string]bool, len(d.omittedSpans))
	for k := range d.omittedSpans {
		out[k] = true
	}
	return out
}

// dropRawTextBodies 遍历所有含行内节点的块容器，跨行内格式节点删除原始 HTML 的 script/style/textarea/title 正文。
func (d *Document) dropRawTextBodies() {
	if d.tree == nil {
		return
	}
	var blocks []ast.Node
	_ = ast.Walk(d.tree, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && isInlineHostBlock(n) && n.ChildCount() > 0 {
			blocks = append(blocks, n)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	for _, blk := range blocks {
		activeTag := ""
		d.pruneRawTextContainer(blk, &activeTag)
	}
}

func isInlineHostBlock(n ast.Node) bool {
	if n == nil || n.Type() != ast.TypeBlock {
		return false
	}
	for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if ch.Type() == ast.TypeInline {
			return true
		}
	}
	return false
}

func (d *Document) containsRawTextCloser(n ast.Node, target string) bool {
	if target == "" || n == nil {
		return false
	}
	if rm, ok := n.(*ast.RawHTML); ok {
		cname, copen, cok := rawTextTag(string(rm.Segments.Value(d.source)))
		return cok && !copen && cname == target
	}
	for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if d.containsRawTextCloser(ch, target) {
			return true
		}
	}
	return false
}

func (d *Document) pruneRawTextContainer(container ast.Node, activeTag *string) {
	for n := container.FirstChild(); n != nil; {
		next := n.NextSibling()
		if *activeTag == "" {
			if rm, ok := n.(*ast.RawHTML); ok {
				if name, opening, cok := rawTextTag(string(rm.Segments.Value(d.source))); cok && opening {
					*activeTag = name
				}
			} else if n.ChildCount() > 0 {
				d.pruneRawTextContainer(n, activeTag)
			}
			n = next
			continue
		}
		if rm, ok := n.(*ast.RawHTML); ok {
			if cname, copen, cok := rawTextTag(string(rm.Segments.Value(d.source))); cok && !copen && cname == *activeTag {
				*activeTag = ""
				n = next
				continue
			}
		}
		if n.ChildCount() > 0 && d.containsRawTextCloser(n, *activeTag) {
			d.pruneRawTextContainer(n, activeTag)
			if n.ChildCount() == 0 {
				container.RemoveChild(container, n)
			}
			n = next
			continue
		}
		d.collectOmittedSpans(n)
		container.RemoveChild(container, n)
		n = next
	}
}

// collectOmittedSpans 递归收集节点本身及其子树里的冻结占位符。
func (d *Document) collectOmittedSpans(n ast.Node) {
	if d.omittedSpans == nil {
		d.omittedSpans = map[string]bool{}
	}
	switch v := n.(type) {
	case *ast.Text:
		d.noteOmitted(string(v.Segment.Value(d.source)))
	case *ast.String:
		d.noteOmitted(string(v.Value))
	case *ast.RawHTML:
		for i := 0; i < v.Segments.Len(); i++ {
			seg := v.Segments.At(i)
			d.noteOmitted(string(seg.Value(d.source)))
		}
	case *ast.Link:
		d.noteOmitted(string(v.Destination))
		d.noteOmitted(string(v.Title))
	case *ast.AutoLink:
		d.noteOmitted(string(v.URL(d.source)))
		d.noteOmitted(string(v.Label(d.source)))
	case *ast.Image:
		d.noteOmitted(string(v.Destination))
		d.noteOmitted(string(v.Title))
	}
	for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
		d.collectOmittedSpans(ch)
	}
}

func (d *Document) noteOmitted(s string) {
	if !strings.Contains(s, "⟦M") {
		return
	}
	if d.omittedSpans == nil {
		d.omittedSpans = map[string]bool{}
	}
	for _, key := range renderPhRe.FindAllString(s, -1) {
		raw, ok := d.spans[key]
		if !ok || d.omittedSpans[key] {
			continue
		}
		d.omittedSpans[key] = true
		d.noteOmitted(raw)
	}
}
