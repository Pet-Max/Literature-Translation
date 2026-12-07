package typstconv

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"

	"literature-translation/internal/render"
)

var docPhRe = regexp.MustCompile(`⟦M\d+⟧`)

// ImageResolved 描述图片资源解析结果。
type ImageResolved struct {
	TypstPath   string // 传入 Typst #image(...) 的安全路径
	SkipNetwork bool   // 网络图片跳过（与 WebView2 CSP 一致）
	DataImage   bool   // 来自 data: URI 解码
	Warning     string // 可选提示
}

// DocOptions 控制 Markdown 文档到 Typst 源码的转换。
type DocOptions struct {
	Render           render.Options
	FontPreset       string // "songti" | "heiti" | "custom"
	CustomFontFamily string
	CustomFontPath   string
	FontStack        *FontStack
	StrokeWidth      string
	ResolveImage     func(src string) (ImageResolved, error)
}

// ConvertError 表示文档转换因自研不支持或无法判定的构造而整体中止。
type ConvertError struct {
	Kind    FormulaKind
	Pos     int
	HasPos  bool
	Reason  string
	Snippet string
	Cause   error
}

func (e *ConvertError) Error() string {
	posInfo := ""
	if e.HasPos || e.Pos > 0 {
		posInfo = fmt.Sprintf("（位置偏移 %d）", e.Pos)
	}
	if e.Snippet != "" {
		return fmt.Sprintf("%s%s（片段：%s）", e.Reason, posInfo, e.Snippet)
	}
	return e.Reason + posInfo
}

func (e *ConvertError) Unwrap() error { return e.Cause }

// ConvertStats 记录一次文档转换的全部核对统计。
type ConvertStats struct {
	InputBytes           int                `json:"input_bytes"`
	OutputBytes          int                `json:"output_bytes"`
	TexFixes             render.TexFixStats `json:"tex_fixes,omitempty"`
	TexAffected          int                `json:"tex_affected"`
	RawHTMLOmitted       int                `json:"raw_html_omitted"`
	DisplayFormulas      int                `json:"display_formulas"`
	InlineFormulas       int                `json:"inline_formulas"`
	TaggedFormulas       int                `json:"tagged_formulas"`
	AutoNumberedFormulas int                `json:"auto_numbered_formulas"`
	FormulaErrors        int                `json:"formula_errors"`
	FormulaErrorsKnown   bool               `json:"formula_errors_known"`
	Tables               int                `json:"tables"`
	CodeBlocks           int                `json:"code_blocks"`
	Images               int                `json:"images"`
	NetworkImagesSkipped int                `json:"network_images_skipped"`
	DataImages           int                `json:"data_images"`
	MarkersSkipped       int                `json:"markers_skipped"`
	BoldStrokedRuns      int                `json:"bold_stroked_runs"`
	BoldStrokedChars     int                `json:"bold_stroked_chars"`
	BoldTrueRuns         int                `json:"bold_true_runs"`
	BoldUncoveredChars   int                `json:"bold_uncovered_chars"`
	MissingGlyphCount    int                `json:"missing_glyph_count,omitempty"`
	MissingGlyphSamples  []string           `json:"missing_glyph_samples,omitempty"`
	FontDecisions        []FontDecision     `json:"font_decisions,omitempty"`
	SpanCheckTotal       int                `json:"span_check_total"`
	SpanCheckAccounted   int                `json:"span_check_accounted"`
	Warnings             []string           `json:"warnings,omitempty"`
}

// DocResult 是一次文档转换的产出。
type DocResult struct {
	Typst       string
	Stats       ConvertStats
	HelperLines map[string][2]int
}

// Convert 使用共用前端 render.Parse 解析 Markdown，并把文档树转换成完整的 Typst 源码。
func Convert(md string, opt DocOptions) (DocResult, error) {
	var res DocResult
	res.Stats.InputBytes = len(md)
	res.Stats.FormulaErrorsKnown = true

	preset := normalizeTypstPreset(opt.FontPreset)
	stack := opt.FontStack
	if stack == nil {
		stack = DefaultFontStack(preset, opt.CustomFontFamily, opt.CustomFontPath)
	}
	res.Stats.FontDecisions = stack.Decisions()

	strokeW := strings.TrimSpace(opt.StrokeWidth)
	if strokeW == "" {
		strokeW = "0.031em"
	}

	doc := render.Parse(md, opt.Render)
	ctx := &docCtx{
		doc:          doc,
		src:          doc.Source(),
		opt:          opt,
		stack:        stack,
		strokeW:      strokeW,
		stats:        &res.Stats,
		accounted:    make(map[string]bool),
		markersSeen:  make(map[string]bool),
		resolveImage: opt.ResolveImage,
	}

	var coverTyp, coverPlain string
	if !opt.Render.NoCoverTitle && doc.Title != "" {
		if doc.HasCoverH1() {
			var err error
			coverTyp, coverPlain, err = ctx.renderCoverH1(doc.Title)
			if err != nil {
				return res, err
			}
		} else {
			coverPlain = doc.Title
			coverTyp = escapeTypstMarkup(doc.Title)
		}
	} else if doc.Title != "" {
		coverPlain = doc.Title
	}

	var body strings.Builder
	if err := ctx.emitBlocks(&body, doc.Tree(), ""); err != nil {
		return res, err
	}

	// 核对每一个冻结占位符是否均已明确归属，不得静默遗漏。
	res.Stats.SpanCheckTotal = doc.SpanCount()
	res.Stats.SpanCheckAccounted = len(ctx.accounted)
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		return res, &ConvertError{
			Kind:   FormulaUnsupported,
			Reason: fmt.Sprintf("内容发射核对失败：共 %d 处冻结片段，仅处理 %d 处", res.Stats.SpanCheckTotal, res.Stats.SpanCheckAccounted),
		}
	}

	if fixes, affected := doc.TeXStats(); len(fixes) > 0 || affected > 0 {
		if res.Stats.TexFixes == nil {
			res.Stats.TexFixes = render.TexFixStats{}
		}
		for k, v := range fixes {
			res.Stats.TexFixes[k] += v
		}
		res.Stats.TexAffected += affected
	}

	var out strings.Builder
	out.WriteString(ctx.preamble(coverPlain))
	if coverTyp != "" {
		out.WriteString("#align(center)[#block(below: 0.9em)[#text(size: 1.55em, weight: \"bold\")[" + coverTyp + "]]]\n\n")
	}
	if opt.Render.TOC {
		out.WriteString(ctx.tocBlock())
	}
	out.WriteString(body.String())

	res.Typst = out.String()
	res.Stats.OutputBytes = len(res.Typst)
	res.HelperLines = computeHelperLines(res.Typst)
	return res, nil
}

