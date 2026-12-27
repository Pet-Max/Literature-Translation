package render

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	gmutil "github.com/yuin/goldmark/util"
)

// TableSpan 描述来自可验证 HTML 源表格的原生合并单元格范围（0-based 行/列起止）。
type TableSpan struct {
	Row     int
	Col     int
	RowSpan int
	ColSpan int
}

// TablePlan 保存单张表格经过验证的原生合并与表头行数配置。
type TablePlan struct {
	HeaderRows int
	Spans      []TableSpan
}

type htmlRowRenderMeta struct {
	openThead  bool
	closeThead bool
	openTbody  bool
	closeTbody bool
	isHeader   bool
}

type htmlCellRenderMeta struct {
	skip     bool
	isHeader bool
	rowspan  int
	colspan  int
}

var (
	litTableCommentRe       = regexp.MustCompile(`(?s)\A<!--\s*lit-table:\s*(.*?)\s*-->\s*\z`)
	litTableCommentInlineRe = regexp.MustCompile(`<!--\s*lit-table:[^\n]*?-->`)
	figCaptionRe            = regexp.MustCompile(`(?i)\A(?:图\s*(?:\d|[A-Za-z][.-]?\d)|(?:figure|fig\.?)\s*(?:\d|[A-Za-z][.-]?\d|\([a-z0-9]+\)))`)
	tblCaptionRe            = regexp.MustCompile(`(?i)\A(?:表\s*(?:\d|[A-Za-z][.-]?\d)|table\s+(?:\d|[ivxlcdm]+\b|[A-Za-z][.-]?\d))`)
	subfigLabelRe           = regexp.MustCompile(`(?i)\A(?:\([a-z0-9]{1,4}\)|（[a-z0-9]{1,4}）|[a-z]\))\s*(?:\S+(?:\s+\S+){0,4})?\z`)
)

func mergeTableAudits(a, b TableAudit) TableAudit {
	out := a
	out.Widened += b.Widened
	out.Incomplete = a.Incomplete || b.Incomplete
	for _, w := range b.Warnings {
		out.AddWarning(w)
	}
	return out
}

