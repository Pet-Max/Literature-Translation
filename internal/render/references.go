package render

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"
)

// ScientificAudit counts the shared conversion stage, not a validation of PDF
// pixels. No equation, label, path or URL is copied into the report.
type ScientificAudit struct {
	Formulas         int `json:"formulas"`
	Expanded         int `json:"expanded"`
	Restricted       int `json:"restricted"`
	Unhandled        int `json:"unhandled"`
	Resolved         int `json:"resolved_references"`
	Unresolved       int `json:"unresolved_references"`
	UnboundLabels    int `json:"unbound_labels"`
	DuplicateNumbers int `json:"duplicate_numbers,omitempty"`
	WidenedTables    int `json:"widened_tables"`
}

// Warnings 将文档级科学公式与交叉引用审计中的告警汇总为面向用户的可读列表。
func (a ScientificAudit) Warnings() []string {
	var ws []string
	if a.Restricted > 0 {
		ws = append(ws, RestrictedWarning(a.Restricted))
	}
	if a.Unresolved+a.UnboundLabels > 0 {
		ws = append(ws, fmt.Sprintf("%d 处引用、%d 处标签无法唯一匹配显式公式编号，未猜测编号，请核对原文", a.Unresolved, a.UnboundLabels))
	}
	if a.DuplicateNumbers > 0 {
		ws = append(ws, fmt.Sprintf("检测到 %d 处显式公式编号重复，请核对原文 \\tag 编号唯一性", a.DuplicateNumbers))
	}
	if a.Unhandled > 0 {
		ws = append(ws, fmt.Sprintf("%d 条公式含未覆盖的专业命令，未强行改写，请核对排版或源码提示", a.Unhandled))
	}
	return ws
}

// ScientificAudit 返回本篇文档合并受限外部命令（如 \href/\includegraphics 等）与宽表增补统计后的科学排版审计快照。
func (d *Document) ScientificAudit() ScientificAudit {
	var a ScientificAudit
	if d != nil && d.fx != nil {
		a = d.fx.audit
	}
	if d != nil {
		a.Restricted = d.RestrictedFormulas()
		a.WidenedTables = d.TableAudit.Widened
	}
	return a
}

var refKey = regexp.MustCompile(`^[a-zA-Z0-9:_.-]{1,128}$`)
var refNumber = regexp.MustCompile(`^[A-Za-z]?[0-9]+(?:[.-][0-9]+)*[a-zA-Z]?$`)

type refToken struct {
	name, key, num    string
	start, end, depth int
}

// readRefs 读取活动数学模式下的 \label/\ref/\eqref/\tag。
//   - 单式（或 equation/equation*）中仅存在唯一顶层显式 \tag{n} 时绑定该号；
//   - 顶层无嵌套的 align/align*/gather/gather* 多行环境中，逐行独立判定：
//     仅当某行（顶层 \\ 或 \cr 切分）无 \notag/\nonumber、恰含 1 个未加星显式 \tag{n}
//     且该行内唯一存在 1 个顶层 \label{k} 时，才精确绑定 k→n；其余行绝不猜测编号。
func readRefs(tex string) (refs []refToken, tags []string) {
	if !strings.Contains(tex, `\label`) && !strings.Contains(tex, `\ref`) && !strings.Contains(tex, `\eqref`) && !strings.Contains(tex, `\tag`) {
		return
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return
	}
	if mRefs, mTags, ok := readMultiRowEnvRefs(tex, toks); ok {
		return mRefs, mTags
	}
	number := ""
	ambiguous := false
	walkTeXModes(tex, toks, func(t texTok, inText bool, depth int) int {
		if inText {
			return 0
		}
		if t.kind == tokCtrlSym && tex[t.s:t.e] == `\\` {
			ambiguous = true
		}
		if t.kind != tokCmd {
			return 0
		}
		name := tex[t.s+1 : t.e]
		switch name {
		case "begin", "end":
			j := skipSpaceAndComments(tex, t.e)
			if !strings.HasPrefix(tex[j:], "{equation}") && !strings.HasPrefix(tex[j:], "{equation*}") {
				ambiguous = true
			}
			return 0
		case "notag", "nonumber", "cr":
			ambiguous = true
			return 0
		case "tag", "label", "ref", "eqref":
		default:
			return 0
		}
		j := skipSpaceAndComments(tex, t.e)
		end := matchBrace(tex, j)
		if end < 0 {
			ambiguous = true
			return 0
		}
		key := tex[j+1 : end-1]
		if name == "tag" {
			if depth != 0 || number != "" || len(key) > 32 || !refNumber.MatchString(key) {
				ambiguous = true
			}
			number = key
		} else if refKey.MatchString(key) {
			refs = append(refs, refToken{name: name, key: key, start: t.s, end: end, depth: depth})
		} else {
			ambiguous = true
		}
		return end
	})
	if ambiguous {
		number = ""
	}
	if number != "" {
		tags = []string{number}
		for i := range refs {
			if refs[i].name == "label" && refs[i].depth == 0 {
				refs[i].num = number
			}
		}
	}
	return refs, tags
}