func normalizeTypstPreset(p string) string {
	switch p {
	case "heiti", "custom":
		return p
	default:
		return "songti"
	}
}

type docCtx struct {
	doc          *render.Document
	src          []byte
	opt          DocOptions
	stack        *FontStack
	strokeW      string
	stats        *ConvertStats
	accounted    map[string]bool
	markersSeen  map[string]bool
	resolveImage func(src string) (ImageResolved, error)

	eqSeq    int
	inBold   bool
	inHeader bool
	boldBuf  []boldRun
}

func (c *docCtx) renderCoverH1(raw string) (typ string, plain string, err error) {
	subDoc := render.Parse("# "+raw, render.Options{NoCoverTitle: true})
	subCtx := &docCtx{
		doc:          subDoc,
		src:          subDoc.Source(),
		opt:          c.opt,
		stack:        c.stack,
		strokeW:      c.strokeW,
		stats:        c.stats,
		accounted:    make(map[string]bool),
		markersSeen:  make(map[string]bool),
		resolveImage: c.resolveImage,
	}
	var typBuf, plainBuf strings.Builder
	for n := subDoc.Tree().FirstChild(); n != nil; n = n.NextSibling() {
		if err := subCtx.emitInlineOnly(&typBuf, n); err != nil {
			return "", "", err
		}
		subCtx.collectPlain(&plainBuf, n)
	}
	subCtx.flushBold(&typBuf)
	if len(subCtx.accounted) != subDoc.SpanCount() {
		return "", "", &ConvertError{
			Kind:   FormulaUnsupported,
			Reason: "封面标题存在未处理的冻结片段",
		}
	}
	if fixes, affected := subDoc.TeXStats(); len(fixes) > 0 || affected > 0 {
		if c.stats.TexFixes == nil {
			c.stats.TexFixes = render.TexFixStats{}
		}
		for k, v := range fixes {
			c.stats.TexFixes[k] += v
		}
		c.stats.TexAffected += affected
	}
	return strings.TrimSpace(typBuf.String()), strings.TrimSpace(plainBuf.String()), nil
}

// preamble 生成 Typst 文档前导配置（页面尺寸、字体栈、数学字体及四个受控溢出保护宏）。
func (c *docCtx) preamble(docTitle string) string {
	pageFill, zhInk := zhColors(c.opt.Render.ZhBg)
	enFill, enInk := enColors(c.opt.Render.EnBg)
	families := c.stack.Families()
	if len(families) == 0 {
		families = []string{"Times New Roman", "SimSun"}
	}
	fontTuple := typstStringTuple(families)
	mathFamilies := append([]string{"New Computer Modern Math"}, families...)
	mathTuple := typstStringTuple(mathFamilies)

	pageFillRule := ""
	if pageFill != "" {
		pageFillRule = "\n  fill: rgb(\"" + pageFill + "\"),"
	}
	enFillRule := "none"
	if enFill != "" {
		enFillRule = "rgb(\"" + enFill + "\")"
	}

	return fmt.Sprintf(`#set document(title: %s)
#set page(
  paper: "a4",
  margin: (top: 0.78in, bottom: 0.78in, left: 0.70in, right: 0.70in),%s
  footer: context align(center)[
    #set text(size: 8.4pt, fill: rgb("#666666"))
    — #counter(page).display() / #counter(page).final().first() —
  ],
)
#set text(
  font: %s,
  size: 11.25pt,
  lang: "zh",
  fill: rgb("%s"),
)
#set smartquote(enabled: false)
#set par(leading: 0.75em, spacing: 0.85em, justify: true)
#show heading: set text(weight: "bold")
#show heading: set block(above: 1.5em, below: 0.55em)
#show heading.where(level: 1): set text(size: 1.35em)
#show heading.where(level: 2): set text(size: 1.20em)
#show heading.where(level: 3): set text(size: 1.08em)
#show heading.where(level: 4): set text(size: 1.00em)
#show heading.where(level: 5): set text(size: 0.83em)
#show heading.where(level: 6): set text(size: 0.67em)
#show link: set text(fill: rgb("#2E5A57"))
#show math.equation: set text(font: %s, size: 1.06em)
#let bstroke(body) = context text(stroke: %s + text.fill)[#body]
#let enquote(body) = block(
  width: 100%%,
  fill: %s,
  inset: (x: 11pt, y: 6pt),
  radius: (right: 4pt),
)[
  #set text(size: 0.94em, fill: rgb("%s"))
  #show heading: set heading(outlined: false, bookmarked: false)
  #body
]
#let fitdisp(body, tag: none) = context {
  let base = text.size
  layout(avail => {
    let tagbox = if tag == none { none } else { pad(left: 8pt)[#tag] }
    let tagw = if tagbox == none { 0pt } else { measure(tagbox).width }
    let maxw = avail.width - tagw
    let w = measure(body).width
    let ratio = if maxw <= 0pt { 0.0 } else if w > maxw { maxw / w } else { 1.0 }
    if maxw <= 0pt or ratio * base < 4.5pt {
      panic("LIT-DISP-OVERFLOW")
    }
    let warnmeta = if ratio < 0.55 { [#metadata("lit-small-formula")<lit-small-formula>] } else { none }
    let fitted = if ratio < 1.0 {
      scale(x: ratio * 100%%, y: ratio * 100%%, reflow: true)[#body]
    } else {
      body
    }
    if tagbox == none {
      block(width: 100%%, above: 0.7em, below: 0.7em)[#warnmeta#align(center, fitted)]
    } else if w + 2 * tagw <= avail.width {
      block(width: 100%%, above: 0.7em, below: 0.7em)[#warnmeta#grid(
        columns: (tagw, 1fr, tagw),
        align: (left, center + horizon, right + horizon),
        [], fitted, tagbox,
      )]
    } else {
      block(width: 100%%, above: 0.7em, below: 0.7em)[#warnmeta#grid(
        columns: (1fr, auto),
        align: (center + horizon, right + horizon),
        fitted, tagbox,
      )]
    }
  })
}
#let fitcode(body) = context {
  let base = 9.9pt
  layout(avail => {
    set text(font: ("Consolas", "DejaVu Sans Mono"), size: base)
    let innerw = avail.width - 22pt
    let w = measure(body).width
    let fs = if w > innerw and innerw > 0pt { base * (innerw / w) } else { base }
    if fs < 4.5pt {
      panic("LIT-CODE-OVERFLOW")
    }
    set text(size: fs)
    block(
      width: 100%%,
      fill: rgb("#f4f4ef"),
      stroke: 0.5pt + rgb("#d8dad2"),
      radius: 3.75pt,
      inset: (x: 11pt, y: 8pt),
    )[#body]
  })
}
#let fitimg(img) = layout(avail => {
  let maxh = 8.8in
  let sz = measure(img)
  if sz.width <= 0pt or sz.height <= 0pt {
    align(center, img)
  } else {
    let s = calc.min(1.0, calc.min(avail.width / sz.width, maxh / sz.height))
    let h = sz.height * s
    if h > maxh + 0.01pt {
      panic("LIT-IMG-OVERFLOW")
    }
    align(center, block(breakable: false, scale(x: s * 100%%, y: s * 100%%, reflow: true)[#img]))
  }
})
#let fittbl(cols, body) = layout(avail => {
  if cols > 0 and avail.width / cols < 18pt {
    panic("LIT-TBL-OVERFLOW")
  }
  show table.cell: set par(justify: false)
  show table.cell: it => {
    show raw.where(block: false): r => if r.text.clusters().len() >= 8 {
      r.text.clusters().map(c => box(text(font: ("Consolas", "DejaVu Sans Mono"), size: 0.85em, c))).join()
    } else { r }
    show regex("[A-Za-z0-9_./:-]{8,}"): w => w.text.clusters().map(c => box(c)).join()
    it
  }
  body
})

`, typstString(docTitle), pageFillRule, fontTuple, zhInk, mathTuple, c.strokeW, enFillRule, enInk)
}