// separateLitTableMetadataComments isolates every <!-- lit-table: ... --> comment onto its
// own standalone Markdown block (preserving blockquote and list-item continuation prefixes)
// so goldmark's HTML-block scanner never swallows adjacent trailing prose, tables, or consecutive comments.
func separateLitTableMetadataComments(src []byte) []byte {
	if !bytesContainsLitTable(src) {
		return src
	}
	s := string(src)
	lines := strings.SplitAfter(s, "\n")
	var b strings.Builder
	b.Grow(len(s) + 64)
	changed := false
	var fenceBQ string
	var fenceChar byte
	fenceLen := 0

	for idx, rawLine := range lines {
		lineNoNL := strings.TrimRight(rawLine, "\r\n")
		eol := rawLine[len(lineNoNL):]
		bqBytes, innerBytes := splitBQPrefix([]byte(lineNoNL))
		bq := string(bqBytes)
		bqTrim := strings.TrimSpace(bq)
		inner := string(innerBytes)
		if fenceChar != 0 && fenceBQ != "" && bqTrim != fenceBQ {
			// 离开开启围栏的引用块时重置围栏状态，避免未闭合引用围栏影响后续同深度引用块。
			fenceBQ, fenceChar, fenceLen = "", 0, 0
		}
		if fc, fl, ok := markdownmeta.FenceLine(innerBytes); ok {
			trimmedInner := bytes.TrimLeft(innerBytes, " \t")
			if fenceChar == 0 {
				fenceBQ, fenceChar, fenceLen = bqTrim, fc, fl
			} else if bqTrim == fenceBQ && fc == fenceChar && fl >= fenceLen && len(bytes.TrimSpace(trimmedInner[fl:])) == 0 {
				fenceBQ, fenceChar, fenceLen = "", 0, 0
			}
			if changed {
				b.WriteString(rawLine)
			}
			continue
		}
		if fenceChar != 0 && (fenceBQ == "" || bqTrim == fenceBQ) {
			if changed {
				b.WriteString(rawLine)
			}
			continue
		}
		if !strings.Contains(lineNoNL, "lit-table:") {
			if changed {
				b.WriteString(rawLine)
			}
			continue
		}
		trimmed := strings.TrimLeft(inner, " \t")
		leadIndent := inner[:len(inner)-len(trimmed)]
		if bq == "" && (strings.HasPrefix(leadIndent, "\t") || len(strings.ReplaceAll(leadIndent, "\t", "    ")) >= 4) {
			// 仅当紧邻前文属于列表延续（含无序与有序列表）或同块相邻管道表时放行 4 空格缩进；
			// 跨空行紧跟普通段落的 4 空格缩进行按缩进代码块原样保留。
			prevTableOrList := false
			crossedBlank := false
			for p := idx - 1; p >= 0; p-- {
				pt := strings.TrimSpace(lines[p])
				if pt == "" {
					crossedBlank = true
					continue
				}
				if hasListMarkerPrefix(pt) || (!crossedBlank && strings.HasPrefix(pt, "|")) {
					prevTableOrList = true
				}
				break
			}
			if !prevTableOrList {
				if changed {
					b.WriteString(rawLine)
				}
				continue
			}
		}
		// repair.FreezeMarkdown 仅冻结顶层无缩进闭合围栏代码块，行内反引号与非顶层代码块仍为原文，
		// 因此需在此检查注释是否落在反引号行内代码片段中。
		if strings.Count(lineNoNL, "`") >= 2 && hasCommentInsideBackticks(lineNoNL) {
			if changed {
				b.WriteString(rawLine)
			}
			continue
		}
		locs := litTableCommentInlineRe.FindAllStringIndex(trimmed, -1)
		if len(locs) == 0 {
			if changed {
				b.WriteString(rawLine)
			}
			continue
		}
		var segments []string
		cursor := 0
		for _, loc := range locs {
			if seg := strings.TrimSpace(trimmed[cursor:loc[0]]); seg != "" {
				segments = append(segments, seg)
			}
			segments = append(segments, trimmed[loc[0]:loc[1]])
			cursor = loc[1]
		}
		if tail := strings.TrimSpace(trimmed[cursor:]); tail != "" {
			segments = append(segments, tail)
		}
		prefix := bq + leadIndent
		blankSep := strings.TrimRight(bq, " ")
		prevNonBlank := idx > 0 && strings.TrimSpace(lines[idx-1]) != "" && strings.TrimSpace(lines[idx-1]) != strings.TrimSpace(blankSep)
		nextNonBlank := idx+1 < len(lines) && strings.TrimSpace(lines[idx+1]) != "" && strings.TrimSpace(lines[idx+1]) != strings.TrimSpace(blankSep)
		if len(segments) == 1 && !prevNonBlank && !nextNonBlank {
			if changed {
				b.WriteString(rawLine)
			}
			continue
		}
		if !changed {
			changed = true
			for k := 0; k < idx; k++ {
				b.WriteString(lines[k])
			}
		}
		if prevNonBlank {
			b.WriteString(blankSep + "\n")
		}
		for si, seg := range segments {
			if si > 0 {
				b.WriteString("\n" + blankSep + "\n")
			}
			b.WriteString(prefix + seg)
		}
		if nextNonBlank {
			if eol == "" {
				eol = "\n"
			}
			b.WriteString(eol + blankSep + "\n")
		} else {
			b.WriteString(eol)
		}
	}
	if !changed {
		return src
	}
	return []byte(b.String())
}

func bytesContainsLitTable(b []byte) bool {
	return bytes.Contains(b, []byte("lit-table:"))
}

