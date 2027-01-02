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
	FormulaFallback      bool // 仅在单条公式解析失败时标记并保留原始源码。
	Render               render.Options
	FontPreset           string // "songti" | "heiti" | "custom"
	CustomFontFamily     string
	CustomFontPath       string
	FontStack            *FontStack
	StrokeWidth          string
	LandscapeTables      map[int]bool
	PreferReadableTables bool // 仅支持局部横页重试的导出器开启。
	CellMathRawFallback  map[int]bool
	BreakTokens          map[string]bool // 两遍法重排时允许在纯文本节点补零宽换行机会的独立长串集合。
	ResolveImage         func(src string) (ImageResolved, error)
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
	Scientific                 render.ScientificAudit `json:"scientific"`
	RestrictedFormulas         int                    `json:"restricted_formulas,omitempty"`
	FormulaFallbacks           int                    `json:"formula_fallbacks"` // FormulaErrors 的子集
	InputBytes                 int                    `json:"input_bytes"`
	OutputBytes                int                    `json:"output_bytes"`
	TexFixes                   render.TexFixStats     `json:"tex_fixes,omitempty"`
	TexAffected                int                    `json:"tex_affected"`
	RawHTMLOmitted             int                    `json:"raw_html_omitted"`
	DisplayFormulas            int                    `json:"display_formulas"`
	InlineFormulas             int                    `json:"inline_formulas"`
	TaggedFormulas             int                    `json:"tagged_formulas"`
	AutoNumberedFormulas       int                    `json:"auto_numbered_formulas"`
	FormulaErrors              int                    `json:"formula_errors"`
	FormulaErrorsKnown         bool                   `json:"formula_errors_known"`
	TableMath                  int                    `json:"table_math,omitempty"`
	Tables                     int                    `json:"tables"`
	CodeBlocks                 int                    `json:"code_blocks"`
	Images                     int                    `json:"images"`
	NetworkImagesSkipped       int                    `json:"network_images_skipped"`
	DataImages                 int                    `json:"data_images"`
	MarkersSkipped             int                    `json:"markers_skipped"`
	BoldStrokedRuns            int                    `json:"bold_stroked_runs"`
	BoldStrokedChars           int                    `json:"bold_stroked_chars"`
	BoldTrueRuns               int                    `json:"bold_true_runs"`
	BoldUncoveredChars         int                    `json:"bold_uncovered_chars"`
	MissingGlyphCount          int                    `json:"missing_glyph_count,omitempty"`
	MissingGlyphSamples        []string               `json:"missing_glyph_samples,omitempty"`
	FontDecisions              []FontDecision         `json:"font_decisions,omitempty"`
	SpanCheckTotal             int                    `json:"span_check_total"`
	SpanCheckAccounted         int                    `json:"span_check_accounted"`
	BreakOpportunitiesInserted int                    `json:"break_opportunities_inserted,omitempty"`
	TableIncomplete            bool                   `json:"table_incomplete,omitempty"`
	FigureWarnings             []string               `json:"figure_warnings,omitempty"`
	TableDegradedWarnings      []string               `json:"table_degraded_warnings,omitempty"`
	Warnings                   []string               `json:"warnings,omitempty"`
}

// DocResult 是一次文档转换的产出。
type DocResult struct {
	Typst       string
	Stats       ConvertStats
	HelperLines map[string][2]int
	// LandscapeUnsupported 列出命中 LandscapeTables、却位于引用块或列表等容器内的表编号
	// （与 LandscapeTables 同一套从 0 起的编号，升序）。局部横页靠 #page 实现，而 Typst 不允许
	// 把页面配置嵌在容器里，这些表只能留在竖页按窄页宽度排版；导出层据此给出明确告警，
	// 不让它们冒充“已切换横向宽页”，也不静默缩小。
	LandscapeUnsupported []int
	// ContainerTables 按升序列出位于引用块、列表等容器内的表编号。
	ContainerTables []int
	// CellMathTable 按表内公式编号（Typst 源码里 fitcellmath 的 mid）给出所在表的编号，
	// 长度等于 Stats.TableMath。导出层用它把 Typst 报出的“字号偏小”公式归回所在的表。
	CellMathTable []int
}

// Convert 使用共用前端 render.Parse 解析 Markdown，并把文档树转换成完整的 Typst 源码。
func Convert(md string, opt DocOptions) (res DocResult, err error) {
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
	res.Stats.FigureWarnings = doc.FigureWarnings
	res.Stats.Warnings = append(res.Stats.Warnings, doc.FigureWarnings...)
	// A strict failure must also report the objects visited before the stop.
	defer func() {
		res.Stats.Scientific = doc.ScientificAudit()
		res.Stats.RestrictedFormulas = doc.RestrictedFormulas()
		res.Stats.Warnings = append(res.Stats.Warnings, res.Stats.Scientific.Warnings()...)
		res.Stats.TexFixes, res.Stats.TexAffected = doc.TeXStats()
	}()
	for _, w := range doc.TableAudit.AllWarnings() {
		if doc.TableAudit.Incomplete {
			res.Stats.TableIncomplete = true
			return res, fmt.Errorf("%s", doc.TableAudit.Warning())
		}
		res.Stats.TableDegradedWarnings = append(res.Stats.TableDegradedWarnings, w)
		res.Stats.Warnings = append(res.Stats.Warnings, w)
	}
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
	// 共用前端在解析后删除了原始 HTML 的脚本/样式正文，其中的冻结占位符不会再出现在正文里。
	// 先把它们核销，后面的逐段核对才不会把这些片段当成“静默遗漏”而中止导出。
	for key := range doc.OmittedSpans() {
		ctx.markOmittedPlaceholders(key)
	}

	var coverTyp, coverPlain string
	if !opt.Render.NoCoverTitle && doc.Title != "" {
		if doc.HasCoverH1() {
			var err error
			coverTyp, coverPlain, err = ctx.renderCoverH1()
			if err != nil {
				return res, err
			}
			if coverPlain == "" {
				coverPlain = strings.TrimSpace(opt.Render.Title)
			}
		} else {
			coverPlain = doc.Title
			coverTyp = escapeTypstMarkup(doc.Title)
		}
	} else if doc.Title != "" {
		coverPlain = doc.Title
	}

	var body strings.Builder
	emitErr := ctx.emitBlocks(&body, doc.Tree(), "")
	res.LandscapeUnsupported = ctx.landscapeUnsupported
	res.ContainerTables = ctx.containerTables
	res.CellMathTable = ctx.cellMathTable
	if emitErr != nil {
		return res, emitErr
	}

	// 核对每一个冻结占位符是否均已明确归属，不得静默遗漏。
	res.Stats.TableMath = ctx.cellMathID
	res.Stats.SpanCheckTotal = doc.SpanCount()
	res.Stats.SpanCheckAccounted = len(ctx.accounted)
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		return res, &ConvertError{
			Kind:   FormulaUnsupported,
			Reason: fmt.Sprintf("内容发射核对失败：共 %d 处冻结片段，仅处理 %d 处", res.Stats.SpanCheckTotal, res.Stats.SpanCheckAccounted),
		}
	}

	var out strings.Builder
	out.WriteString(ctx.preamble(coverPlain))
	if ctx.aligned {
		out.WriteString(sharedAlignment)
	}
	if res.Stats.FormulaFallbacks > 0 {
		// 按字面文本输出，不作为 Typst 代码求值；通过公共 litrawsrc 辅助函数分段包装，
		// 使超长记号在窄单元格内顺畅换行且无需逐字符建盒。
		out.WriteString(`
#let formulasource(src) = text(fill: rgb("#b42318"), size: 0.88em)[
  #strong[【公式未排版 · 原始源码】]#litrawsrc(src)
]
`)
	}
	if res.Stats.FormulaErrors > res.Stats.FormulaFallbacks {
		// FormulaRed 必须保留用户原始冻结公式（含定界符），非可执行文本且允许长串折行。
		out.WriteString(`
#let formulaerror(src) = text(fill: rgb("#b42318"), size: 0.88em)[
  #strong[公式渲染失败：]#litrawsrc(src)
]
`)
	}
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
	aligned      bool
	doc          *render.Document
	src          []byte
	opt          DocOptions
	stack        *FontStack
	strokeW      string
	stats        *ConvertStats
	accounted    map[string]bool
	markersSeen  map[string]bool
	resolveImage func(src string) (ImageResolved, error)

	eqSeq            int
	inBold           bool
	inHeader         bool
	inTable          bool
	curTableID       int
	curTableFlipped  bool
	curTableCanWiden bool
	inLandscapePage  bool
	// landscapeUnsupported 记录请求了局部横页却在容器内、切不了横页的表编号。
	landscapeUnsupported []int
	// containerTables 记录位于引用块、列表等容器内的表编号；cellMathTable 按表内公式编号
	// （fitcellmath 的 mid）给出所在表的编号。
	containerTables []int
	cellMathTable   []int
	curCellCol      int
	curCellColspan  int
	tableCount      int
	cellMathID      int
	boldBuf         []boldRun
	cellSample      *strings.Builder
	cellPlain       *strings.Builder
	cellHasMath     bool
}