func (c *docCtx) tocBlock() string {
	return `#context if query(heading.where(outlined: true)).any(h => h.level <= 3) [
  #block(
    width: 100%,
    fill: rgb("#fafaf7"),
    stroke: 0.5pt + rgb("#d8dad2"),
    radius: 4.5pt,
    inset: (x: 13pt, y: 8pt),
    below: 1.5em,
  )[
    #text(weight: "bold", fill: rgb("#2E5A57"))[目录]
    #v(0.25em)
    #outline(title: none, depth: 3, indent: 1.3em)
  ]
]

`
}

func typstStringTuple(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = typstString(s)
	}
	if len(parts) == 1 {
		return "(" + parts[0] + ",)"
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func zhColors(key string) (pageFill, ink string) {
	switch key {
	case "cream":
		return "#fafaf7", "#4a4436"
	case "cool":
		return "#f0f4f7", "#33414e"
	case "teal":
		return "#eef3f1", "#1f4a44"
	case "warm":
		return "#f5f3ee", "#4e453a"
	default:
		return "", "#1e2320"
	}
}

func enColors(key string) (fill, ink string) {
	switch key {
	case "cool":
		return "#f0f4f7", "#3e4c54"
	case "teal":
		return "#eef3f1", "#2E5A57"
	case "warm":
		return "#f5f3ee", "#4a4640"
	case "none":
		return "", "#555b55"
	default:
		return "#fafaf7", "#555b55"
	}
}

func (c *docCtx) emitBlocks(b *strings.Builder, node ast.Node, indent string) error {
	for ch := node.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if err := c.emitBlock(b, ch, indent); err != nil {
			return err
		}
	}
	return nil
}

func (c *docCtx) emitBlock(b *strings.Builder, n ast.Node, indent string) error {
	switch v := n.(type) {
	case *ast.Heading:
		var line strings.Builder
		if err := c.emitInlineChildren(&line, v); err != nil {
			return err
		}
		c.flushBold(&line)
		b.WriteString(indent + "#heading(level: " + strconv.Itoa(v.Level) + ")[" + strings.TrimSpace(line.String()) + "]\n\n")
	case *ast.Paragraph:
		if handled, err := c.tryEmitStandaloneSpan(b, v, indent); err != nil || handled {
			return err
		}
		var line strings.Builder
		if err := c.emitInlineChildren(&line, v); err != nil {
			return err
		}
		c.flushBold(&line)
		txt := strings.TrimSpace(line.String())
		if txt != "" {
			b.WriteString(indent + txt + "\n\n")
		}
	case *ast.TextBlock:
		if handled, err := c.tryEmitStandaloneSpan(b, v, indent); err != nil || handled {
			return err
		}
		var line strings.Builder
		if err := c.emitInlineChildren(&line, v); err != nil {
			return err
		}
		c.flushBold(&line)
		txt := strings.TrimSpace(line.String())
		if txt != "" {
			b.WriteString(indent + txt + "\n")
		}
	case *ast.Blockquote:
		b.WriteString(indent + "#enquote[\n")
		if err := c.emitBlocks(b, v, indent+"  "); err != nil {
			return err
		}
		b.WriteString(indent + "]\n\n")
	case *ast.List:
		if v.IsOrdered() && v.Start != 1 && v.Start >= 0 {
			b.WriteString(indent + "#enum(\n")
			b.WriteString(indent + "  start: " + strconv.Itoa(v.Start) + ",\n")
			for ch := v.FirstChild(); ch != nil; ch = ch.NextSibling() {
				var itemBuf strings.Builder
				if err := c.emitBlocks(&itemBuf, ch, ""); err != nil {
					return err
				}
				trimmed := strings.TrimRight(itemBuf.String(), "\n")
				b.WriteString(indent + "  [\n")
				if trimmed != "" {
					for _, ln := range strings.Split(trimmed, "\n") {
						if ln == "" {
							b.WriteString("\n")
						} else {
							b.WriteString(indent + "    " + ln + "\n")
						}
					}
				}
				b.WriteString(indent + "  ],\n")
			}
			b.WriteString(indent + ")\n\n")
			return nil
		}
		for ch := v.FirstChild(); ch != nil; ch = ch.NextSibling() {
			marker := "- "
			if v.IsOrdered() {
				marker = "+ "
			}
			var itemBuf strings.Builder
			if err := c.emitBlocks(&itemBuf, ch, ""); err != nil {
				return err
			}
			itemLines := strings.Split(strings.TrimRight(itemBuf.String(), "\n"), "\n")
			for i, ln := range itemLines {
				if i == 0 {
					b.WriteString(indent + marker + ln + "\n")
				} else if ln == "" {
					b.WriteString("\n")
				} else {
					b.WriteString(indent + "  " + ln + "\n")
				}
			}
		}
		b.WriteString("\n")
	case *ast.FencedCodeBlock:
		lang := c.restoreCodePlaceholders(string(v.Language(c.src)))
		if v.Info != nil {
			c.markOmittedPlaceholders(string(v.Info.Segment.Value(c.src)))
		}
		var code strings.Builder
		for i := 0; i < v.Lines().Len(); i++ {
			seg := v.Lines().At(i)
			code.Write(seg.Value(c.src))
		}
		c.emitCodeBlock(b, indent, lang, c.restoreCodePlaceholders(strings.TrimSuffix(code.String(), "\n")))
	case *ast.CodeBlock:
		var code strings.Builder
		for i := 0; i < v.Lines().Len(); i++ {
			seg := v.Lines().At(i)
			code.Write(seg.Value(c.src))
		}
		c.emitCodeBlock(b, indent, "", c.restoreCodePlaceholders(strings.TrimSuffix(code.String(), "\n")))
	case *ast.ThematicBreak:
		b.WriteString(indent + "#line(length: 100%, stroke: 0.5pt + rgb(\"#d8dad2\"))\n\n")
	case *extast.Table:
		if err := c.emitTable(b, v, indent); err != nil {
			return err
		}
	case *ast.HTMLBlock:
		c.stats.RawHTMLOmitted++
		for i := 0; i < v.Lines().Len(); i++ {
			seg := v.Lines().At(i)
			c.markOmittedPlaceholders(string(seg.Value(c.src)))
		}
	case *ast.LinkReferenceDefinition:
		// 未引用或带标题的链接引用定义本身不向正文输出，显式核销其中的冻结占位符，防止 SpanCheck 误报。
		c.markOmittedPlaceholders(string(v.Label))
		c.markOmittedPlaceholders(string(v.Destination))
		c.markOmittedPlaceholders(string(v.Title))
		for i := 0; i < v.Lines().Len(); i++ {
			seg := v.Lines().At(i)
			c.markOmittedPlaceholders(string(seg.Value(c.src)))
		}
	default:
		if err := c.emitBlocks(b, n, indent); err != nil {
			return err
		}
	}
	return nil
}