func hasListMarkerPrefix(pt string) bool {
	if strings.HasPrefix(pt, "- ") || strings.HasPrefix(pt, "* ") || strings.HasPrefix(pt, "+ ") {
		return true
	}
	d := 0
	for d < len(pt) && d < 9 && pt[d] >= '0' && pt[d] <= '9' {
		d++
	}
	return d > 0 && d+1 < len(pt) && (pt[d] == '.' || pt[d] == ')') && (pt[d+1] == ' ' || pt[d+1] == '\t')
}

func hasCommentInsideBackticks(line string) bool {
	inTick := 0
	for i := 0; i < len(line); {
		if line[i] == '`' {
			k := 0
			for i+k < len(line) && line[i+k] == '`' {
				k++
			}
			if inTick == 0 {
				inTick = k
			} else if inTick == k {
				inTick = 0
			}
			i += k
			continue
		}
		if inTick > 0 && strings.HasPrefix(line[i:], "<!--") && strings.Contains(line[i:], "lit-table:") {
			return true
		}
		i++
	}
	return false
}

// TablePlan 返回经前端验证过的表格合并方案；普通或未经验证的表格返回 nil。
func (d *Document) TablePlan(tbl *extast.Table) *TablePlan {
	if d == nil || d.tablePlans == nil || tbl == nil {
		return nil
	}
	return d.tablePlans[tbl]
}

// KeepWithNext 报告节点（含顶层及引用块/列表内的显式图组、图末图片与表注）是否应与紧随其后的块防跨页拆散。
func (d *Document) KeepWithNext(n ast.Node) bool {
	if d == nil || d.keepNext == nil || n == nil {
		return false
	}
	return d.keepNext[n]
}

// IsFigureCaptionText 判断一段纯文本是否为显式图注（仅匹配明确的编号图注，不按普通正文猜配）。
func IsFigureCaptionText(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || (s[0] != 'f' && s[0] != 'F' && !strings.HasPrefix(s, "图")) || utf8.RuneCountInString(s) > 400 {
		return false
	}
	return figCaptionRe.MatchString(s)
}

// IsTableCaptionText 判断一段纯文本是否为显式表注（仅匹配明确的编号表注，不按普通正文猜配）。
func IsTableCaptionText(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || (s[0] != 't' && s[0] != 'T' && !strings.HasPrefix(s, "表")) || utf8.RuneCountInString(s) > 320 {
		return false
	}
	return tblCaptionRe.MatchString(s)
}

func (d *Document) nodePlainText(n ast.Node) string {
	var b strings.Builder
	d.collectPlain(&b, n)
	return strings.TrimSpace(b.String())
}

func (d *Document) htmlBlockRaw(hb *ast.HTMLBlock) string {
	var b strings.Builder
	for i := 0; i < hb.Lines().Len(); i++ {
		seg := hb.Lines().At(i)
		b.Write(seg.Value(d.source))
	}
	if hb.HasClosure() {
		b.Write(hb.ClosureLine.Value(d.source))
	}
	return strings.TrimSpace(b.String())
}

type parsedLitTableMeta struct {
	headerRows int
	rows       int
	cols       int
	spans      []TableSpan
	hasCaption bool
	rejected   bool
	warning    string
	valid      bool
}

func parseLitTableMetaComment(raw string) (parsedLitTableMeta, bool) {
	m := litTableCommentRe.FindStringSubmatch(raw)
	if m == nil {
		return parsedLitTableMeta{}, false
	}
	fields := strings.Fields(m[1])
	meta := parseLitTableFields(fields)
	// An explicit rejection survives malformed, duplicate or unknown fields.
	for _, f := range fields {
		if f == "rej=1" {
			meta.rejected = true
			break
		}
	}
	return meta, true
}

