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
	name, key         string
	start, end, depth int
}

// Read only active commands. A line break, nested alignment or second tag
// makes the association ambiguous, even when its number looks plausible.
func readRefs(tex string) (refs []refToken, number string) {
	if !strings.Contains(tex, `\label`) && !strings.Contains(tex, `\ref`) && !strings.Contains(tex, `\eqref`) && !strings.Contains(tex, `\tag`) {
		return
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return
	}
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
			refs = append(refs, refToken{name, key, t.s, end, depth})
		} else {
			ambiguous = true
		}
		return end
	})
	if ambiguous {
		number = ""
	}
	return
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
		refs, num := readRefs(tex)
		bodyFP := formulaBodyFingerprint(tex)
		if display && !inScript && num != "" {
			recordDisplayTag(num, bodyFP, pairID, quoteDepth)
		}
		for _, r := range refs {
			if r.name == "label" {
				recordLabel(r.key, display && !inScript && r.depth == 0, num, bodyFP, pairID, quoteDepth)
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
	refs, num := readRefs(tex)
	var edits []texEdit
	for _, r := range refs {
		if r.name == "label" {
			if !display || r.depth != 0 || num == "" || f.labels[r.key] != num {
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