// tryEmitStandaloneSpan 处理只包含单个双语标记、围栏代码块或行间公式占位符的段落/文本块。
func (c *docCtx) tryEmitStandaloneSpan(b *strings.Builder, block ast.Node, indent string) (bool, error) {
	ch := block.FirstChild()
	if ch == nil || ch.NextSibling() != nil {
		return false, nil
	}
	txtNode, ok := ch.(*ast.Text)
	if !ok {
		return false, nil
	}
	s := strings.TrimSpace(string(txtNode.Segment.Value(c.src)))
	if !strings.HasPrefix(s, "⟦M") || !strings.HasSuffix(s, "⟧") {
		return false, nil
	}
	if c.doc.IsMarker(s) {
		if !c.markersSeen[s] {
			c.markersSeen[s] = true
			c.stats.MarkersSkipped++
		}
		return true, nil
	}
	raw, ok := c.doc.Span(s)
	if !ok {
		return false, nil
	}
	if render.IsFencedCodeSpan(raw) {
		c.accounted[s] = true
		lang, code := render.UnpackFencedCode(raw)
		c.emitCodeBlock(b, indent, lang, code)
		return true, nil
	}
	if render.IsDisplayMathSpan(raw) {
		c.accounted[s] = true
		return true, c.emitDisplayFormulaSpan(b, indent, raw)
	}
	return false, nil
}

func (c *docCtx) emitCodeBlock(b *strings.Builder, indent, lang, code string) {
	c.stats.CodeBlocks++
	if lang == "" {
		b.WriteString(indent + "#fitcode(raw(block: true, " + typstStringPreserveLF(code) + "))\n\n")
		return
	}
	b.WriteString(indent + "#fitcode(raw(block: true, lang: " + typstString(lang) + ", " + typstStringPreserveLF(code) + "))\n\n")
}