// readMultiRowEnvRefs 处理整条公式恰为一个顶层 align/align*/gather/gather* 环境的逐行显式标签绑定。
func readMultiRowEnvRefs(tex string, toks []texTok) (refs []refToken, tags []string, ok bool) {
	// 定位首个有效 token，确认整条公式以 \begin{align|align*|gather|gather*} 开头
	first := -1
	for i, tk := range toks {
		if tk.kind == tokSpace || tk.kind == tokComment {
			continue
		}
		first = i
		break
	}
	if first < 0 || toks[first].kind != tokCmd || tex[toks[first].s+1:toks[first].e] != "begin" {
		return nil, nil, false
	}
	j := skipSpaceAndComments(tex, toks[first].e)
	if j >= len(tex) || tex[j] != '{' {
		return nil, nil, false
	}
	openEnd := matchBrace(tex, j)
	if openEnd < 0 {
		return nil, nil, false
	}
	outerEnv := strings.TrimSpace(tex[j+1 : openEnd-1])
	switch outerEnv {
	case "align", "align*", "gather", "gather*", "flalign", "flalign*", "multline", "multline*":
	default:
		return nil, nil, false
	}

	type rowAcc struct {
		labels     []int // indexes into refs
		tagNum     string
		tagCount   int
		noTag      bool
		bad        bool
		invalidLbl bool
	}
	rows := []rowAcc{{}}
	envDepth := 0
	closed := false
	trailingNonSpace := false
	nestedDisallowed := false

	walkTeXModes(tex, toks, func(t texTok, inText bool, depth int) int {
		if closed {
			if t.kind != tokSpace && t.kind != tokComment {
				trailingNonSpace = true
			}
			return 0
		}
		if inText {
			return 0
		}
		if t.kind == tokCtrlSym && tex[t.s:t.e] == `\\` && envDepth == 1 && depth == 0 {
			rows = append(rows, rowAcc{})
			return 0
		}
		if t.kind != tokCmd {
			return 0
		}
		name := tex[t.s+1 : t.e]
		if name == "begin" || name == "end" {
			bj := skipSpaceAndComments(tex, t.e)
			if bj >= len(tex) || tex[bj] != '{' {
				nestedDisallowed = true
				return 0
			}
			be := matchBrace(tex, bj)
			if be < 0 {
				nestedDisallowed = true
				return 0
			}
			envName := strings.TrimSpace(tex[bj+1 : be-1])
			if name == "begin" {
				envDepth++
				if envDepth > 1 {
					switch envName {
					case "align", "align*", "gather", "gather*", "flalign", "flalign*", "multline", "multline*", "equation", "equation*", "alignat", "alignat*":
						nestedDisallowed = true
					}
				}
				return be
			}
			if envDepth == 1 {
				if envName != outerEnv {
					nestedDisallowed = true
				}
				closed = true
				envDepth = 0
				return be
			}
			if envDepth > 1 {
				envDepth--
			}
			return be
		}
		if envDepth != 1 {
			// 允许嵌套 matrix/cases 内的 \ref/\eqref 照常索引；嵌套环境内出现 \label/\tag 标记当前行不可绑定，
			// 且 \label 仍需以未绑定形态入表，避免漏检重复或悬空引用。
			cur := &rows[len(rows)-1]
			switch name {
			case "tag":
				cur.bad = true
			case "label", "ref", "eqref":
				if name == "label" {
					cur.bad = true
				}
				kj := skipSpaceAndComments(tex, t.e)
				ke := matchBrace(tex, kj)
				if ke < 0 {
					cur.bad = true
					return 0
				}
				key := tex[kj+1 : ke-1]
				if !refKey.MatchString(key) {
					if name == "label" {
						cur.invalidLbl = true
					}
					return ke
				}
				refs = append(refs, refToken{name: name, key: key, start: t.s, end: ke, depth: depth})
				return ke
			}
			return 0
		}
		cur := &rows[len(rows)-1]
		switch name {
		case "cr", "newline":
			if depth == 0 {
				rows = append(rows, rowAcc{})
			}
			return 0
		case "notag", "nonumber":
			cur.noTag = true
			return 0
		case "tag":
			tj := skipSpaceAndComments(tex, t.e)
			starred := tj < len(tex) && tex[tj] == '*'
			if starred {
				cur.bad = true
				return 0
			}
			te := matchBrace(tex, tj)
			if te < 0 {
				cur.bad = true
				return 0
			}
			key := strings.TrimSpace(tex[tj+1 : te-1])
			cur.tagCount++
			if depth != 0 || len(key) > 32 || !refNumber.MatchString(key) {
				cur.bad = true
			} else {
				cur.tagNum = key
			}
			return te
		case "label", "ref", "eqref":
			kj := skipSpaceAndComments(tex, t.e)
			ke := matchBrace(tex, kj)
			if ke < 0 {
				cur.bad = true
				return 0
			}
			key := tex[kj+1 : ke-1]
			if !refKey.MatchString(key) {
				cur.invalidLbl = true
				return ke
			}
			idx := len(refs)
			refs = append(refs, refToken{name: name, key: key, start: t.s, end: ke, depth: depth})
			if name == "label" {
				if depth == 0 {
					cur.labels = append(cur.labels, idx)
				} else {
					cur.bad = true
				}
			}
			return ke
		}
		return 0
	})

	if !closed || trailingNonSpace || nestedDisallowed {
		return nil, nil, false
	}
	if outerEnv == "multline" || outerEnv == "multline*" {
		var blk rowAcc
		for _, row := range rows {
			blk.labels = append(blk.labels, row.labels...)
			if row.tagCount > 0 {
				blk.tagCount += row.tagCount
				if row.tagNum != "" {
					blk.tagNum = row.tagNum
				}
			}
			if row.noTag {
				blk.noTag = true
			}
			if row.bad {
				blk.bad = true
			}
			if row.invalidLbl {
				blk.invalidLbl = true
			}
		}
		if blk.tagCount == 1 && !blk.bad && !blk.noTag && blk.tagNum != "" {
			tags = append(tags, blk.tagNum)
			if len(blk.labels) == 1 && !blk.invalidLbl {
				refs[blk.labels[0]].num = blk.tagNum
			}
		}
		return refs, tags, true
	}
	for _, row := range rows {
		if row.tagCount == 1 && !row.bad && !row.noTag && row.tagNum != "" {
			tags = append(tags, row.tagNum)
			if len(row.labels) == 1 && !row.invalidLbl {
				refs[row.labels[0]].num = row.tagNum
			}
		}
	}
	return refs, tags, true
}