func parseLitTableFields(fields []string) parsedLitTableMeta {
	var out parsedLitTableMeta
	if len(fields) == 0 || fields[0] != "v1" {
		return out
	}
	seen := make(map[string]bool, len(fields))
	for _, f := range fields[1:] {
		k, v, ok := strings.Cut(f, "=")
		if !ok || seen[k] {
			return parsedLitTableMeta{}
		}
		seen[k] = true
		switch k {
		case "h":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return parsedLitTableMeta{}
			}
			out.headerRows = n
		case "r":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return parsedLitTableMeta{}
			}
			out.rows = n
		case "c":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return parsedLitTableMeta{}
			}
			out.cols = n
		case "cap":
			if v != "0" && v != "1" {
				return parsedLitTableMeta{}
			}
			out.hasCaption = v == "1"
		case "rej":
			if v != "0" && v != "1" {
				return parsedLitTableMeta{}
			}
			out.rejected = v == "1"
		case "w":
			if dec, err := url.QueryUnescape(v); err == nil {
				out.warning = repair.SafeTableWarning(dec)
			} else {
				out.warning = repair.SafeTableWarning(v)
			}
		case "m":
			if v == "-" || v == "" {
				continue
			}
			for _, item := range strings.Split(v, ";") {
				posPart, dimPart, ok1 := strings.Cut(item, ":")
				rsStr, csStr, ok2 := strings.Cut(posPart, ",")
				rowSpanStr, colSpanStr, ok3 := strings.Cut(dimPart, ",")
				if !ok1 || !ok2 || !ok3 {
					return parsedLitTableMeta{}
				}
				r, e1 := strconv.Atoi(rsStr)
				c, e2 := strconv.Atoi(csStr)
				rs, e3 := strconv.Atoi(rowSpanStr)
				cs, e4 := strconv.Atoi(colSpanStr)
				if e1 != nil || e2 != nil || e3 != nil || e4 != nil || r < 0 || c < 0 || rs < 1 || cs < 1 {
					return parsedLitTableMeta{}
				}
				out.spans = append(out.spans, TableSpan{Row: r, Col: c, RowSpan: rs, ColSpan: cs})
			}
		default:
			return parsedLitTableMeta{}
		}
	}
	out.valid = seen["h"] && seen["r"] && seen["c"] && seen["m"]
	return out
}

// resolveTableMetadata 读取由结构还原附带的 <!-- lit-table: ... --> 注释，校验合并格与空位约束，
// 登记校验通过的原生合并计划，并在结构不一致时安全退回普通表同时给出显式告警。
// 同时支持双语原文引用块（Blockquote）与列表容器内的表格元数据解析。
func (d *Document) resolveTableMetadata() {
	if d == nil || d.tree == nil {
		return
	}
	d.tablePlans = make(map[*extast.Table]*TablePlan)
	d.tableCaptionNodes = make(map[ast.Node]bool)
	d.htmlRowMeta = make(map[ast.Node]htmlRowRenderMeta)
	d.htmlCellMeta = make(map[*extast.TableCell]htmlCellRenderMeta)
	d.resolveTableMetadataContainer(d.tree)
}