func typstStringPreserveLF(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
		case '\t':
			b.WriteString(`\t`)
		default:
			if unicode.IsControl(r) {
				b.WriteByte(' ')
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (c *docCtx) emitTable(b *strings.Builder, tbl *extast.Table, indent string) error {
	c.stats.Tables++
	var header []string
	var bodyRows [][]string
	maxCols := 0

	for r := tbl.FirstChild(); r != nil; r = r.NextSibling() {
		switch rowNode := r.(type) {
		case *extast.TableHeader:
			c.inHeader = true
			for cell := rowNode.FirstChild(); cell != nil; cell = cell.NextSibling() {
				var cb strings.Builder
				if err := c.emitInlineChildren(&cb, cell); err != nil {
					c.inHeader = false
					return err
				}
				c.flushBold(&cb)
				header = append(header, strings.TrimSpace(cb.String()))
			}
			c.inHeader = false
			if len(header) > maxCols {
				maxCols = len(header)
			}
		case *extast.TableRow:
			var rowCells []string
			for cell := rowNode.FirstChild(); cell != nil; cell = cell.NextSibling() {
				var cb strings.Builder
				if err := c.emitInlineChildren(&cb, cell); err != nil {
					return err
				}
				c.flushBold(&cb)
				rowCells = append(rowCells, strings.TrimSpace(cb.String()))
			}
			c.markExtraTableRowCols(rowNode.Pos(), len(tbl.Alignments))
			if len(rowCells) > maxCols {
				maxCols = len(rowCells)
			}
			bodyRows = append(bodyRows, rowCells)
		}
	}
	if maxCols == 0 {
		return nil
	}

	// 计算定宽列比例，防止宽表横向溢出页面并避免对整表做 scale。
	colSpec := tableColumnWidths(maxCols, header, bodyRows)
	alignList := make([]string, maxCols)
	for i := 0; i < maxCols; i++ {
		al := extast.AlignNone
		if i < len(tbl.Alignments) {
			al = tbl.Alignments[i]
		}
		switch al {
		case extast.AlignCenter:
			alignList[i] = "center"
		case extast.AlignRight:
			alignList[i] = "right"
		default:
			alignList[i] = "left"
		}
	}

	cellFont := "0.95em"
	cellInset := "(x: 9pt, y: 4.5pt)"
	if maxCols >= 7 {
		cellFont = "0.72em"
		cellInset = "(x: 3pt, y: 2.5pt)"
	}

	b.WriteString(indent + "#block(width: 100%, above: 1em, below: 1em)[#set text(size: " + cellFont + ")\n")
	b.WriteString(indent + "  #fittbl(" + strconv.Itoa(maxCols) + ", table(\n")
	b.WriteString(indent + "    columns: (" + strings.Join(colSpec, ", ") + "),\n")
	b.WriteString(indent + "    align: (" + strings.Join(alignList, ", ") + "),\n")
	b.WriteString(indent + "    stroke: 0.5pt + rgb(\"#d8dad2\"),\n")
	b.WriteString(indent + "    fill: (x, y) => if y == 0 { rgb(\"#f1f2ec\") },\n")
	b.WriteString(indent + "    inset: " + cellInset + ",\n")
	if len(header) > 0 {
		for len(header) < maxCols {
			header = append(header, "")
		}
		b.WriteString(indent + "    table.header(")
		for _, cell := range header {
			if cell == "" {
				b.WriteString("[], ")
			} else {
				b.WriteString("[#strong[" + cell + "]], ")
			}
		}
		b.WriteString("),\n")
	}
	for _, row := range bodyRows {
		for len(row) < maxCols {
			row = append(row, "")
		}
		b.WriteString(indent + "    ")
		for _, cell := range row {
			b.WriteString("[" + cell + "], ")
		}
		b.WriteString("\n")
	}
	b.WriteString(indent + "  ))\n")
	b.WriteString(indent + "]\n\n")
	return nil
}

var (
	typstMarkupStripRe = regexp.MustCompile(`#(?:bstroke|strong)\[|#\{emph\[|#link\("[^"]*"\)\[|\]`)
	typstRawWrapRe     = regexp.MustCompile(`#raw\("([^"]*)"\)`)
)

func visibleCellWidth(cell string) int {
	clean := typstRawWrapRe.ReplaceAllString(cell, "$1")
	clean = typstMarkupStripRe.ReplaceAllString(clean, "")
	clean = strings.TrimSpace(clean)
	units := 0
	for _, r := range clean {
		if r >= 0x2E80 {
			units += 2
		} else {
			units++
		}
	}
	return units
}

func tableColumnWidths(maxCols int, header []string, bodyRows [][]string) []string {
	weights := make([]int, maxCols)
	for i := range weights {
		weights[i] = 8
	}
	measureRow := func(row []string, pad int) {
		for i := 0; i < len(row) && i < maxCols; i++ {
			w := visibleCellWidth(row[i]) + pad
			if w > 36 {
				w = 36
			}
			if w > weights[i] {
				weights[i] = w
			}
		}
	}
	measureRow(header, 2)
	for _, r := range bodyRows {
		measureRow(r, 0)
	}
	out := make([]string, maxCols)
	for i, w := range weights {
		out[i] = strconv.Itoa(w) + "fr"
	}
	return out
}

func (c *docCtx) emitInlineOnly(b *strings.Builder, n ast.Node) error {
	switch n.(type) {
	case *ast.Paragraph, *ast.TextBlock, *ast.Heading:
		return c.emitInlineChildren(b, n)
	default:
		return c.emitInline(b, n)
	}
}

func (c *docCtx) emitInlineChildren(b *strings.Builder, n ast.Node) error {
	for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if err := c.emitInline(b, ch); err != nil {
			return err
		}
	}
	return nil
}

func (c *docCtx) emitInline(b *strings.Builder, n ast.Node) error {
	switch v := n.(type) {
	case *ast.Text:
		txt := string(v.Segment.Value(c.src))
		if err := c.emitInlineText(b, txt, !v.IsRaw()); err != nil {
			return err
		}
		if v.HardLineBreak() {
			c.flushBold(b)
			b.WriteString(" \\\n")
		} else if v.SoftLineBreak() {
			c.pushTextOrWrite(b, "\n")
		}
	case *ast.String:
		if err := c.emitInlineText(b, string(v.Value), !v.IsCode() && !v.IsRaw()); err != nil {
			return err
		}
	case *ast.CodeSpan:
		c.flushBold(b)
		b.WriteString(`#raw(` + typstString(c.restoreCodePlaceholders(c.codeSpanText(v))) + `)`)
	case *ast.Emphasis:
		if v.Level == 2 {
			if c.inBold || c.inHeader {
				return c.emitInlineChildren(b, v)
			}
			c.inBold = true
			err := c.emitInlineChildren(b, v)
			c.flushBold(b)
			c.inBold = false
			return err
		}
		c.flushBold(b)
		var inner strings.Builder
		if err := c.emitInlineChildren(&inner, v); err != nil {
			return err
		}
		c.flushBold(&inner)
		b.WriteString("#{emph[" + inner.String() + "]}")
	case *ast.Link:
		c.flushBold(b)
		var inner strings.Builder
		if err := c.emitInlineChildren(&inner, v); err != nil {
			return err
		}
		c.flushBold(&inner)
		c.markOmittedPlaceholders(string(v.Title))
		dest := c.restoreCodePlaceholders(string(v.Destination))
		if !isSafeLinkDest(dest) {
			b.WriteString(inner.String())
			return nil
		}
		b.WriteString(`#link(` + typstString(dest) + `)[` + inner.String() + `]`)
	case *ast.AutoLink:
		c.flushBold(b)
		url := c.restoreCodePlaceholders(string(v.URL(c.src)))
		label := c.restoreCodePlaceholders(string(v.Label(c.src)))
		if !isSafeLinkDest(url) {
			b.WriteString(escapeTypstMarkup(label))
			return nil
		}
		b.WriteString(`#link(` + typstString(url) + `)[` + escapeTypstMarkup(label) + `]`)
	case *ast.Image:
		c.flushBold(b)
		c.markNodePlaceholdersOmitted(v)
		c.markOmittedPlaceholders(string(v.Title))
		return c.emitImage(b, c.restoreCodePlaceholders(string(v.Destination)))
	case *ast.RawHTML:
		c.stats.RawHTMLOmitted++
		for i := 0; i < v.Segments.Len(); i++ {
			seg := v.Segments.At(i)
			c.markOmittedPlaceholders(string(seg.Value(c.src)))
		}
	default:
		return c.emitInlineChildren(b, n)
	}
	return nil
}

func isSafeLinkDest(dest string) bool {
	d := strings.TrimSpace(dest)
	if d == "" {
		return false
	}
	lower := strings.ToLower(d)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "vbscript:") || strings.HasPrefix(lower, "data:") {
		return false
	}
	return true
}