// Use the frozen formula itself as evidence of identity inside a bilingual
// pair. Include label keys and tags. Ignore only top-level math spacing;
// preserve opaque arguments, text, comments, and control-word boundaries.
func formulaBodyFingerprint(tex string) string {
	tokens := scanTexTokens(tex)
	if hasMacroDef(tex, tokens) {
		return tex
	}
	key := make([]byte, 0, len(tex))
	depth := 0
	for _, t := range tokens {
		switch t.kind {
		case tokLBrace:
			depth++
		case tokRBrace:
			depth--
		case tokSpace:
			if depth == 0 {
				continue
			}
		}
		key = append(key, byte(t.kind))
		key = binary.AppendUvarint(key, uint64(t.e-t.s))
		key = append(key, tex[t.s:t.e]...)
	}
	return string(key)
}

// Index rendered text, never code examples, HTML comments/raw blocks,
// image alt text or link targets. An unnumbered or repeated declaration invalidates
// the key for the whole document, except inside one cleanly closed, unnested
// bilingual pair where translation (quoteDepth=0) and direct quoted original
// (quoteDepth=1) share the exact same explicit tag number and equation body.
func (d *Document) indexLabels() {
	hasLabelOrTag := strings.Contains(d.md, `\label`) || strings.Contains(d.md, `\tag`) ||
		(d.coverDoc != nil && (strings.Contains(d.coverDoc.md, `\label`) || strings.Contains(d.coverDoc.md, `\tag`)))
	if !hasLabelOrTag {
		return
	}

	type labelState struct {
		invalid    bool
		unpairable bool
		pairID     int
		num        string
		bodyFP     string
		seenTrans  bool
		seenOrig   bool
	}
	states := map[string]*labelState{}
	recordLabel := func(key string, canDeclare bool, num, bodyFP string, pairID, quoteDepth int) {
		st, exists := states[key]
		if !exists {
			st = &labelState{}
			states[key] = st
		}
		if st.invalid {
			return
		}
		if !canDeclare || num == "" {
			st.invalid = true
			return
		}
		if !exists {
			st.pairID = pairID
			st.num = num
			st.bodyFP = bodyFP
			if quoteDepth > 1 {
				st.unpairable = true
			}
			if pairID > 0 && quoteDepth == 1 {
				st.seenOrig = true
			} else {
				st.seenTrans = true
			}
			return
		}
		if st.unpairable || pairID == 0 || quoteDepth > 1 || st.pairID != pairID || st.num != num || st.bodyFP != bodyFP {
			st.invalid = true
			return
		}
		if quoteDepth == 1 {
			if st.seenOrig {
				st.invalid = true
				return
			}
			st.seenOrig = true
			return
		}
		if st.seenTrans {
			st.invalid = true
			return
		}
		st.seenTrans = true
	}

	type tagDecl struct {
		pairID    int
		bodyFP    string
		seenTrans bool
		seenOrig  bool
	}
	numDecls := map[string][]*tagDecl{}
	recordDisplayTag := func(num, bodyFP string, pairID, quoteDepth int) {
		if num == "" {
			return
		}
		if pairID > 0 && quoteDepth <= 1 {
			for _, decl := range numDecls[num] {
				if decl.pairID != pairID || decl.bodyFP != bodyFP {
					continue
				}
				if quoteDepth == 0 && !decl.seenTrans {
					decl.seenTrans = true
					return
				}
				if quoteDepth == 1 && !decl.seenOrig {
					decl.seenOrig = true
					return
				}
			}
		}
		decl := &tagDecl{pairID: pairID, bodyFP: bodyFP}
		if quoteDepth == 1 {
			decl.seenOrig = true
		} else {
			decl.seenTrans = true
		}
		numDecls[num] = append(numDecls[num], decl)
	}

	var inspectSlot func(doc *Document, slot string, inScript bool, pairID, quoteDepth int, seenSlots map[string]bool)
	inspectSlot = func(doc *Document, slot string, inScript bool, pairID, quoteDepth int, seenSlots map[string]bool) {
		if seenSlots[slot] {
			return
		}
		seenSlots[slot] = true
		raw, ok := doc.spans[slot]
		if !ok {
			return
		}
		if _, inner, isSup := UnwrapSupSubSpan(raw); isSup {
			if strings.Contains(inner, "⟦M") {
				for _, childSlot := range renderPhRe.FindAllString(inner, -1) {
					inspectSlot(doc, childSlot, true, pairID, quoteDepth, seenSlots)
				}
			}
			if strings.Contains(inner, `\label`) {
				for _, sp := range repair.MarkdownSpans(inner) {
					if sp.Kind != repair.InlineMath && sp.Kind != repair.DisplayMath {
						continue
					}
					_, tex := unwrapTeX(inner[sp.Start:sp.End])
					refs, _ := readRefs(tex)
					for _, r := range refs {
						if r.name == "label" {
							recordLabel(r.key, false, "", "", pairID, quoteDepth)
						}
					}
				}
			}
			return
		}
		if !IsMathSpan(raw) || (!strings.Contains(raw, `\label`) && !strings.Contains(raw, `\tag`)) {
			return
		}
		if v, ok := doc.numbering[raw]; ok {
			raw = v
		}
		display, tex := unwrapTeX(raw)
		refs, tags := readRefs(tex)
		bodyFP := formulaBodyFingerprint(tex)
		if display && !inScript {
			for _, num := range tags {
				recordDisplayTag(num, bodyFP, pairID, quoteDepth)
			}
		}
		for _, r := range refs {
			if r.name == "label" {
				recordLabel(r.key, display && !inScript && r.depth == 0, r.num, bodyFP, pairID, quoteDepth)
			}
		}
	}

	var walkSubtree func(doc *Document, n ast.Node, pairID, quoteDepth int, seenSlots map[string]bool)
	walkSubtree = func(doc *Document, n ast.Node, pairID, quoteDepth int, seenSlots map[string]bool) {
		if n == nil {
			return
		}
		switch n.(type) {
		case *ast.CodeBlock, *ast.FencedCodeBlock, *ast.CodeSpan, *ast.Image, *ast.HTMLBlock, *ast.RawHTML:
			return
		}
		if t, ok := n.(*ast.Text); ok {
			rawBytes := t.Segment.Value(doc.source)
			if bytes.Contains(rawBytes, []byte("⟦M")) {
				for _, slot := range renderPhRe.FindAllString(string(rawBytes), -1) {
					inspectSlot(doc, slot, false, pairID, quoteDepth, seenSlots)
				}
			}
		}
		childDepth := quoteDepth
		if _, isBQ := n.(*ast.Blockquote); isBQ {
			childDepth++
		}
		for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
			walkSubtree(doc, ch, pairID, childDepth, seenSlots)
		}
	}

	if d.coverDoc != nil && d.coverDoc.tree != nil {
		coverSeen := map[string]bool{}
		for ch := d.coverDoc.tree.FirstChild(); ch != nil; ch = ch.NextSibling() {
			walkSubtree(d.coverDoc, ch, 0, 0, coverSeen)
		}
	}

	pairMap := d.topNodeBilingualPairs()
	bodySeen := map[string]bool{}
	for ch := d.tree.FirstChild(); ch != nil; ch = ch.NextSibling() {
		walkSubtree(d, ch, pairMap[ch], 0, bodySeen)
	}

	// Different keys for the same number inside one pair cannot certify
	// each other. Do not invalidate independent labels outside that pair.
	type pairNumber struct {
		pair int
		num  string
	}
	conflicts := make(map[pairNumber]int)
	for num, decls := range numDecls {
		for _, d := range decls {
			if d.pairID > 0 {
				conflicts[pairNumber{d.pairID, num}]++
			}
		}
	}
	labels := make(map[string]string, len(states))
	for k, st := range states {
		if !st.invalid && conflicts[pairNumber{st.pairID, st.num}] <= 1 {
			labels[k] = st.num
		} else {
			labels[k] = ""
		}
	}
	dupNums := 0
	for _, decls := range numDecls {
		if len(decls) > 1 {
			dupNums += len(decls) - 1
		}
	}
	d.fx.audit.DuplicateNumbers = dupNums
	d.fx.labels = labels
}