func (d *Document) resolveTableMetadataContainer(container ast.Node) {
	for cur := container.FirstChild(); cur != nil; {
		next := cur.NextSibling()
		switch cur.(type) {
		case *ast.Blockquote, *ast.List, *ast.ListItem:
			d.resolveTableMetadataContainer(cur)
			cur = next
			continue
		}
		if hb, ok := cur.(*ast.HTMLBlock); ok {
			if meta, isLit := parseLitTableMetaComment(d.htmlBlockRaw(hb)); isLit {
				d.collectOmittedSpans(hb)
				container.RemoveChild(container, hb)
				if meta.rejected {
					d.TableAudit.Incomplete = true
					if meta.warning != "" {
						d.TableAudit.AddWarning(meta.warning)
					} else {
						d.TableAudit.AddWarning("HTML 表格超出安全上限被迫截断，拒绝作为完整成品交付")
					}
				} else if meta.valid && meta.warning != "" {
					d.TableAudit.AddWarning(meta.warning)
				} else if !meta.valid {
					d.TableAudit.AddWarning("HTML 表格合并元数据格式无效，已忽略合并标记并保留单元格")
				}
				cur = next
				continue
			}
		}

		tbl, ok := cur.(*extast.Table)
		if !ok || next == nil {
			cur = next
			continue
		}
		hb, ok := next.(*ast.HTMLBlock)
		if !ok {
			cur = next
			continue
		}
		meta, isLit := parseLitTableMetaComment(d.htmlBlockRaw(hb))
		if !isLit {
			cur = next
			continue
		}
		// 消费紧跟该表的全部连续 lit-table 注释：超过一条即视为冗余/冲突，撤销合并但保留正文与单元格。
		metas := []parsedLitTableMeta{meta}
		after := hb.NextSibling()
		d.collectOmittedSpans(hb)
		container.RemoveChild(container, hb)
		for after != nil {
			hb2, ok2 := after.(*ast.HTMLBlock)
			if !ok2 {
				break
			}
			m2, isLit2 := parseLitTableMetaComment(d.htmlBlockRaw(hb2))
			if !isLit2 {
				break
			}
			metas = append(metas, m2)
			nxt2 := hb2.NextSibling()
			d.collectOmittedSpans(hb2)
			container.RemoveChild(container, hb2)
			after = nxt2
		}
		for _, mItem := range metas {
			if mItem.rejected {
				d.TableAudit.Incomplete = true
				if mItem.warning != "" {
					d.TableAudit.AddWarning(mItem.warning)
				} else {
					d.TableAudit.AddWarning("HTML 表格超出安全上限被迫截断，拒绝作为完整成品交付")
				}
			}
		}
		if len(metas) > 1 {
			d.TableAudit.AddWarning("表格附带多条重复或冲突的合并元数据，已撤销合并并保留全部单元格与后文")
			cur = after
			continue
		}

		if !meta.valid {
			d.TableAudit.AddWarning("HTML 表格合并元数据格式无效，已保留单元格内容并停用原生合并")
			cur = after
			continue
		}
		if meta.warning != "" {
			d.TableAudit.AddWarning(meta.warning)
		}
		if meta.hasCaption {
			if prev, isP := tbl.PreviousSibling().(*ast.Paragraph); isP && d.topNodeMarker(prev) == "" {
				d.tableCaptionNodes[prev] = true
			}
		}
		if len(meta.spans) == 0 && meta.headerRows == 1 {
			cur = after
			continue
		}

		if errMsg := d.validateAndAttachTablePlan(tbl, meta); errMsg != "" {
			d.TableAudit.AddWarning(errMsg)
		}
		cur = after
	}
}