func (c *docCtx) emitImage(b *strings.Builder, dest string) error {
	c.stats.Images++
	if c.resolveImage != nil {
		resolved, err := c.resolveImage(dest)
		if err != nil {
			return &ConvertError{Kind: FormulaUnsupported, Reason: err.Error(), Snippet: dest, Cause: err}
		}
		if resolved.Warning != "" {
			c.stats.Warnings = append(c.stats.Warnings, resolved.Warning)
		}
		if resolved.SkipNetwork {
			c.stats.NetworkImagesSkipped++
			return nil
		}
		if resolved.DataImage {
			c.stats.DataImages++
		}
		p := filepath.ToSlash(resolved.TypstPath)
		b.WriteString("\n#fitimg(image(" + typstString(p) + "))\n")
		return nil
	}
	lower := strings.ToLower(strings.TrimSpace(dest))
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "//") {
		c.stats.NetworkImagesSkipped++
		return nil
	}
	if strings.HasPrefix(lower, "data:") {
		return &ConvertError{Kind: FormulaUnsupported, Reason: "自研导出尚未提供 data: 图片解码路径", Snippet: dest[:minInt(len(dest), 40)]}
	}
	rel := render.RelativeImageURL(dest)
	b.WriteString("\n#fitimg(image(" + typstString(filepath.ToSlash(rel)) + "))\n")
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// pushTextOrWrite 记录字形覆盖并将普通文本写入输出；处于非表头加粗上下文时，
// 按字体族粗体能力分段缓存在 boldBuf 中，由 flushBold 合并输出。
func (c *docCtx) pushTextOrWrite(b *strings.Builder, plain string) {
	if plain == "" {
		return
	}
	c.recordGlyphCoverage(plain)
	if c.inBold && !c.inHeader {
		for _, r := range splitBoldRuns(plain, c.stack) {
			if n := len(c.boldBuf); n > 0 && c.boldBuf[n-1].kind == r.kind {
				c.boldBuf[n-1].text += r.text
				c.boldBuf[n-1].uncoveredN += r.uncoveredN
			} else {
				c.boldBuf = append(c.boldBuf, r)
			}
		}
		return
	}
	b.WriteString(escapeTypstMarkup(plain))
}

// flushBold 把 boldBuf 中已合并的加粗片段按真粗体（#strong）或描边模拟（#bstroke）刷写到输出并清空缓冲。
func (c *docCtx) flushBold(b *strings.Builder) {
	if len(c.boldBuf) == 0 {
		return
	}
	for _, piece := range c.boldBuf {
		esc := escapeTypstMarkup(piece.text)
		switch piece.kind {
		case boldRunStroke:
			c.stats.BoldStrokedRuns++
			c.stats.BoldStrokedChars += len([]rune(strings.TrimSpace(piece.text)))
			b.WriteString("#bstroke[" + esc + "]")
		case boldRunUncovered:
			c.stats.BoldUncoveredChars += piece.uncoveredN
			b.WriteString("#strong[" + esc + "]")
		default:
			c.stats.BoldTrueRuns++
			b.WriteString("#strong[" + esc + "]")
		}
	}
	c.boldBuf = c.boldBuf[:0]
}

func (c *docCtx) emitInlineText(b *strings.Builder, s string, decodeMD bool) error {
	emitPlain := func(chunk string) {
		if decodeMD {
			chunk = render.DecodeMarkdownText(chunk)
		}
		c.pushTextOrWrite(b, chunk)
	}
	if !strings.Contains(s, "⟦M") {
		emitPlain(s)
		return nil
	}
	pos := 0
	for pos < len(s) {
		loc := docPhRe.FindStringIndex(s[pos:])
		if loc == nil {
			emitPlain(s[pos:])
			break
		}
		if loc[0] > 0 {
			emitPlain(s[pos : pos+loc[0]])
		}
		key := s[pos+loc[0] : pos+loc[1]]
		if c.doc.IsMarker(key) {
			if !c.markersSeen[key] {
				c.markersSeen[key] = true
				c.stats.MarkersSkipped++
			}
		} else if raw, ok := c.doc.Span(key); ok {
			c.accounted[key] = true
			c.flushBold(b)
			if err := c.emitFrozenInline(b, raw); err != nil {
				return err
			}
		} else {
			emitPlain(key)
		}
		pos += loc[1]
	}
	return nil
}

func (c *docCtx) emitFrozenInline(b *strings.Builder, raw string) error {
	if render.IsFencedCodeSpan(raw) {
		lang, code := render.UnpackFencedCode(raw)
		c.emitCodeBlock(b, "", lang, code)
		return nil
	}
	if fnTag, inner, ok := render.UnwrapSupSubSpan(raw); ok {
		fn := "super"
		if fnTag == "<sub>" {
			fn = "sub"
		}
		if c.doc.IsProseSupSubContent(inner) {
			return c.emitInlineText(b, inner, false)
		}
		var subBuf strings.Builder
		if err := c.emitInlineText(&subBuf, inner, false); err != nil {
			return err
		}
		c.flushBold(&subBuf)
		b.WriteString("#" + fn + "[" + subBuf.String() + "]")
		return nil
	}
	if render.IsDisplayMathSpan(raw) {
		return c.emitDisplayFormulaSpan(b, "", raw)
	}
	// 行内公式
	c.stats.InlineFormulas++
	_, tex := c.doc.TeX(raw)
	res := Formula(tex, false)
	switch res.Kind {
	case FormulaUnsupported:
		return &ConvertError{Kind: res.Kind, Pos: res.Pos, HasPos: true, Reason: res.Reason, Snippet: tex}
	case FormulaRed:
		c.stats.FormulaErrors++
		b.WriteString(`#text(fill: rgb("#b42318"))[` + escapeTypstMarkup("公式渲染失败："+tex) + `]`)
		return nil
	default:
		code := strings.TrimSpace(res.Code)
		if code == "" {
			b.WriteString("#h(0pt)")
			return nil
		}
		b.WriteString("$" + code + "$")
		return nil
	}
}