func (d *Document) topNodeMarker(n ast.Node) string {
	p, ok := n.(*ast.Paragraph)
	if !ok {
		return ""
	}
	var b strings.Builder
	for ch := p.FirstChild(); ch != nil; ch = ch.NextSibling() {
		t, ok := ch.(*ast.Text)
		if !ok {
			return ""
		}
		b.Write(t.Segment.Value(d.source))
	}
	key := strings.TrimSpace(b.String())
	if marker, exists := d.pairs[key]; exists {
		return marker
	}
	return ""
}

// topNodeBilingualPairs assigns a unique positive pair ID to top-level AST nodes
// enclosed within strictly closed, unnested BilingualStart..BilingualEnd blocks.
// Nested or unclosed bilingual blocks get ID 0 so duplicate labels are rejected.
func (d *Document) topNodeBilingualPairs() map[ast.Node]int {
	pairMap := map[ast.Node]int{}
	if d == nil || d.tree == nil || len(d.pairs) == 0 {
		return pairMap
	}
	var top []ast.Node
	for ch := d.tree.FirstChild(); ch != nil; ch = ch.NextSibling() {
		top = append(top, ch)
	}
	nextID := 0
	for i := 0; i < len(top); i++ {
		if d.topNodeMarker(top[i]) != markdownmeta.BilingualStart {
			continue
		}
		depth := 1
		nested := false
		closeIdx := -1
		for j := i + 1; j < len(top); j++ {
			switch d.topNodeMarker(top[j]) {
			case markdownmeta.BilingualStart:
				depth++
				nested = true
			case markdownmeta.BilingualEnd:
				depth--
				if depth == 0 {
					closeIdx = j
				}
			}
			if depth == 0 {
				break
			}
		}
		if closeIdx < 0 {
			break
		}
		if !nested {
			nextID++
			for k := i + 1; k < closeIdx; k++ {
				pairMap[top[k]] = nextID
			}
		}
		i = closeIdx
	}
	return pairMap
}