func (d *Document) validateAndAttachTablePlan(tbl *extast.Table, meta parsedLitTableMeta) string {
	type rowInfo struct {
		node  ast.Node
		cells []*extast.TableCell
	}
	var rows []rowInfo
	for ch := tbl.FirstChild(); ch != nil; ch = ch.NextSibling() {
		var cs []*extast.TableCell
		for c := ch.FirstChild(); c != nil; c = c.NextSibling() {
			if tc, ok := c.(*extast.TableCell); ok {
				cs = append(cs, tc)
			}
		}
		rows = append(rows, rowInfo{node: ch, cells: cs})
	}
	if len(rows) != meta.rows || meta.rows == 0 || meta.cols == 0 || meta.headerRows > meta.rows {
		return "表格行列规模与源合并清单不符，已保留单元格内容并停用原生合并"
	}
	for _, r := range rows {
		if len(r.cells) != meta.cols {
			return "表格列数与源合并清单不符，已保留单元格内容并停用原生合并"
		}
	}

	covered := make([][]bool, meta.rows)
	for i := range covered {
		covered[i] = make([]bool, meta.cols)
	}
	spansByPos := make(map[[2]int]TableSpan, len(meta.spans))
	for _, sp := range meta.spans {
		if sp.Row >= meta.rows || sp.Col >= meta.cols || sp.RowSpan > meta.rows-sp.Row || sp.ColSpan > meta.cols-sp.Col {
			return "表格合并跨度越出当前表格边界，已保留单元格内容并停用原生合并"
		}
		if meta.headerRows > 0 && sp.Row < meta.headerRows && sp.Row+sp.RowSpan > meta.headerRows {
			return "表格表头跨度越出表头边界，已保留单元格内容并停用原生合并"
		}
		for rr := sp.Row; rr < sp.Row+sp.RowSpan; rr++ {
			for cc := sp.Col; cc < sp.Col+sp.ColSpan; cc++ {
				if covered[rr][cc] {
					return "表格合并清单存在区域重叠，已保留单元格内容并停用原生合并"
				}
				covered[rr][cc] = true
				if rr != sp.Row || cc != sp.Col {
					if d.tableCellHasContent(rows[rr].cells[cc]) {
						return "被合并覆盖的目标单元格含有图片、公式、链接或文本等非空内容，禁止伪造合并，已按普通表保留"
					}
				}
			}
		}
		spansByPos[[2]int{sp.Row, sp.Col}] = sp
	}

	d.tablePlans[tbl] = &TablePlan{
		HeaderRows: meta.headerRows,
		Spans:      meta.spans,
	}

	for r, ri := range rows {
		rm := htmlRowRenderMeta{
			isHeader:   meta.headerRows > 0 && r < meta.headerRows,
			openThead:  meta.headerRows > 0 && r == 0,
			closeThead: meta.headerRows > 0 && r == meta.headerRows-1,
			openTbody:  r == meta.headerRows,
			closeTbody: r >= meta.headerRows && r == len(rows)-1,
		}
		d.htmlRowMeta[ri.node] = rm

		for c, cell := range ri.cells {
			sp, isAnchor := spansByPos[[2]int{r, c}]
			cm := htmlCellRenderMeta{
				isHeader: rm.isHeader,
				skip:     covered[r][c] && !isAnchor,
			}
			if isAnchor {
				cm.rowspan = sp.RowSpan
				cm.colspan = sp.ColSpan
			}
			d.htmlCellMeta[cell] = cm
		}
	}
	return ""
}

func (d *Document) textHasVisibleOrTokenContent(s string) bool {
	if !strings.Contains(s, "⟦M") {
		return strings.TrimSpace(s) != ""
	}
	pos := 0
	for pos < len(s) {
		loc := renderPhRe.FindStringIndex(s[pos:])
		if loc == nil {
			if strings.TrimSpace(s[pos:]) != "" {
				return true
			}
			break
		}
		if strings.TrimSpace(s[pos:pos+loc[0]]) != "" {
			return true
		}
		key := s[pos+loc[0] : pos+loc[1]]
		if !d.IsMarker(key) {
			return true
		}
		pos += loc[1]
	}
	return false
}

func (d *Document) tableCellHasContent(n ast.Node) bool {
	if n == nil {
		return false
	}
	var walk func(ast.Node) bool
	walk = func(cur ast.Node) bool {
		for ch := cur.FirstChild(); ch != nil; ch = ch.NextSibling() {
			switch v := ch.(type) {
			case *ast.Image, *ast.Link, *ast.AutoLink, *ast.CodeSpan, *ast.RawHTML:
				return true
			case *ast.Text:
				if d.textHasVisibleOrTokenContent(string(v.Segment.Value(d.source))) {
					return true
				}
			case *ast.String:
				if d.textHasVisibleOrTokenContent(string(v.Value)) {
					return true
				}
			default:
				if walk(v) {
					return true
				}
			}
		}
		return false
	}
	return walk(n)
}