func (c *docCtx) emitDisplayFormulaSpan(b *strings.Builder, indent, raw string) error {
	c.stats.DisplayFormulas++
	_, tex := c.doc.TeX(raw)
	res := Formula(tex, true)
	switch res.Kind {
	case FormulaUnsupported:
		return &ConvertError{Kind: res.Kind, Pos: res.Pos, HasPos: true, Reason: res.Reason, Snippet: tex}
	case FormulaRed:
		c.stats.FormulaErrors++
		b.WriteString(indent + `#block(width: 100%, above: 0.7em, below: 0.7em)[#align(center)[#text(fill: rgb("#b42318"))[` + escapeTypstMarkup("公式渲染失败："+tex) + `]]]` + "\n\n")
		return nil
	}
	if res.Env != "" {
		c.emitDisplayEnv(b, indent, res)
		return nil
	}
	tagArg := "none"
	if res.Tag != "" {
		c.stats.TaggedFormulas++
		tagArg = formatTagCode(res.Tag, res.Star)
	}
	code := strings.TrimSpace(res.Code)
	if code == "" {
		code = "#h(0pt)"
	}
	b.WriteString(indent + "#fitdisp($ " + code + " $, tag: " + tagArg + ")\n\n")
	return nil
}

func emitEnvHlines(b *strings.Builder, indent string, lines []bool) {
	if len(lines) == 0 {
		return
	}
	var strokes []string
	for _, dashed := range lines {
		if dashed {
			strokes = append(strokes, `line(length: 65%, stroke: (thickness: 0.5pt, paint: text.fill, dash: "dashed"))`)
		} else {
			strokes = append(strokes, `line(length: 65%, stroke: 0.5pt + text.fill)`)
		}
	}
	b.WriteString(indent + "#block(width: 100%, above: 0.15em, below: 0.15em)[#context align(center, stack(dir: ttb, spacing: 0.15em, " + strings.Join(strokes, ", ") + "))]\n")
}

func (c *docCtx) emitDisplayEnv(b *strings.Builder, indent string, res FormulaResult) {
	for idx, row := range res.Rows {
		if idx < len(res.Hlines) {
			emitEnvHlines(b, indent, res.Hlines[idx])
		}
		tagArg := "none"
		if row.Number {
			c.eqSeq++
			c.stats.AutoNumberedFormulas++
			tagArg = "[" + escapeTypstMarkup("("+strconv.Itoa(c.eqSeq)+")") + "]"
		} else if row.Tag != "" {
			c.stats.TaggedFormulas++
			tagArg = formatTagCode(row.Tag, row.Star)
		}
		e := texEnvs[res.Env]
		e.pairGap = e.pairGap || res.PairGap
		var eq string
		if len(row.Cells) <= 1 {
			cell := "#h(0pt)"
			if len(row.Cells) == 1 && strings.TrimSpace(row.Cells[0]) != "" {
				cell = row.Cells[0]
			}
			eq = "$ " + cell + " $"
		} else {
			single := []texEnvRow{{cells: make([]texEnvCell, len(row.Cells))}}
			for i, cell := range row.Cells {
				single[0].cells[i] = texEnvCell{code: cell, node: strings.TrimSpace(cell) != ""}
			}
			eq = "$ " + envCode(e, nil, "c", single, nil) + " $"
		}
		b.WriteString(indent + "#fitdisp(" + eq + ", tag: " + tagArg + ")\n")
		if idx+1 < len(res.Rows) && row.Gap != 0 {
			b.WriteString(indent + "#v(" + emLength(row.Gap) + ")\n")
		}
	}
	if len(res.Rows) < len(res.Hlines) {
		emitEnvHlines(b, indent, res.Hlines[len(res.Rows)])
	}
	b.WriteString("\n")
}

func formatTagCode(tagExpr string, star bool) string {
	if star {
		return "[#(" + tagExpr + ")]"
	}
	return "[\\(#(" + tagExpr + ")\\)]"
}

func (c *docCtx) collectPlain(b *strings.Builder, n ast.Node) {
	switch v := n.(type) {
	case *ast.Text:
		txt := string(v.Segment.Value(c.src))
		c.collectPlainText(b, txt, !v.IsRaw())
		if v.HardLineBreak() || v.SoftLineBreak() {
			b.WriteByte(' ')
		}
	case *ast.String:
		c.collectPlainText(b, string(v.Value), !v.IsCode() && !v.IsRaw())
	case *ast.CodeSpan:
		b.WriteString(c.restoreCodeLiteral(c.codeSpanText(v)))
	case *ast.RawHTML:
	default:
		for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
			c.collectPlain(b, ch)
		}
	}
}