func (f *texFixer) reference(name, key string, count bool) string {
	v := f.labels[key]
	if count {
		if v == "" {
			f.audit.Unresolved++
		} else {
			f.audit.Resolved++
		}
	}
	if name == "eqref" && v != "" {
		return "(" + v + ")"
	}
	return v
}

// ReferenceText restores a frozen prose reference. Plain metadata extraction
// uses count=false so a cover heading is not counted twice.
func (d *Document) ReferenceText(raw string, count bool) (string, bool) {
	if !(strings.HasPrefix(raw, `\ref{`) || strings.HasPrefix(raw, `\eqref{`)) || !strings.HasSuffix(raw, "}") {
		return "", false
	}
	if d == nil || d.fx == nil {
		return raw, true
	}
	i := strings.IndexByte(raw, '{')
	v := d.fx.reference(raw[1:i], raw[i+1:len(raw)-1], count)
	if v == "" {
		return raw, true
	}
	return v, true
}

func (f *texFixer) resolveRefs(tex string, display bool) string {
	refs, _ := readRefs(tex)
	var edits []texEdit
	for _, r := range refs {
		if r.name == "label" {
			if !display || r.depth != 0 || r.num == "" || f.labels[r.key] != r.num {
				f.audit.UnboundLabels++
				continue
			}
			edits = append(edits, texEdit{r.start, r.end, " "})
		} else if v := f.reference(r.name, r.key, true); v != "" {
			edits = append(edits, texEdit{r.start, r.end, `{\text{` + v + "}}"})
		}
	}
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}