func (c *docCtx) renderCoverH1() (typ string, plain string, err error) {
	subDoc := c.doc.CoverDocument()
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
	// 封面一级标题里的行内 script/style 等原始文本正文同样会被共用前端删除，
	// 先核销其中的冻结占位符，避免封面标题因公式/代码被省略而触发未处理片段拒导。
	for key := range subDoc.OmittedSpans() {
		subCtx.markOmittedPlaceholders(key)
	}
	var typBuf, plainBuf strings.Builder
	for n := subDoc.Tree().FirstChild(); n != nil; n = n.NextSibling() {
		if err := subCtx.emitInlineOnly(&typBuf, n); err != nil {
			return "", "", err
		}
		subCtx.collectPlain(&plainBuf, n)
	}
	subCtx.flushBold(&typBuf)
	c.aligned = c.aligned || subCtx.aligned
	if len(subCtx.accounted) != subDoc.SpanCount() {
		return "", "", &ConvertError{
			Kind:   FormulaUnsupported,
			Reason: "封面标题存在未处理的冻结片段",
		}
	}

	return strings.TrimSpace(typBuf.String()), strings.TrimSpace(plainBuf.String()), nil
}

// preamble 生成 Typst 文档前导配置（页面尺寸、字体栈、数学字体及六个受控溢出保护宏：
// fitdisp、fitcode、fitimg、fitcellmath、fittbl、autotbl）。
func (c *docCtx) preamble(docTitle string) string {
	pageFill, zhInk := zhColors(c.opt.Render.ZhBg)
	enFill, enInk := enColors(c.opt.Render.EnBg)
	families := c.stack.Families()
	if len(families) == 0 {
		families = []string{"Times New Roman", "SimSun"}
	}
	textFamilies := append([]string(nil), families...)
	for _, fallbackFam := range []string{"New Computer Modern Math", "DejaVu Sans Mono"} {
		found := false
		for _, fam := range textFamilies {
			if fam == fallbackFam {
				found = true
				break
			}
		}
		if !found {
			textFamilies = append(textFamilies, fallbackFam)
		}
	}
	fontTuple := typstStringTuple(textFamilies)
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
// litrawsrc：按换行拆行后每 6 个字素集群封装为不可断小盒，使红框兜底源码在窄列内稳妥折行。
#let litrawsrc(src) = src.split("\n").map(line => line.clusters().chunks(6).map(ch => box(text(ch.join()))).join()).join(linebreak())
#let fitdisp(body, tag: none, raw: none) = context {
  let base = text.size
  layout(avail => {
    let tagbox = if tag == none { none } else { pad(left: 8pt)[#tag] }
    let tagw = if tagbox == none { 0pt } else { measure(tagbox).width }
    let maxw = avail.width - tagw
    let w = measure(body).width
    let ratio = if maxw <= 0pt { 0.0 } else if w > maxw { maxw / w } else { 1.0 }
    if maxw <= 0pt or ratio * base < 4.5pt {
      if raw != none {
        return block(width: 100%%, above: 0.7em, below: 0.7em)[#metadata("lit-disp-fallback")<lit-disp-fallback>#text(fill: rgb("#b42318"), size: 0.88em)[#strong[【公式过宽 · 原始源码】]#litrawsrc(raw)]]
      }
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
#let fitdisprows(rows, raw) = context {
  let base = text.size
  layout(avail => {
    let overflow = false
    for item in rows {
      let tw = if item.tag == none { 0pt } else { measure(pad(left: 8pt)[#item.tag]).width }
      let maxw = avail.width - tw
      let w = measure(item.body).width
      let ratio = if maxw <= 0pt { 0.0 } else if w > maxw { maxw / w } else { 1.0 }
      if maxw <= 0pt or ratio * base < 4.5pt {
        overflow = true
        break
      }
    }
    if overflow {
      block(width: 100%%, above: 0.7em, below: 0.7em)[#metadata("lit-disp-fallback")<lit-disp-fallback>#text(fill: rgb("#b42318"), size: 0.88em)[#strong[【公式过宽 · 原始源码】]#litrawsrc(raw)]]
    } else {
      for item in rows {
        item.before
        fitdisp(item.body, tag: item.tag)
        item.after
      }
    }
  })
}
// #fitcode 对超宽代码块先等比缩小至 7.5pt；若仍溢出则按最宽不可折断词项再缩容，
// 避免单个长标识符冲出边距或让多字节 UTF-8 短词误判最宽词宽。
#let fitcode(body) = context {
  let base = 9.9pt
  layout(avail => {
    set text(font: ("Consolas", "DejaVu Sans Mono"), size: base)
    let innerw = avail.width - 22pt
    let w = measure(body).width
    let fs = base
    if innerw <= 0pt {
      fs = 0pt
    } else if w > innerw {
      let singlefs = base * (innerw / w)
      if singlefs >= 7.5pt {
        fs = singlefs
      } else {
        let seen = (:)
        for ln in body.text.split("\n") { for t in ln.split(regex("[\s\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}]+")) { if t != "" and t not in seen { seen.insert(t, true) } } }
        let toks = seen.keys()
        let cands = (toks.sorted(key: t => -t.clusters().len()).slice(0, calc.min(8, toks.len())) + toks.sorted(key: t => -t.len()).slice(0, calc.min(4, toks.len()))).dedup()
        let maxtok = 0pt
        for t in cands { maxtok = calc.max(maxtok, measure(raw(t)).width) }
        fs = if maxtok > innerw { calc.min(8.5pt, base * (innerw / maxtok)) } else { 8.5pt }
      }
    }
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
#let needlandscape(tbl) = panic("LIT-TBL-NEED-LANDSCAPE:" + str(tbl))
#let fitcellmath(body, maxw, tbl: 0, mid: 0, flipped: false, goal: 0.0, frac-inline: false) = context {
  let base = text.size
  let w = measure(body).width
  if maxw == none or maxw <= 0pt or w <= maxw {
    body
  } else {
    let ratio = maxw / w
    if ratio * base < 4.5pt or (not flipped and ratio < goal) {
      if not flipped {
        needlandscape(tbl)
      } else {
        panic("LIT-TBL-MATH-OVERFLOW:" + str(tbl) + ":" + str(mid))
      }
    } else {
      let effective = ratio * base * (if frac-inline { 0.7 } else { 1.0 })
      let wm = if ratio < 0.70 or effective < 6pt { [#metadata(mid)<lit-small-cell>] } else { none }
      [#wm#scale(x: ratio * 100%%, y: ratio * 100%%, reflow: true)[#body]]
    }
  }
}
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
#let autotbl(cols, pad, samples, bodyFn, tbl: 0, can-widen: false) = layout(avail => {
  if cols > 0 and avail.width / cols < 18pt {
    if can-widen {
      needlandscape(tbl)
    }
    return fittbl(cols, [])
  }
  let ideal = range(cols).map(_ => 20pt)
  let math-cols = range(cols).map(_ => false)
  let data-min = range(cols).map(_ => 0pt)
  for s in samples {
    let rawW = measure(s.body).width
    // Allow for the box-per-cluster break fallback and border rounding.
    let cw = (if s.wrap { calc.min(rawW, 180pt) } else { rawW }) + 1.5pt
    if s.cs == 1 and s.col < cols {
      if s.math { math-cols.at(s.col) = true }
      if s.keep { data-min.at(s.col) = calc.max(data-min.at(s.col), cw) }
      ideal.at(s.col) = calc.max(ideal.at(s.col), cw)
    } else if s.cs > 1 and s.col + s.cs <= cols {
      let covered = range(s.col, s.col + s.cs)
      let curSum = covered.map(j => ideal.at(j)).sum() + 6pt * (s.cs - 1)
      if cw > curSum {
        let add = (cw - curSum) / s.cs
        for j in covered {
          ideal.at(j) = ideal.at(j) + add
          if s.math { math-cols.at(j) = true }
        }
      }
    }
  }
  // Inset and measured widths must always use the same chosen padding.
  let room = (avail.width - ideal.sum()) / cols
  let pad = if room >= pad { pad } else { calc.max(room, 6pt) }
  let ideal = ideal.map(w => w + pad)
  let total = ideal.sum()
  let tracks = if total <= avail.width {
    let extra = (avail.width - total) / cols
    ideal.map(w => w + extra)
  } else {
    let avg = avail.width / cols
    let floors = range(cols).map(j => {
      let min-text = calc.max(20pt + pad, avg * 0.45, data-min.at(j) + pad)
      calc.min(ideal.at(j), if math-cols.at(j) { avg } else { min-text })
    })
    let floorSum = floors.sum()
    if floorSum >= avail.width {
      floors.map(f => f * (avail.width / floorSum))
    } else {
      let rem = avail.width - floorSum
      let needs = range(cols).map(j => (ideal.at(j) - floors.at(j)) * (if math-cols.at(j) { 2.5 } else { 1.0 }))
      // Cap each preferred track at its natural width, then share unspent space.
      let needSum = needs.sum()
      let first = if needSum <= 0pt {
        floors
      } else {
        range(cols).map(j => calc.min(ideal.at(j), floors.at(j) + rem * (needs.at(j) / needSum)))
      }
      let left = avail.width - first.sum()
      let unmet = total - first.sum()
      if unmet <= 0pt or left <= 0pt {
        first
      } else {
        range(cols).map(j => first.at(j) + left * ((ideal.at(j) - first.at(j)) / unmet))
      }
    }
  }
  let cellw(c, cs: 1) = calc.max(4pt, range(c, calc.min(cols, c + cs)).map(j => tracks.at(j)).sum() - pad)
  fittbl(cols, bodyFn(tracks, cellw, pad / 2))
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
	for ch := node.FirstChild(); ch != nil; {
		n := c.landscapeIntro(ch)
		if n == 0 {
			next := ch.NextSibling()
			if err := c.emitBlock(b, ch, indent); err != nil {
				return err
			}
			ch = next
			continue
		}
		// 标题与表注跟表格排在同一张横向页上，不留在前一张纵页与表格分离。
		b.WriteString(indent + "#page(flipped: true)[\n")
		sib := ch
		for i := 0; i < n; i++ {
			next := sib.NextSibling()
			if err := c.emitBlock(b, sib, indent+"  "); err != nil {
				return err
			}
			sib = next
		}
		c.inLandscapePage = true
		err := c.emitTable(b, sib.(*extast.Table), indent+"  ")
		c.inLandscapePage = false
		if err != nil {
			return err
		}
		b.WriteString(indent + "]\n\n")
		ch = sib.NextSibling()
	}
	return nil
}

// landscapeIntro 返回从 from 起、应随下一张横页表格一起排到横向页的前导块数量。
// 规则与浏览器路线一致：紧邻表格的防拆散表注段，加上其前的连续标题；表格不切横页时为 0。
// 其间没有别的表格，所以下一张表的编号就是 c.tableCount。
func (c *docCtx) landscapeIntro(from ast.Node) int {
	// 引导块只为顶层表格服务：横页块不能嵌在引用块、列表等容器里（见 emitTable），
	// 容器内的标题和表注照常留在原位，不跟着表格找横页块。
	if _, topLevel := from.Parent().(*ast.Document); !topLevel {
		return 0
	}
	n, sawCaption := 0, false
	for s := from; s != nil; s = s.NextSibling() {
		switch v := s.(type) {
		case *extast.Table:
			if c.opt.LandscapeTables[c.tableCount] {
				return n
			}
			return 0
		case *ast.Heading:
			if sawCaption {
				return 0
			}
			n++
		case *ast.Paragraph:
			if sawCaption || !c.doc.KeepWithNext(v) {
				return 0
			}
			sawCaption, n = true, n+1
		case *ast.HTMLBlock:
			if !c.isHTMLComment(v) {
				return 0
			}
			// 纯注释块不产生版面，不隔断标题与表格；计入引导块，照常经 emitBlock 核销。
			n++
		default:
			return 0
		}
	}
	return 0
}

// isHTMLComment 判断 HTML 块是否只是一条注释（不输出任何版面内容）。
func (c *docCtx) isHTMLComment(v *ast.HTMLBlock) bool {
	var text strings.Builder
	for i := 0; i < v.Lines().Len(); i++ {
		seg := v.Lines().At(i)
		text.Write(seg.Value(c.src))
	}
	if v.HasClosure() {
		text.Write(v.ClosureLine.Value(c.src))
	}
	trimmed := strings.TrimSpace(text.String())
	return strings.HasPrefix(trimmed, "<!--") && strings.HasSuffix(trimmed, "-->") && !strings.Contains(strings.TrimSuffix(strings.TrimPrefix(trimmed, "<!--"), "-->"), "-->")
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
		if c.doc.KeepWithNext(v) {
			var inner strings.Builder
			if handled, err := c.tryEmitStandaloneSpan(&inner, v, indent); err != nil {
				return err
			} else if !handled {
				var line strings.Builder
				if err := c.emitInlineChildren(&line, v); err != nil {
					return err
				}
				c.flushBold(&line)
				if txt := strings.TrimSpace(line.String()); txt != "" {
					inner.WriteString(indent + txt + "\n")
				}
			}
			if content := strings.TrimSpace(inner.String()); content != "" {
				b.WriteString(indent + "#block(width: 100%, sticky: true)[\n" + strings.TrimRight(inner.String(), "\n") + "\n" + indent + "]\n\n")
			}
			return nil
		}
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
		if v.HasClosure() {
			c.markOmittedPlaceholders(string(v.ClosureLine.Value(c.src)))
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
	} else {
		b.WriteString(indent + "#fitcode(raw(block: true, lang: " + typstString(lang) + ", " + typstStringPreserveLF(code) + "))\n\n")
	}
	c.writeSampleBox()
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
	plan := c.doc.TablePlan(tbl)
	headerRows := 1
	if plan != nil {
		headerRows = plan.HeaderRows
	}
	var rawRows []ast.Node
	maxCols := 0
	for r := tbl.FirstChild(); r != nil; r = r.NextSibling() {
		switch rowNode := r.(type) {
		case *extast.TableHeader, *extast.TableRow:
			rawRows = append(rawRows, rowNode)
			colCount := 0
			for cell := rowNode.FirstChild(); cell != nil; cell = cell.NextSibling() {
				colCount++
			}
			if colCount > maxCols {
				maxCols = colCount
			}
		}
	}
	if maxCols == 0 || len(rawRows) == 0 {
		return nil
	}

	tblID := c.tableCount
	c.tableCount++
	flipped := c.opt.LandscapeTables != nil && c.opt.LandscapeTables[tblID]
	_, topLevel := tbl.Parent().(*ast.Document)

	covered, anchors := buildTypstSpanLookup(len(rawRows), maxCols, plan)
	allRows := make([][]typstCellData, len(rawRows))
	c.inTable = true
	c.curTableID = tblID
	// flipped 只表示“局部横页已请求过，不要再要”：表内公式低于 4.5pt 时按 LIT-TBL-MATH-OVERFLOW
	// 处理（开启「异常公式标红继续导出」时据此退回源码），而不是再次请求横页。它不等于表格真的排进了横页块。
	c.curTableFlipped = flipped
	// curTableCanWiden 仅在顶层表格、允许横页重试且尚未请求横页时为 true；
	// 处于引用块/列表等容器内或已切换横页的表不再触发 LIT-TBL-NEED-LANDSCAPE。
	c.curTableCanWiden = topLevel && c.opt.PreferReadableTables && !flipped
	if !topLevel {
		c.containerTables = append(c.containerTables, tblID)
	}
	if flipped && !topLevel {
		// 局部横页靠 #page(flipped: true) 实现，Typst 不允许把页面配置嵌在引用块、列表等容器里
		// （报 page configuration is not allowed inside of containers）。容器内的表即使请求了横页
		// 也只能留在竖页、按容器内的窄页宽度排版；记下编号交给导出层明示，而不是编译失败。
		c.landscapeUnsupported = append(c.landscapeUnsupported, tblID)
	}
	defer func() {
		c.inTable = false
		c.curTableFlipped = false
		c.curTableCanWiden = false
		c.inHeader = false
		c.cellSample = nil
		c.cellPlain = nil
		c.cellHasMath = false
	}()
	mathStart := c.cellMathID
	for rowIdx, rowNode := range rawRows {
		isHdr := headerRows > 0 && rowIdx < headerRows
		c.inHeader = isHdr
		var rowCells []typstCellData
		colIdx := 0
		for cell := rowNode.FirstChild(); cell != nil; cell = cell.NextSibling() {
			if colIdx < maxCols && covered[rowIdx][colIdx] && (anchors[[2]int{rowIdx, colIdx}] == render.TableSpan{}) {
				c.markNodePlaceholdersOmitted(cell)
				rowCells = append(rowCells, typstCellData{})
				colIdx++
				continue
			}
			c.curCellCol = colIdx
			c.curCellColspan = 1
			if sp, ok := anchors[[2]int{rowIdx, colIdx}]; ok && sp.ColSpan > 1 {
				c.curCellColspan = sp.ColSpan
			}
			var cb, sb, pb strings.Builder
			c.cellSample = &sb
			c.cellPlain = &pb
			c.cellHasMath = false
			err := c.emitInlineChildren(&cb, cell)
			c.flushBold(&cb)
			c.cellSample = nil
			c.cellPlain = nil
			if err != nil {
				return err
			}
			rowCells = append(rowCells, typstCellData{
				body:       strings.TrimSpace(cb.String()),
				sampleBody: strings.TrimSpace(sb.String()),
				hasMath:    c.cellHasMath,
				plainWidth: visibleUnits(strings.TrimSpace(pb.String())),
			})
			colIdx++
		}
		c.inHeader = false
		allRows[rowIdx] = rowCells
	}
	// 表内公式编号在发射单元格时连续分配，这一段全部属于当前表。导出层据此把 Typst 报出的
	// “字号偏小”公式归回所在的表，再结合表是否在容器内，判断是不是容器里切不了横页的宽表。
	for mid := mathStart; mid < c.cellMathID; mid++ {
		c.cellMathTable = append(c.cellMathTable, tblID)
	}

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
	cellInset := "(x: insetX, y: 4.5pt)"
	cellPad := "18pt"
	if maxCols >= 7 {
		cellFont = []string{"0.88em", "0.84em", "0.80em", "0.76em", "0.72em"}[min(maxCols-7, 4)]
		cellInset = "(x: insetX, y: 2.5pt)"
		cellPad = "6pt"
	}

	samples := buildTypstTableSamples(maxCols, allRows, headerRows, anchors, covered)
	blockIndent := indent
	// 只有顶层表能排进横页块：容器内请求了横页的表没有可进的横页块（landscapeIntro 同样只认顶层）。
	if flipped && topLevel && !c.inLandscapePage {
		b.WriteString(indent + "#page(flipped: true)[\n")
		blockIndent = indent + "  "
	}
	b.WriteString(blockIndent + "#block(width: 100%, above: 1em, below: 1em)[#set text(size: " + cellFont + ")\n")
	b.WriteString(blockIndent + "  #autotbl(" + strconv.Itoa(maxCols) + ", " + cellPad + ", (\n")
	for _, sm := range samples {
		wrapStr := "false"
		if sm.wrap {
			wrapStr = "true"
		}
		b.WriteString(blockIndent + "    (col: " + strconv.Itoa(sm.col) + ", cs: " + strconv.Itoa(sm.cs) + ", wrap: " + wrapStr + ", math: " + strconv.FormatBool(sm.math) + ", keep: " + strconv.FormatBool(sm.keep) + ", body: [" + sm.body + "]),\n")
	}
	b.WriteString(blockIndent + "  ), (cols, cellw, insetX) => table(\n")
	b.WriteString(blockIndent + "    columns: cols,\n")
	b.WriteString(blockIndent + "    align: (" + strings.Join(alignList, ", ") + "),\n")
	b.WriteString(blockIndent + "    stroke: 0.5pt + rgb(\"#d8dad2\"),\n")
	if headerRows > 0 {
		b.WriteString(blockIndent + "    fill: (x, y) => if y < " + strconv.Itoa(headerRows) + " { rgb(\"#f1f2ec\") },\n")
	}
	b.WriteString(blockIndent + "    inset: " + cellInset + ",\n")

	formatCell := func(r, col int, content string, strongHdr bool) string {
		if covered[r][col] && (anchors[[2]int{r, col}] == render.TableSpan{}) {
			return ""
		}
		inner := "[]"
		if content != "" {
			if strongHdr {
				inner = "[#strong[" + content + "]]"
			} else {
				inner = "[" + content + "]"
			}
		}
		if sp, ok := anchors[[2]int{r, col}]; ok && (sp.RowSpan > 1 || sp.ColSpan > 1) {
			var args []string
			if sp.ColSpan > 1 {
				args = append(args, "colspan: "+strconv.Itoa(sp.ColSpan))
			}
			if sp.RowSpan > 1 {
				args = append(args, "rowspan: "+strconv.Itoa(sp.RowSpan))
			}
			return "table.cell(" + strings.Join(args, ", ") + ")" + inner
		}
		return inner
	}

	if headerRows > 0 && headerRows <= len(allRows) {
		b.WriteString(blockIndent + "    table.header(\n")
		for r := 0; r < headerRows; r++ {
			b.WriteString(blockIndent + "      ")
			row := allRows[r]
			for col := 0; col < maxCols; col++ {
				cell := ""
				if col < len(row) {
					cell = row[col].body
				}
				if out := formatCell(r, col, cell, true); out != "" {
					b.WriteString(out + ", ")
				}
			}
			b.WriteString("\n")
		}
		b.WriteString(blockIndent + "    ),\n")
	}
	bodyStart := headerRows
	if bodyStart < 0 || bodyStart > len(allRows) {
		bodyStart = 0
	}
	for r := bodyStart; r < len(allRows); r++ {
		row := allRows[r]
		b.WriteString(blockIndent + "    ")
		for col := 0; col < maxCols; col++ {
			cell := ""
			if col < len(row) {
				cell = row[col].body
			}
			if out := formatCell(r, col, cell, false); out != "" {
				b.WriteString(out + ", ")
			}
		}
		b.WriteString("\n")
	}
	b.WriteString(blockIndent + "  ), tbl: " + strconv.Itoa(tblID) + ", can-widen: " + strconv.FormatBool(c.curTableCanWiden) + ")\n")
	b.WriteString(blockIndent + "]\n\n")
	if flipped && topLevel && !c.inLandscapePage {
		b.WriteString(indent + "]\n\n")
	}
	return nil
}

type typstTableSample struct {
	col  int
	cs   int
	wrap bool
	math bool
	keep bool
	body string
}

// typstCellData 在单遍构建表格单元格时同步产出正式排版内容与采样安全测量样本，
// 避免对已序列化的 Typst 文本做二次字符串重写而把用户字面内容解释为代码调用。
type typstCellData struct {
	body       string
	sampleBody string
	hasMath    bool
	plainWidth int
}

func (c *docCtx) writeSample(s string) {
	if c.cellSample != nil {
		c.cellSample.WriteString(s)
	}
}

func (c *docCtx) writeSamplePlain(s string) {
	if c.cellPlain != nil {
		c.cellPlain.WriteString(s)
	}
}

func (c *docCtx) writeSampleBox() {
	if c.cellSample != nil {
		c.cellSample.WriteString("#box(width: 48pt)")
	}
	if c.cellPlain != nil {
		c.cellPlain.WriteString("#box(width: 48pt)")
	}
}

func buildTypstTableSamples(maxCols int, allRows [][]typstCellData, headerRows int, anchors map[[2]int]render.TableSpan, covered [][]bool) []typstTableSample {
	type cand struct {
		score  int
		sample typstTableSample
	}
	// Bound measurement by column count, not row count. Keep a header, a short
	// atomic value, prose and two maths independently: long notes must not
	// evict the only formula, nor may two equations evict a column heading.
	bestSingle := make([][5]cand, maxCols)
	bestSpan := make(map[[2]int]cand)
	var spanOrder [][2]int

	for r, row := range allRows {
		isHdr := r < headerRows
		for col := 0; col < len(row) && col < maxCols; col++ {
			if covered[r][col] && (anchors[[2]int{r, col}] == render.TableSpan{}) {
				continue
			}
			cd := row[col]
			safe := cd.sampleBody
			if safe == "" {
				continue
			}
			if isHdr {
				safe = "#strong[" + safe + "]"
			}
			hasMath := cd.hasMath
			plainLen := cd.plainWidth
			wrap := !hasMath && !isHdr && plainLen > 28
			score := plainLen
			if hasMath {
				score += 40
			}
			cs := 1
			if sp, ok := anchors[[2]int{r, col}]; ok && sp.ColSpan > 1 {
				cs = sp.ColSpan
			}
			sm := typstTableSample{col: col, cs: cs, wrap: wrap, math: hasMath, keep: !hasMath && !isHdr && plainLen <= 14, body: safe}
			item := cand{score: score, sample: sm}
			if cs > 1 {
				k := [2]int{col, cs}
				old, exists := bestSpan[k]
				if !exists {
					spanOrder = append(spanOrder, k)
				}
				if !exists || (hasMath && !old.sample.math) || (hasMath == old.sample.math && score > old.score) {
					bestSpan[k] = item
				}
				continue
			}
			list := &bestSingle[col]
			slot := 0
			switch {
			case hasMath:
				slot = 3
				if list[3].score > list[4].score {
					slot = 4
				}
			case isHdr:
				slot = 1
			case sm.keep:
				slot = 2
			}
			if list[slot].sample.body == "" || score > list[slot].score {
				list[slot] = item
			}
		}
	}
	var out []typstTableSample
	for _, list := range bestSingle {
		for _, cd := range list {
			if cd.sample.body != "" {
				out = append(out, cd.sample)
			}
		}
	}
	// Independent budget for spans even when ordinary tracks used all slots.
	spanLimit := len(out) + 48
	for _, math := range []bool{true, false} {
		for _, key := range spanOrder {
			if s := bestSpan[key].sample; s.math == math {
				out = append(out, s)
				if len(out) >= spanLimit {
					return out
				}
			}
		}
	}
	return out
}

func buildTypstSpanLookup(rows, cols int, plan *render.TablePlan) ([][]bool, map[[2]int]render.TableSpan) {
	covered := make([][]bool, rows)
	for i := range covered {
		covered[i] = make([]bool, cols)
	}
	anchors := make(map[[2]int]render.TableSpan)
	if plan == nil {
		return covered, anchors
	}
	for _, sp := range plan.Spans {
		if sp.Row < 0 || sp.Col < 0 || sp.Row+sp.RowSpan > rows || sp.Col+sp.ColSpan > cols {
			continue
		}
		anchors[[2]int{sp.Row, sp.Col}] = sp
		for rr := sp.Row; rr < sp.Row+sp.RowSpan; rr++ {
			for cc := sp.Col; cc < sp.Col+sp.ColSpan; cc++ {
				covered[rr][cc] = true
			}
		}
	}
	return covered, anchors
}

func visibleUnits(clean string) int {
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
			c.writeSample(" \\\n")
			c.writeSamplePlain("\n")
		} else if v.SoftLineBreak() {
			c.pushTextOrWrite(b, "\n")
		}
	case *ast.String:
		if err := c.emitInlineText(b, string(v.Value), !v.IsCode() && !v.IsRaw()); err != nil {
			return err
		}
	case *ast.CodeSpan:
		c.flushBold(b)
		rawTxt := c.restoreCodePlaceholders(c.codeSpanText(v))
		rendered := `#raw(` + typstString(rawTxt) + `)`
		b.WriteString(rendered)
		c.writeSample(rendered)
		c.writeSamplePlain(rawTxt)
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
		inner, innerSample, err := c.emitInlineGroup(v)
		if err != nil {
			return err
		}
		b.WriteString("#{emph[" + inner + "]}")
		c.writeSample("#{emph[" + innerSample + "]}")
	case *ast.Link:
		c.flushBold(b)
		inner, innerSample, err := c.emitInlineGroup(v)
		if err != nil {
			return err
		}
		c.markOmittedPlaceholders(string(v.Title))
		dest := c.restoreCodePlaceholders(string(v.Destination))
		if !isSafeLinkDest(dest) {
			b.WriteString(inner)
			c.writeSample(innerSample)
			return nil
		}
		b.WriteString(`#link(` + typstString(dest) + `)[` + inner + `]`)
		c.writeSample(`#link(` + typstString(dest) + `)[` + innerSample + `]`)
	case *ast.AutoLink:
		c.flushBold(b)
		url := c.restoreCodePlaceholders(string(v.URL(c.src)))
		label := c.restoreCodePlaceholders(string(v.Label(c.src)))
		escLabel := escapeTypstMarkup(label)
		c.writeSamplePlain(label)
		if !isSafeLinkDest(url) {
			b.WriteString(escLabel)
			c.writeSample(escLabel)
			return nil
		}
		rendered := `#link(` + typstString(url) + `)[` + escLabel + `]`
		b.WriteString(rendered)
		c.writeSample(rendered)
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

func (c *docCtx) emitInlineGroup(n ast.Node) (body, sample string, err error) {
	var inner, innerSample strings.Builder
	prevSample := c.cellSample
	if prevSample != nil {
		c.cellSample = &innerSample
	}
	err = c.emitInlineChildren(&inner, n)
	c.flushBold(&inner)
	c.cellSample = prevSample
	return inner.String(), innerSample.String(), err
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
		c.writeSampleBox()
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
	c.writeSampleBox()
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
	if len(c.opt.BreakTokens) > 0 {
		var inserted int
		plain, inserted = insertBreakOpportunitiesInPlain(plain, c.opt.BreakTokens)
		c.stats.BreakOpportunitiesInserted += inserted
	}
	c.writeSamplePlain(plain)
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
	esc := escapeTypstMarkup(plain)
	b.WriteString(esc)
	c.writeSample(esc)
}

// flushBold 把 boldBuf 中已合并的加粗片段按真粗体（#strong）或描边模拟（#bstroke）刷写到输出并清空缓冲。
func (c *docCtx) flushBold(b *strings.Builder) {
	if len(c.boldBuf) == 0 {
		return
	}
	for _, piece := range c.boldBuf {
		esc := escapeTypstMarkup(piece.text)
		var out string
		switch piece.kind {
		case boldRunStroke:
			c.stats.BoldStrokedRuns++
			c.stats.BoldStrokedChars += len([]rune(strings.TrimSpace(piece.text)))
			out = "#bstroke[" + esc + "]"
		case boldRunUncovered:
			c.stats.BoldUncoveredChars += piece.uncoveredN
			out = "#strong[" + esc + "]"
		default:
			c.stats.BoldTrueRuns++
			out = "#strong[" + esc + "]"
		}
		b.WriteString(out)
		c.writeSample(out)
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

// The fallback is deliberately local to the parser result. File, font, span
// accounting and layout failures must still abort the document.
func (c *docCtx) unsupportedFormula(b *strings.Builder, raw, tex string, res FormulaResult, display bool) error {
	if !c.opt.FormulaFallback {
		return &ConvertError{Kind: res.Kind, Pos: res.Pos, HasPos: true, Reason: res.Reason, Snippet: tex}
	}
	c.stats.FormulaErrors++
	c.stats.FormulaFallbacks++
	if c.stats.FormulaFallbacks <= 5 {
		c.stats.Warnings = append(c.stats.Warnings, fmt.Sprintf("第 %d 条公式无法排版，已保留源码（公式内偏移 %d）", c.stats.DisplayFormulas+c.stats.InlineFormulas, res.Pos))
	}
	if display && !c.inTable {
		b.WriteString("\n#block(width: 100%, breakable: true)[")
	}
	b.WriteString("#formulasource(" + typstStringPreserveLF(raw) + ")")
	c.writeSampleBox()
	if display && !c.inTable {
		b.WriteString("]\n\n")
	}
	return nil
}

func (c *docCtx) emitFrozenInline(b *strings.Builder, raw string) error {
	if v, ok := c.doc.ReferenceText(raw, true); ok {
		c.pushTextOrWrite(b, v)
		return nil
	}
	if raw == "<br>" {
		b.WriteString("#linebreak()")
		c.writeSample("#linebreak()")
		return nil
	}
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
		var subBuf, subSample strings.Builder
		prevSample := c.cellSample
		if prevSample != nil {
			c.cellSample = &subSample
		}
		err := c.emitInlineText(&subBuf, inner, false)
		c.flushBold(&subBuf)
		c.cellSample = prevSample
		if err != nil {
			return err
		}
		// 行尾分号终止函数调用，避免后续紧跟的 [ 被解析为第二个参数，或紧跟的 . 被解析为字段访问。
		b.WriteString("#" + fn + "[" + subBuf.String() + "];")
		c.writeSample("#" + fn + "[" + subSample.String() + "];")
		return nil
	}
	if render.IsDisplayMathSpan(raw) {
		return c.emitDisplayFormulaSpan(b, "", raw)
	}
	// 行内公式
	_, tex := c.doc.TeX(raw)
	if strings.TrimSpace(tex) == "" {
		return nil
	}
	c.stats.InlineFormulas++
	res := Formula(tex, false)
	switch res.Kind {
	case FormulaUnsupported:
		return c.unsupportedFormula(b, raw, tex, res, false)
	case FormulaRed:
		if c.opt.FormulaFallback {
			return c.unsupportedFormula(b, raw, tex, res, false)
		}
		c.stats.FormulaErrors++
		b.WriteString("#formulaerror(" + typstStringPreserveLF(raw) + ")")
		c.writeSampleBox()
		return nil
	default:
		code := strings.TrimSpace(res.Code)
		if code == "" {
			b.WriteString("#h(0pt)")
			c.writeSample("#h(0pt)")
			return nil
		}
		if c.inTable {
			mid := c.cellMathID
			c.cellMathID++
			if c.opt.FormulaFallback && c.opt.CellMathRawFallback != nil && c.opt.CellMathRawFallback[mid] {
				c.stats.FormulaErrors++
				c.stats.FormulaFallbacks++
				if c.stats.FormulaFallbacks <= 5 {
					c.stats.Warnings = append(c.stats.Warnings, fmt.Sprintf("第 %d 条表内公式过宽，缩至 6 px 下限及横向宽页后仍无法容纳，已保留源码", c.stats.DisplayFormulas+c.stats.InlineFormulas))
				}
				b.WriteString("#formulasource(" + typstStringPreserveLF(raw) + ")")
				c.writeSampleBox()
				return nil
			}
			csArg := ""
			if c.curCellColspan > 1 {
				csArg = ", cs: " + strconv.Itoa(c.curCellColspan)
			}
			flippedStr := "false"
			if c.curTableFlipped {
				flippedStr = "true"
			}
			b.WriteString("#fitcellmath($" + code + "$, cellw(" + strconv.Itoa(c.curCellCol) + csArg + "), tbl: " + strconv.Itoa(c.curTableID) + ", mid: " + strconv.Itoa(mid) + ", flipped: " + flippedStr + c.tableMathOptions(code) + ")")
			c.cellHasMath = true
			c.writeSample("$" + code + "$")
			c.writeSamplePlain(code)
			return nil
		}
		b.WriteString("$" + code + "$")
		return nil
	}
}

// Mathematical fractions in inline style already use smaller numerators.
// Never turn a soft quality preference into an error for standalone conversion.
func (c *docCtx) tableMathOptions(inlineCode string) string {
	frac := strings.HasPrefix(inlineCode, "frac(")
	var opt string
	if frac {
		opt = ", frac-inline: true"
	}
	if c.curTableCanWiden {
		if frac {
			return opt + ", goal: 0.95"
		}
		return opt + ", goal: 0.72"
	}
	return opt
}

func (c *docCtx) emitDisplayFormulaSpan(b *strings.Builder, indent, raw string) error {
	_, tex := c.doc.TeX(raw)
	if strings.TrimSpace(tex) == "" {
		return nil
	}
	c.stats.DisplayFormulas++
	res := Formula(tex, true)
	switch res.Kind {
	case FormulaUnsupported:
		return c.unsupportedFormula(b, raw, tex, res, true)
	case FormulaRed:
		if c.opt.FormulaFallback {
			return c.unsupportedFormula(b, raw, tex, res, true)
		}
		c.stats.FormulaErrors++
		if c.inTable {
			b.WriteString(indent + "#formulaerror(" + typstStringPreserveLF(raw) + ")")
			c.writeSampleBox()
			return nil
		}
		b.WriteString(indent + "#block(width: 100%, breakable: true, above: 0.7em, below: 0.7em)[#formulaerror(" + typstStringPreserveLF(raw) + ")]\n\n")
		return nil
	}
	if c.inTable {
		mid := c.cellMathID
		c.cellMathID++
		if c.opt.FormulaFallback && c.opt.CellMathRawFallback != nil && c.opt.CellMathRawFallback[mid] {
			c.stats.FormulaErrors++
			c.stats.FormulaFallbacks++
			if c.stats.FormulaFallbacks <= 5 {
				c.stats.Warnings = append(c.stats.Warnings, fmt.Sprintf("第 %d 条表内公式过宽，缩至 6 px 下限及横向宽页后仍无法容纳，已保留源码", c.stats.DisplayFormulas+c.stats.InlineFormulas))
			}
			b.WriteString(indent + "#formulasource(" + typstStringPreserveLF(raw) + ")")
			c.writeSampleBox()
			return nil
		}
		c.cellHasMath = true
		csArg := ""
		if c.curCellColspan > 1 {
			csArg = ", cs: " + strconv.Itoa(c.curCellColspan)
		}
		flippedStr := "false"
		if c.curTableFlipped {
			flippedStr = "true"
		}
		cellWExpr := "cellw(" + strconv.Itoa(c.curCellCol) + csArg + ")"
		if res.Env != "" {
			// 多行数学环境在同一单元格内共享一个 mid，下游 export/typst.go 在 eval 查询中
			// 通过 .dedup() 按源码公式去重，保证 len(CellMathTable) == Stats.TableMath。
			e := texEnvs[res.Env]
			e.pairGap = e.pairGap || res.PairGap
			b.WriteString(indent + "#stack(dir: ttb, spacing: 0.35em")
			c.writeSample("#stack(dir: ttb, spacing: 0.35em")
			for _, row := range res.Rows {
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
				tagArg := c.rowTag(row)
				bodyExpr := eq
				if tagArg != "none" {
					bodyExpr = "[#grid(columns: (auto, auto), column-gutter: 6pt, align: horizon, " + eq + ", " + tagArg + ")]"
				}
				b.WriteString(", [#fitcellmath(" + bodyExpr + ", " + cellWExpr + ", tbl: " + strconv.Itoa(c.curTableID) + ", mid: " + strconv.Itoa(mid) + ", flipped: " + flippedStr + c.tableMathOptions("") + ")]")
				if tagArg != "none" {
					c.writeSample(", " + bodyExpr)
				} else {
					c.writeSample(", [" + eq + "]")
				}
				c.writeSamplePlain(eq)
			}
			b.WriteString(")")
			c.writeSample(")")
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
		bodyExpr := "$ " + code + " $"
		sampleExpr := bodyExpr
		if tagArg != "none" {
			sampleExpr = "#grid(columns: (auto, auto), column-gutter: 6pt, align: horizon, " + bodyExpr + ", " + tagArg + ")"
			bodyExpr = "[" + sampleExpr + "]"
		}
		b.WriteString(indent + "#fitcellmath(" + bodyExpr + ", " + cellWExpr + ", tbl: " + strconv.Itoa(c.curTableID) + ", mid: " + strconv.Itoa(mid) + ", flipped: " + flippedStr + c.tableMathOptions("") + ")")
		c.writeSample(sampleExpr)
		c.writeSamplePlain(code)
		return nil
	}
	if res.Env != "" {
		c.emitDisplayEnv(b, indent, res, raw)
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
	rawArg := ""
	if c.opt.FormulaFallback && raw != "" {
		rawArg = ", raw: " + typstStringPreserveLF(raw)
	}
	b.WriteString(indent + "#fitdisp($ " + code + " $, tag: " + tagArg + rawArg + ")\n\n")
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

// hasEnvHlines 报告多行环境的 \hline 记录中是否有任一非空（即环境至少带一条横线）。
func hasEnvHlines(hlines [][]bool) bool {
	for _, group := range hlines {
		if len(group) > 0 {
			return true
		}
	}
	return false
}

func (c *docCtx) emitDisplayEnv(b *strings.Builder, indent string, res FormulaResult, raw string) {
	e := texEnvs[res.Env]
	e.pairGap = e.pairGap || res.PairGap
	if c.emitAligned(b, indent, res, e, raw) {
		return
	}
	if c.opt.FormulaFallback && raw != "" && len(res.Rows) > 0 && (len(res.Rows) > 1 || hasEnvHlines(res.Hlines)) {
		b.WriteString(indent + "#fitdisprows((\n")
		for idx, row := range res.Rows {
			tagArg := c.rowTag(row)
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
			b.WriteString(indent + "  (body: " + eq + ", tag: " + tagArg + ", before: [")
			if idx < len(res.Hlines) {
				emitEnvHlines(b, "", res.Hlines[idx])
			}
			b.WriteString("], after: [")
			if idx+1 < len(res.Rows) && row.Gap != 0 {
				b.WriteString("#v(" + emLength(row.Gap) + ")")
			}
			if idx+1 == len(res.Rows) && len(res.Rows) < len(res.Hlines) {
				emitEnvHlines(b, "", res.Hlines[len(res.Rows)])
			}
			b.WriteString("]),\n")
		}
		b.WriteString(indent + "), " + typstStringPreserveLF(raw) + ")\n\n")
		return
	}
	rawArg := ""
	if c.opt.FormulaFallback && raw != "" {
		rawArg = ", raw: " + typstStringPreserveLF(raw)
	}
	for idx, row := range res.Rows {
		if idx < len(res.Hlines) {
			emitEnvHlines(b, indent, res.Hlines[idx])
		}
		tagArg := c.rowTag(row)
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
		b.WriteString(indent + "#fitdisp(" + eq + ", tag: " + tagArg + rawArg + ")\n")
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
			if raw == "<br>" {
				b.WriteByte(' ')
			} else if _, inner, isSup := render.UnwrapSupSubSpan(raw); isSup {
				c.collectPlainText(b, inner, false)
			} else if v, ok := c.doc.ReferenceText(raw, false); ok {
				b.WriteString(v)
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

// isPUARune 报告码点是否落入 Unicode 私用区（BMP PUA / Plane 15 / Plane 16）。
// 私用区码点无跨字体通用语义，若直接传入 Typst 会回落到系统图标/符号回退字体印出乱码；
// 统一替换为中性占位框 □，同时在字体覆盖检查中恒返回未覆盖以保留缺字告警。
func isPUARune(r rune) bool {
	return (r >= 0xE000 && r <= 0xF8FF) ||
		(r >= 0xF0000 && r <= 0xFFFFD) ||
		(r >= 0x100000 && r <= 0x10FFFD)
}

// escapeTypstMarkup 把任意用户文本安全转义为 Typst 标记文本，确保任何特殊字符序列
// 都只能作为普通文字显示，不会触发脚本调用、注释、列表、标题或连字符替换。
func escapeTypstMarkup(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if isPUARune(r) {
			b.WriteRune('□')
			continue
		}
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

// embeddedMathFallbackCovers 报告码点是否由 Typst 0.15.1 随引擎内嵌的
// New Computer Modern Math 与 DejaVu Sans Mono（追加在正文字体栈末尾）实测覆盖。
// 绝不包含 U+262F(☯)、U+FFFD 或私用区等上游脏字符，确保缺字告警诚实准确。
func embeddedMathFallbackCovers(r rune) bool {
	return (r >= 0x2200 && r <= 0x22FF) ||
		(r >= 0x2190 && r <= 0x21FF) ||
		r == 0x2020 || r == 0x2021 || r == 0x2022 || r == 0x2026 ||
		r == 0x2713 || r == 0x2717 || r == 0x2714 || r == 0x2718
}

func (c *docCtx) recordGlyphCoverage(plain string) {
	if c.stack == nil || !c.stack.HasVerifiedCoverage() {
		return
	}
	for _, r := range plain {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Mn, r) || (r >= 0xFE00 && r <= 0xFE0F) || r == 0x200D {
			continue
		}
		if !c.stack.CoversRune(r) && !embeddedMathFallbackCovers(r) {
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
	for _, code := range []string{"LIT-DISP-OVERFLOW", "LIT-CODE-OVERFLOW", "LIT-IMG-OVERFLOW", "LIT-TBL-OVERFLOW", "LIT-TBL-NEED-LANDSCAPE", "LIT-TBL-MATH-OVERFLOW"} {
		needleExact := `panic("` + code + `")`
		needlePrefix := `panic("` + code + `:`
		for i, ln := range lines {
			if strings.Contains(ln, needleExact) || strings.Contains(ln, needlePrefix) {
				out[code] = [2]int{i + 1, i + 1}
				break
			}
		}
	}
	return out
}