// codeSpanText 提取行内代码段文本并统一 CRLF/CR 为 LF（防止 CRLF 在后续渲染中折算为两个空格）。
func (c *docCtx) codeSpanText(v *ast.CodeSpan) string {
	var cb strings.Builder
	for ch := v.FirstChild(); ch != nil; ch = ch.NextSibling() {
		if t, ok := ch.(*ast.Text); ok {
			cb.Write(t.Segment.Value(c.src))
		}
	}
	s := strings.ReplaceAll(cb.String(), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// markExtraTableRowCols 显式核销 GFM 表格数据行超出表头列数而被 goldmark 丢弃的尾部列占位符。
func (c *docCtx) markExtraTableRowCols(rowPos, headerCols int) {
	if headerCols <= 0 || rowPos < 0 || rowPos >= len(c.src) {
		return
	}
	eol := len(c.src)
	for k := rowPos; k < len(c.src); k++ {
		if c.src[k] == '\n' {
			eol = k
			break
		}
	}
	line := strings.TrimSpace(string(c.src[rowPos:eol]))
	pos, limit := 0, len(line)
	if len(line) > 0 && line[pos] == '|' {
		pos++
	}
	if len(line) > 0 && line[limit-1] == '|' {
		limit--
	}
	for col := 0; col < headerCols && pos < limit; col++ {
		closure := pos
		for ; closure < limit; closure++ {
			if line[closure] == '|' && (closure == 0 || line[closure-1] != '\\') {
				break
			}
		}
		pos = closure + 1
	}
	if pos < limit {
		c.markOmittedPlaceholders(line[pos:limit])
	}
}

func (c *docCtx) collectPlainText(b *strings.Builder, s string, decodeMD bool) {
	writePlain := func(chunk string) {
		if decodeMD {
			chunk = render.DecodeMarkdownText(chunk)
		}
		b.WriteString(chunk)
	}
	pos := 0
	for pos < len(s) {
		loc := docPhRe.FindStringIndex(s[pos:])
		if loc == nil {
			writePlain(s[pos:])
			break
		}
		writePlain(s[pos : pos+loc[0]])
		key := s[pos+loc[0] : pos+loc[1]]
		if c.doc.IsMarker(key) {
		} else if raw, ok := c.doc.Span(key); ok {
			if _, inner, isSup := render.UnwrapSupSubSpan(raw); isSup {
				c.collectPlainText(b, inner, false)
			} else if render.IsMathSpan(raw) {
				_, tex := c.doc.TeXNoStats(raw)
				b.WriteString(tex)
			}
		} else {
			writePlain(key)
		}
		pos += loc[1]
	}
}

// restoreCodeLiteral 只读还原代码字面值内的冻结占位符（保留定界符与标签），
// 不修改 accounted、markersSeen 或公式清洗统计，供纯文本元数据提取使用。
func (c *docCtx) restoreCodeLiteral(s string) string {
	if !strings.Contains(s, "⟦M") {
		return s
	}
	return docPhRe.ReplaceAllStringFunc(s, func(key string) string {
		if c.doc.IsMarker(key) {
			return ""
		}
		if raw, ok := c.doc.Span(key); ok {
			return c.restoreCodeLiteral(raw)
		}
		return key
	})
}

func (c *docCtx) restoreCodePlaceholders(s string) string {
	if !strings.Contains(s, "⟦M") {
		return s
	}
	return docPhRe.ReplaceAllStringFunc(s, func(key string) string {
		if c.doc.IsMarker(key) {
			if !c.markersSeen[key] {
				c.markersSeen[key] = true
				c.stats.MarkersSkipped++
			}
			return ""
		}
		if raw, ok := c.doc.Span(key); ok {
			c.accounted[key] = true
			return c.restoreCodePlaceholders(raw)
		}
		return key
	})
}

func (c *docCtx) markOmittedPlaceholders(s string) {
	if !strings.Contains(s, "⟦M") {
		return
	}
	for _, key := range docPhRe.FindAllString(s, -1) {
		if c.doc.IsMarker(key) {
			if !c.markersSeen[key] {
				c.markersSeen[key] = true
				c.stats.MarkersSkipped++
			}
		} else if raw, ok := c.doc.Span(key); ok {
			c.accounted[key] = true
			c.markOmittedPlaceholders(raw)
		}
	}
}

// markNodePlaceholdersOmitted 递归标记已省略节点（如图片 alt 子树）内的冻结占位符，
// 防止它们触发未记账中止，同时不向正文输出任何内容。
func (c *docCtx) markNodePlaceholdersOmitted(n ast.Node) {
	for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
		switch v := ch.(type) {
		case *ast.Text:
			c.markOmittedPlaceholders(string(v.Segment.Value(c.src)))
		case *ast.String:
			c.markOmittedPlaceholders(string(v.Value))
		case *ast.RawHTML:
			for i := 0; i < v.Segments.Len(); i++ {
				seg := v.Segments.At(i)
				c.markOmittedPlaceholders(string(seg.Value(c.src)))
			}
		case *ast.Link:
			c.markOmittedPlaceholders(string(v.Destination))
			c.markOmittedPlaceholders(string(v.Title))
			c.markNodePlaceholdersOmitted(v)
		case *ast.AutoLink:
			c.markOmittedPlaceholders(string(v.URL(c.src)))
			c.markOmittedPlaceholders(string(v.Label(c.src)))
		case *ast.Image:
			c.markOmittedPlaceholders(string(v.Destination))
			c.markOmittedPlaceholders(string(v.Title))
			c.markNodePlaceholdersOmitted(v)
		default:
			c.markNodePlaceholdersOmitted(ch)
		}
	}
}

// escapeTypstMarkup 把任意用户文本安全转义为 Typst 标记文本，确保任何特殊字符序列
// 都只能作为普通文字显示，不会触发脚本调用、注释、列表、标题或连字符替换。
func escapeTypstMarkup(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch r {
		case '\\', '#', '$', '@', '<', '>', '[', ']', '(', ')', '*', '_', '`', '~', '/':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '=', '+', '-':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '.':
			if i > 0 && runes[i-1] >= '0' && runes[i-1] <= '9' {
				b.WriteString(`\.`)
			} else {
				b.WriteRune(r)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (c *docCtx) recordGlyphCoverage(plain string) {
	if c.stack == nil || !c.stack.HasVerifiedCoverage() {
		return
	}
	for _, r := range plain {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Mn, r) || (r >= 0xFE00 && r <= 0xFE0F) || r == 0x200D {
			continue
		}
		if !c.stack.CoversRune(r) {
			c.stats.MissingGlyphCount++
			s := string(r)
			seen := false
			for _, ex := range c.stats.MissingGlyphSamples {
				if ex == s {
					seen = true
					break
				}
			}
			if !seen && len(c.stats.MissingGlyphSamples) < 5 {
				c.stats.MissingGlyphSamples = append(c.stats.MissingGlyphSamples, s)
			}
		}
	}
}

// computeHelperLines 定位前导宏中各受控溢出 panic 语句的 1-based 行号区间，
// 供导出器校验 Typst 短诊断是否确实来自本包生成的受控断言。
func computeHelperLines(typstSrc string) map[string][2]int {
	lines := strings.Split(typstSrc, "\n")
	out := make(map[string][2]int, 4)
	for _, code := range []string{"LIT-DISP-OVERFLOW", "LIT-CODE-OVERFLOW", "LIT-IMG-OVERFLOW", "LIT-TBL-OVERFLOW"} {
		needle := `panic("` + code + `")`
		for i, ln := range lines {
			if strings.Contains(ln, needle) {
				out[code] = [2]int{i + 1, i + 1}
				break
			}
		}
	}
	return out
}