func (d *Document) isStandaloneImagePara(n ast.Node) bool {
	p, ok := n.(*ast.Paragraph)
	if !ok {
		return false
	}
	imgCount := 0
	var check func(ast.Node) bool
	check = func(cur ast.Node) bool {
		for ch := cur.FirstChild(); ch != nil; ch = ch.NextSibling() {
			switch v := ch.(type) {
			case *ast.Image:
				imgCount++
			case *ast.Text:
				if strings.TrimSpace(d.collectRawInline(v)) != "" {
					return false
				}
			case *ast.String:
				if strings.TrimSpace(string(v.Value)) != "" {
					return false
				}
			case *ast.Emphasis, *ast.Link:
				if !check(v) {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	return check(p) && imgCount > 0
}

func (d *Document) collectRawInline(t *ast.Text) string {
	var b strings.Builder
	d.collectPlainText(&b, string(t.Segment.Value(d.source)), false)
	return b.String()
}

func (d *Document) isSubfigureLabelPara(n ast.Node) bool {
	p, ok := n.(*ast.Paragraph)
	if !ok || d.isStandaloneImagePara(p) {
		return false
	}
	plain := d.nodePlainText(p)
	if plain == "" || utf8.RuneCountInString(plain) > 48 {
		return false
	}
	return subfigLabelRe.MatchString(plain)
}

func (d *Document) markFigureAndCaptionKeeps() {
	if d == nil || d.tree == nil {
		return
	}
	d.keepNext = make(map[ast.Node]bool)
	d.markFigureAndCaptionKeepsInContainer(d.tree)
}

func (d *Document) markFigureAndCaptionKeepsInContainer(container ast.Node) {
	var nodes []ast.Node
	for ch := container.FirstChild(); ch != nil; ch = ch.NextSibling() {
		nodes = append(nodes, ch)
		switch ch.(type) {
		case *ast.Blockquote, *ast.List, *ast.ListItem:
			d.markFigureAndCaptionKeepsInContainer(ch)
		}
	}
	mark := func(p *ast.Paragraph) {
		if d.keepNext[p] {
			return
		}
		d.keepNext[p] = true
		p.SetAttributeString("class", "lit-keep-next")
	}

	const (
		maxKeepFigureImages = 32
		maxKeepFigureSteps  = 64
	)
	for i, cur := range nodes {
		if p, ok := cur.(*ast.Paragraph); ok && IsFigureCaptionText(d.nodePlainText(p)) {
			// 向前回溯最多 32 张独立子图（允许图片间夹有短小 (a)/(b) 子图标签），绝不吸纳普通正文或跨章节标题。
			imgCount := 0
			start := i
			capped := false
			for j := i - 1; j >= 0; j-- {
				if i-j > maxKeepFigureSteps {
					if d.isStandaloneImagePara(nodes[j]) || d.isSubfigureLabelPara(nodes[j]) {
						capped = true
					}
					break
				}
				if d.isStandaloneImagePara(nodes[j]) {
					if imgCount >= maxKeepFigureImages {
						capped = true
						break
					}
					imgCount++
					start = j
					continue
				}
				if d.isSubfigureLabelPara(nodes[j]) && j > 0 && d.isStandaloneImagePara(nodes[j-1]) {
					start = j
					continue
				}
				break
			}
			if capped && len(d.FigureWarnings) == 0 {
				d.FigureWarnings = append(d.FigureWarnings, fmt.Sprintf("连续子图组超过单组保护上限（>%d 张），超出部分已按安全边界拆分", maxKeepFigureImages))
			}
			if imgCount > 0 {
				for j := start; j < i; j++ {
					if imgP, ok := nodes[j].(*ast.Paragraph); ok {
						mark(imgP)
					}
				}
			}
		}
		if _, isTbl := cur.(*extast.Table); isTbl && i > 0 {
			if prevP, ok := nodes[i-1].(*ast.Paragraph); ok && d.topNodeMarker(prevP) == "" {
				if d.tableCaptionNodes[prevP] || IsTableCaptionText(d.nodePlainText(prevP)) {
					mark(prevP)
				}
			}
		}
	}
}

type tableFuncCollector struct {
	m map[ast.NodeKind]renderer.NodeRendererFunc
}

func (c *tableFuncCollector) Register(k ast.NodeKind, f renderer.NodeRendererFunc) {
	c.m[k] = f
}

type litTableHTMLRenderer struct {
	doc  *Document
	base map[ast.NodeKind]renderer.NodeRendererFunc
}

func newLitTableHTMLRenderer(doc *Document) renderer.NodeRenderer {
	col := &tableFuncCollector{m: make(map[ast.NodeKind]renderer.NodeRendererFunc)}
	extension.NewTableHTMLRenderer().RegisterFuncs(col)
	return &litTableHTMLRenderer{doc: doc, base: col.m}
}

func (r *litTableHTMLRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(extast.KindTableHeader, r.renderHeader)
	reg.Register(extast.KindTableRow, r.renderRow)
	reg.Register(extast.KindTableCell, r.renderCell)
}

func (r *litTableHTMLRenderer) renderHeader(w gmutil.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if rm, ok := r.doc.htmlRowMeta[n]; ok {
		return r.renderCustomRow(w, rm, entering)
	}
	return r.base[extast.KindTableHeader](w, source, n, entering)
}

func (r *litTableHTMLRenderer) renderRow(w gmutil.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if rm, ok := r.doc.htmlRowMeta[n]; ok {
		return r.renderCustomRow(w, rm, entering)
	}
	return r.base[extast.KindTableRow](w, source, n, entering)
}

func (r *litTableHTMLRenderer) renderCustomRow(w gmutil.BufWriter, rm htmlRowRenderMeta, entering bool) (ast.WalkStatus, error) {
	if entering {
		if rm.openThead {
			_, _ = w.WriteString("<thead>\n")
		}
		if rm.openTbody {
			_, _ = w.WriteString("<tbody>\n")
		}
		_, _ = w.WriteString("<tr>\n")
	} else {
		_, _ = w.WriteString("</tr>\n")
		if rm.closeThead {
			_, _ = w.WriteString("</thead>\n")
		}
		if rm.closeTbody {
			_, _ = w.WriteString("</tbody>\n")
		}
	}
	return ast.WalkContinue, nil
}

func (r *litTableHTMLRenderer) renderCell(w gmutil.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	tc, ok := node.(*extast.TableCell)
	if !ok {
		return r.base[extast.KindTableCell](w, source, node, entering)
	}
	cm, ok := r.doc.htmlCellMeta[tc]
	if !ok {
		return r.base[extast.KindTableCell](w, source, node, entering)
	}
	if cm.skip {
		if entering {
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	}
	tag := "td"
	if cm.isHeader {
		tag = "th"
	}
	if entering {
		_, _ = fmt.Fprintf(w, "<%s", tag)
		if tc.Alignment != extast.AlignNone {
			_, _ = fmt.Fprintf(w, ` style="text-align:%s"`, tc.Alignment.String())
		}
		if cm.colspan > 1 {
			_, _ = fmt.Fprintf(w, ` colspan="%d"`, cm.colspan)
		}
		if cm.rowspan > 1 {
			_, _ = fmt.Fprintf(w, ` rowspan="%d"`, cm.rowspan)
		}
		if tc.Attributes() != nil {
			if cm.isHeader {
				gmhtml.RenderAttributes(w, tc, extension.TableThCellAttributeFilter)
			} else {
				gmhtml.RenderAttributes(w, tc, extension.TableTdCellAttributeFilter)
			}
		}
		_ = w.WriteByte('>')
	} else {
		_, _ = fmt.Fprintf(w, "</%s>\n", tag)
	}
	return ast.WalkContinue, nil
}
