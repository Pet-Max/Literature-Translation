package typstconv

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"literature-translation/internal/repair"
)

// FormulaKind 是一条公式的归属。
type FormulaKind uint8

const (
	FormulaConverted   FormulaKind = iota // 正常转换
	FormulaRed                            // 内嵌 KaTeX 会拒绝，导出继续，公式按源码显示
	FormulaUnsupported                    // 自研不支持或无法判定，默认整份失败，可显式选择保留源码
)

// FormulaError 是一条公式被归到 FormulaRed 或 FormulaUnsupported 的原因。Pos 是出错记号在 TeX 源里的字节偏移。
type FormulaError struct {
	Kind   FormulaKind
	Pos    int
	Reason string
}

func (e *FormulaError) Error() string { return e.Reason }

// FormulaRow 是自带编号的环境（不带星号的 align、gather、equation）里的一行。
type FormulaRow struct {
	Cells  []string // 这一行的各个格子，Typst 数学写法，不含外层的 $
	Tag    string   // 这一行 \tag{…} 的内容，Typst 代码层的表达式；没有则为空
	Star   bool     // 这一行是 \tag*（不套括号）
	Number bool     // 这一行没有 \tag、\nonumber，要自动编号；号码由调用方按全文顺序给
	Gap    float64  // 这一行末尾 \\[长度] 指定的额外行距（em）
}

// FormulaResult 是一条公式的转换结果。
type FormulaResult struct {
	Kind    FormulaKind
	Code    string       // FormulaConverted：公式的 Typst 数学写法，不含外层的 $
	Tag     string       // FormulaConverted：\tag{…} 的内容，Typst 代码层的表达式（\tag 套了括号）；没有则为空
	Star    bool         // FormulaConverted：\tag 是带星号的写法，内容没有套括号
	Env     string       // FormulaConverted：整条行间公式就是一个自带编号的环境时，环境的名字
	Rows    []FormulaRow // FormulaConverted：此时它的各行
	Hlines  [][]bool     // FormulaConverted：自带编号环境各行边界的横线列表（len = len(Rows)+1，false 实线 / true 虚线）
	PairGap bool         // FormulaConverted：自带编号的 align/alignat{0} 环境各列对之间需保留 1em 间距
	Pos     int          // FormulaRed / FormulaUnsupported：出错记号的位置
	Reason  string       // FormulaRed / FormulaUnsupported：原因
}

type texMode uint8

const (
	modeMath texMode = iota
	modeText
)

type texStyle uint8

const (
	styleDisplay texStyle = iota
	styleText
	styleScript
	styleScriptScript
)

// script 是上一级样式里上下标用的样式。
func (s texStyle) script() texStyle {
	if s == styleDisplay || s == styleText {
		return styleScript
	}
	return styleScriptScript
}

// frac 是上一级样式里分子、分母用的样式。
func (s texStyle) frac() texStyle {
	if s == styleDisplay {
		return styleText
	}
	return s.script()
}

// wrap 把一段数学写法强制成本样式的 Typst 函数调用。行内样式也要写出来：Typst 里嵌在别处的公式
// 自己会带一种样式，不写明就跟外面走。
func (s texStyle) wrap(code string) string {
	switch s {
	case styleDisplay:
		return "display(" + code + ")"
	case styleScript:
		return "script(" + code + ")"
	case styleScriptScript:
		return "sscript(" + code + ")"
	}
	return "inline(" + code + ")"
}

// scale 返回当前数学样式相对 display/text 的几何缩放系数（供伸展箭头与装饰的最小宽度/线粗使用）。
func (s texStyle) scale() float64 {
	switch s {
	case styleScript:
		return 0.7
	case styleScriptScript:
		return 0.5
	}
	return 1.0
}

// texVal 是一段解析结果。
//   - code 是它的 Typst 写法。数学模式下是可以直接放进公式里的片段；文本模式下是一个代码层的
//     表达式（字符串字面量、函数调用，或者用 + 连起来的一串），放进公式时要加 #。
//   - text 是文本模式下攒着的原样文字；hold 为 true 时这段文字已经并进了 text，调用方不必再处理连字。
//   - atom：排出来是一个对象（一个记号或一次函数调用），上下标可以直接接在后面；否则要用 attach。
//   - group：花括号组或者命令的参数，空组也算一个对象。
//   - blank：间距这类排出来没有字符、但占着一个位置的节点。
//   - skip：0 普通；1 内嵌 KaTeX不排出来的内部命令（上下标会越过它）；2 开关，只影响同一组的后续内容。
//   - sym 是单个符号按内嵌 KaTeX的排法显示出来的字符，给 \not 找预组合字符用；cls 是它的间距类别；
//     tok 是它在 TeX 源里的记号（命令名，或者字符本身）。
//   - node：排出来至少有一个节点（空组、只写了 \relax 的内容没有）。
type texVal struct {
	code  string
	text  string
	sym   string
	cls   string
	tok   string
	atom  bool
	group bool
	blank bool
	hold  bool
	node  bool
	skip  uint8
	op    *texOp
	sw    *texSwitch
}

// texSwitch 是「从这里到组末」都套上的一层写法。
type texSwitch struct {
	open  string
	close string
}

type texItem struct {
	sw  *texSwitch
	val texVal
}

// texOp 是一个可以带上下标的对象（函数名、大运算符），记录内嵌 KaTeX排它的上下标的方式。
type texOp struct {
	code   string
	ctrl   bool // 后面可以跟 \limits、\nolimits
	limits bool // 上下标排在上下方
	always bool // 行内公式里也照 limits 排
	sticky bool // \nolimits 在行间公式里不起作用的那一类（\limsup、\operatorname*）
}

type formulaAbort struct {
	kind   FormulaKind
	pos    int
	reason string
}

// texTagState 记录当前公式或当前行的 \tag；内嵌 KaTeX 将其存于单一槽位，
// 自带编号的环境在每行末尾取走，其余位置不会显示，且同一行/公式内不允许重复声明。
type texTagState struct {
	set     bool
	starred bool
	code    string
	inEnv   bool // 是在环境里写的：没有自带编号的环境来取它，它不会显示出来
}

// texTextRun 攒着文本模式下可能组成连字的连续字符（-、'、`）。
type texTextRun struct {
	kind byte
	n    int
}

type formulaRedState struct {
	first *FormulaError
}

type texParser struct {
	toks        []token
	i           int
	display     bool
	mode        texMode
	style       texStyle
	font        string  // 当前数学字体：\mathbf 一类命令和 \bf 一类开关设置的，到组末恢复
	titalic     bool    // 文本模式下当前是不是斜体：\emph 靠它切换
	tcal        bool    // 文本模式下当前是否处于 \cal 花体开关作用域
	sizeScale   float64 // 当前字号开关相对基准字号的绝对倍数（默认 1.0），避免连续字号开关叠乘
	env         int     // 环境嵌套层数
	multiRow    bool    // 当前环境可以有多行：其中 \cr 是换行的另一种写法
	noCr        int     // 不把 \cr 当普通换行的位置数（参数、上下标这类）
	groups      int     // 花括号组嵌套层数
	left        int     // \left … \right 嵌套层数
	tag         texTagState
	rowNo       bool // 自带编号的环境里当前这一行写过 \nonumber
	autoPos     int  // 第一个自带编号的环境的 \begin 记号在源里的位置；-1 表示没有
	autoEnd     int  // 第一个自带编号的环境的 \end{...} 之后的记号下标；-1 表示没有
	autoRows    []FormulaRow
	autoHlines  [][]bool
	autoName    string
	autoPairGap bool
	redState    *formulaRedState // 跨 subParse/reparse 共享的首个 FormulaRed 错误记录，避免值拷贝恢复丢失
	run         texTextRun
	nested      byte // 文本模式里嵌着的公式的结束记号：'$' 或 ')'; 0 表示不在这种位置
}

// Formula 判断一条公式的归类；为 FormulaConverted 时给出 Typst 数学写法。tex 是清洗后的 TeX 源
// （不含两端的 $ 或 $$）；display 为 true 表示行间公式。
func Formula(tex string, display bool) (res FormulaResult) {
	toks, bad := lexTeX(tex)
	if bad != nil {
		if bad.Kind == FormulaRed {
			if pos, reason, ok := auditScopeForRed(toks); !ok {
				return FormulaResult{Kind: FormulaUnsupported, Pos: pos, Reason: reason}
			}
		}
		return FormulaResult{Kind: bad.Kind, Pos: bad.Pos, Reason: bad.Reason}
	}
	p := &texParser{toks: toks, display: display, sizeScale: 1.0, autoPos: -1, autoEnd: -1, redState: &formulaRedState{}}
	defer func() {
		if r := recover(); r != nil {
			abort, ok := r.(formulaAbort)
			if !ok {
				panic(r)
			}
			res = FormulaResult{Kind: abort.kind, Pos: abort.pos, Reason: abort.reason}
		}
		if res.Kind == FormulaConverted && p.redState != nil && p.redState.first != nil {
			res = FormulaResult{Kind: FormulaRed, Pos: p.redState.first.Pos, Reason: p.redState.first.Reason}
		}
		// 判红前必须确认整条公式（按上下文）均位于已审计语法范围内，
		// 遇到未审计的宏、展开控制或未实现 KaTeX 命令一律退回 FormulaUnsupported。
		if res.Kind == FormulaRed {
			if pos, reason, ok := auditScopeForRed(toks); !ok {
				res = FormulaResult{Kind: FormulaUnsupported, Pos: pos, Reason: reason}
			}
		}
	}()
	return p.parse()
}

func (p *texParser) parse() FormulaResult {
	p.style = styleText
	if p.display {
		p.style = styleDisplay
	}
	p.skipSpaces()
	first := p.toks[p.i].pos
	var segs []string
	var seps []string
	for {
		v := p.parseExpr(true)
		if v.code != "" {
			segs = append(segs, v.code)
		}
		t := p.peek()
		if t.kind == tokEOF {
			break
		}
		// 表达式只在结束记号处停下：顶层除换行外，其余都是多余的。
		if !p.atRowBreak(t) {
			p.red(t.pos, "多出的「"+tokenShown(t)+"」")
		}
		p.next()
		gap, hasGap := p.lineBreak(t)
		if v.code != "" {
			if hasGap && gap != 0 {
				seps = append(seps, " #linebreak() #v("+emLength(gap)+") ")
			} else {
				seps = append(seps, " #linebreak() ")
			}
		}
	}
	// 环境里写的 \tag 没有自带编号的环境来取，不显示
	showTag := p.tag.set && !p.tag.inEnv
	if p.autoPos >= 0 {
		// 自带编号的环境必须完整占据整条顶层行间公式；前后存在任何有效记号一律判为不支持，
		// 不静默丢弃环境之外的内容。
		if p.autoPos != first {
			p.fail(p.autoPos, "自带编号的环境前面还有其它公式内容，自研无法确定它的编号位置")
		}
		if p.autoEnd < 0 {
			p.fail(p.autoPos, "自带编号的环境结构不完整")
		}
		for j := p.autoEnd; j < len(p.toks); j++ {
			tk := p.toks[j]
			if tk.kind == tokEOF {
				break
			}
			if tk.kind == tokSpace {
				continue
			}
			p.fail(tk.pos, "自带编号的环境后面还有其它公式内容，自研无法确定它的编号位置")
		}
		return FormulaResult{Kind: FormulaConverted, Env: p.autoName, Rows: p.autoRows, Hlines: p.autoHlines, PairGap: p.autoPairGap}
	}
	var joined strings.Builder
	for i, s := range segs {
		if i > 0 {
			sep := " #linebreak() "
			if i-1 < len(seps) {
				sep = seps[i-1]
			}
			joined.WriteString(sep)
		}
		joined.WriteString(s)
	}
	res := FormulaResult{Kind: FormulaConverted, Code: joined.String()}
	if showTag {
		res.Tag, res.Star = p.tag.code, p.tag.starred
	}
	return res
}

// ---- 记号 ----

func (p *texParser) peek() token { return p.toks[p.i] }

func (p *texParser) next() token {
	t := p.toks[p.i]
	if t.kind != tokEOF {
		p.i++
	}
	return t
}

func (p *texParser) skipSpaces() {
	for p.toks[p.i].kind == tokSpace {
		p.i++
	}
}

func (p *texParser) peekIs(ch string) bool { return isChar(p.peek(), ch) }

func isChar(t token, s string) bool { return t.kind == tokChar && t.text == s }

func isCtrl(t token, name string) bool { return t.kind == tokCtrl && t.text == name }

func tokenShown(t token) string {
	switch t.kind {
	case tokCtrl:
		return "\\" + t.text
	case tokVerb:
		return "\\verb"
	case tokSpace:
		return " "
	case tokEOF:
		return "结尾"
	}
	return t.text
}

// tokenRaw 是一个记号在源里的写法。
func tokenRaw(t token) string {
	switch t.kind {
	case tokCtrl:
		return "\\" + t.text
	case tokVerb:
		return "\\verb"
	}
	return t.text
}

// atEndToken 报告 t 是否是内嵌 KaTeX在表达式层面一律停下的记号。
func atEndToken(t token) bool {
	return t.kind == tokEOF || isChar(t, "}") || isChar(t, "&") ||
		(t.kind == tokCtrl && (t.text == "end" || t.text == "right" || t.text == "endgroup" || t.text == "egroup"))
}

func isRowBreak(t token) bool {
	return isCtrl(t, "\\") || isCtrl(t, "newline")
}

// atRowBreak 报告 t 在当前位置是不是换行：双反斜杠、\newline，以及可以有多行的环境里的 \cr。
func (p *texParser) atRowBreak(t token) bool {
	return isRowBreak(t) || (isCtrl(t, "cr") && p.multiRow)
}

// stop 按一条已经判好的错误中止解析。解析到第一处错误就停，所以先判到的为准。
func (p *texParser) stop(e *FormulaError) {
	panic(formulaAbort{kind: e.Kind, pos: e.Pos, reason: e.Reason})
}

// red 把公式判为 FormulaRed：内嵌 KaTeX 在这个位置一定会报错。
func (p *texParser) red(pos int, reason string) {
	p.stop(&FormulaError{Kind: FormulaRed, Pos: pos, Reason: reason})
}

// recordRed 记录首个 FormulaRed 错误但继续向后解析，确保后面的未审计或宏构造能被优先判为 FormulaUnsupported。
func (p *texParser) recordRed(pos int, reason string) {
	if p.redState == nil {
		p.redState = &formulaRedState{}
	}
	if p.redState.first == nil {
		p.redState.first = &FormulaError{Kind: FormulaRed, Pos: pos, Reason: reason}
	}
}

// fail 把公式判为 FormulaUnsupported：自研不支持，或者无法确定内嵌 KaTeX 是否接受。
func (p *texParser) fail(pos int, reason string) {
	p.stop(&FormulaError{Kind: FormulaUnsupported, Pos: pos, Reason: reason})
}

// setMode 切换解析模式。文本模式下连字只在同一段文字里成立，换模式就从头攒。
func (p *texParser) setMode(mode texMode) {
	p.mode = mode
	p.run = texTextRun{}
}

func (p *texParser) curSizeScale() float64 {
	if p.sizeScale <= 0 {
		return 1.0
	}
	return p.sizeScale
}

// restore 恢复进入组之前的样式、字体、字号倍数和模式。
func (p *texParser) restore(save *texParser) {
	p.style, p.mode, p.font, p.titalic, p.tcal, p.sizeScale, p.run =
		save.style, save.mode, save.font, save.titalic, save.tcal, save.sizeScale, save.run
}

// ---- 表达式 ----

// parseExpr 读到结束记号为止。breaks 为 true 时换行记号也算结束，由调用方处理换行。
func (p *texParser) parseExpr(breaks bool) texVal {
	var items []texItem
	if p.mode == modeText {
		outer := p.run
		p.run = texTextRun{}
		defer func() { p.run = outer }()
	}
	start, entry := p.i, *p
	infixAt, infixTok, denStart := -1, token{}, 0
	var thick float64
	var thickBlank bool
	for {
		if p.mode == modeText && p.peek().kind == tokSpace {
			// 文本模式里连续的空白排成一个不断开的空格，并且打断连字
			for p.peek().kind == tokSpace {
				p.next()
			}
			f := p.textFlush()
			items = append(items, texItem{val: texVal{text: f.text + "\u00a0", hold: true}})
			continue
		}
		p.skipSpaces()
		t := p.peek()
		if atEndToken(t) || (breaks && p.atRowBreak(t)) || p.atNestedEnd(t) {
			break
		}
		if p.mode == modeMath && t.kind == tokCtrl {
			if sized, isInfix := texInfixNames[t.text]; isInfix {
				if infixAt >= 0 {
					p.red(t.pos, "同一组里有两条 "+tokenShown(t)+" 这类命令")
				}
				p.next()
				infixAt, infixTok = p.i-1, t
				if sized {
					thick, thickBlank = p.readSize(t, true, tokenShown(t)+" 的线粗")
				}
				denStart = p.i
				continue
			}
		}
		v := p.parseAtom()
		if p.mode == modeText {
			if v.skip == 1 {
				continue
			}
			if !v.hold {
				if f := p.textFlush(); f.text != "" {
					items = append(items, texItem{val: f})
				}
			}
			switch {
			case v.text != "" || v.code != "":
				items = append(items, texItem{val: v})
			case v.skip == 2:
				items = append(items, texItem{sw: v.sw})
			}
			continue
		}
		switch v.skip {
		case 1:
		case 2:
			items = append(items, texItem{sw: v.sw})
		default:
			items = append(items, texItem{val: v})
		}
	}
	if p.mode == modeText {
		if f := p.textFlush(); f.text != "" {
			items = append(items, texItem{val: f})
		}
		v := finishText(items)
		v.node = len(items) > 0
		return v
	}
	if infixAt < 0 {
		return joinMath(items)
	}
	// 中缀命令前后的内容都按这一段开始时的状态重新读：\displaystyle 这类开关只管到中缀命令为止。
	// 这里取 p.toks 而非入口快照，确保宏展开拼接后的切片下标一致。
	return entry.emitInfix(infixTok, p.toks[start:infixAt], p.toks[denStart:p.i], thick, thickBlank)
}

// atNestedEnd 报告 t 是不是文本模式里嵌着的那段公式的结束记号。
func (p *texParser) atNestedEnd(t token) bool {
	return (p.nested == '$' && isChar(t, "$")) || (p.nested == ')' && isCtrl(t, ")"))
}

// joinMath 把各个片段用空格隔开拼起来，开关套在它之后的所有内容外面。
// 相邻的两个字符串并成一个：Typst 会在两个文字片段之间加空。
func joinMath(items []texItem) texVal {
	var tail string
	group, wrapped := false, false
	single, nonEmpty := -1, 0
	for i := len(items) - 1; i >= 0; i-- {
		if sw := items[i].sw; sw != nil {
			if tail != "" {
				tail = sw.open + tail + sw.close
			}
			wrapped = true
			continue
		}
		v := items[i].val
		group = group || v.group
		if v.code == "" {
			continue
		}
		nonEmpty++
		if tail == "" {
			tail = v.code
			single = i
		} else if left, ok1 := unescapeTypstString(v.code); ok1 {
			if right, ok2 := unescapeTypstString(tail); ok2 {
				tail = typstString(left + right)
			} else {
				tail = v.code + " " + tail
			}
		} else {
			tail = v.code + " " + tail
		}
	}
	if nonEmpty == 1 && !group && !wrapped {
		v := items[single].val
		v.node = true
		return v
	}
	return texVal{code: tail, group: group, node: len(items) > 0}
}

// isString 报告一段写法是不是一个字符串字面量。
func isString(code string) bool {
	if len(code) < 2 || code[0] != '"' {
		return false
	}
	for i := 1; i < len(code); i++ {
		switch code[i] {
		case '\\':
			i++
		case '"':
			return i == len(code)-1
		}
	}
	return false
}

// finishText 把文本模式的片段拼起来。只有文字时合成一个字符串字面量；带格式时按开关分段，
// 每段是一个代码层的表达式，段与段之间用 + 连。
func finishText(items []texItem) texVal {
	var text strings.Builder
	formatted := false
	for _, it := range items {
		if it.sw != nil || it.val.code != "" {
			formatted = true
			continue
		}
		text.WriteString(it.val.text)
	}
	if !formatted {
		s := text.String()
		return texVal{code: typstString(s), text: s, atom: true, group: true}
	}
	var segments, parts []string
	var active []*texSwitch
	closeSegment := func() {
		if len(parts) == 0 {
			return
		}
		seg := strings.Join(parts, " + ")
		// 逆序包裹，使后出现的开关位于最内层并覆盖先前开关的字体/颜色/字号属性。
		for i := len(active) - 1; i >= 0; i-- {
			seg = active[i].open + seg + active[i].close
		}
		segments = append(segments, seg)
		parts = nil
	}
	for _, it := range items {
		if it.sw != nil {
			closeSegment()
			active = append(active, it.sw)
			continue
		}
		v := it.val
		switch {
		case v.code != "":
			parts = append(parts, v.code)
		case v.text != "":
			parts = append(parts, typstString(v.text))
		}
	}
	closeSegment()
	if len(segments) == 0 {
		return texVal{group: true}
	}
	return texVal{code: strings.Join(segments, " + "), group: true}
}

// lineBreak 处理换行记号：仅当 \\ 后紧跟（无前导空白）[长度] 时按 KaTeX 规则读取行距。
// 不特殊处理 \\*（KaTeX 将 * 作为普通正文显示），且不允许空长度 \\[]（判 FormulaRed）。
func (p *texParser) lineBreak(at token) (float64, bool) {
	if isCtrl(at, "\\") && p.peekIs("[") {
		open := p.next()
		raw := p.rawBody("]")
		em, blank, ok := texSize(raw)
		if !ok || blank {
			p.red(open.pos, "现有引擎不接受换行后的行距「"+raw+"」")
		}
		return em, true
	}
	return 0, false
}

// ---- 对象与上下标 ----

// parseAtom 读一个对象，再把它的 \limits、上下标和撇号接上。
func (p *texParser) parseAtom() texVal {
	p.skipSpaces()
	at := p.peek()
	var base texVal
	if p.mode == modeText || !scriptStart(at) {
		base = p.parseGroup()
		if base.skip != 0 || p.mode == modeText {
			return base
		}
	}
	op := base.op
	base.op = nil
	sup, sub := "", ""
	supSet, subSet := false, false
	primes := 0
done:
	for {
		p.skipSpaces()
		t := p.peek()
		switch {
		case isCtrl(t, "limits"), isCtrl(t, "nolimits"):
			if op == nil || !op.ctrl {
				p.red(t.pos, "\\limits、\\nolimits 只能跟在运算符后面")
			}
			yes := t.text == "limits"
			if op.sticky {
				if op.always {
					op.limits = yes
				}
			} else {
				op.limits, op.always = yes, true
			}
			p.next()
		case isChar(t, "^"), isChar(t, "_"):
			if isChar(t, "^") {
				if supSet {
					p.red(t.pos, "同一个对象带了两个上标")
				}
				p.next()
				sup, supSet = p.scriptArg(t).code, true
			} else {
				if subSet {
					p.red(t.pos, "同一个对象带了两个下标")
				}
				p.next()
				sub, subSet = p.scriptArg(t).code, true
			}
		case isChar(t, "'"), isCtrl(t, "rq"):
			if supSet {
				p.red(t.pos, "同一个对象带了两个上标")
			}
			for isChar(p.peek(), "'") || isCtrl(p.peek(), "rq") {
				p.next()
				primes++
			}
			supSet = true
			// 紧跟（中间不能有空格）的 ^ 并进同一个上标
			if p.peekIs("^") {
				at := p.next()
				sup = p.scriptArg(at).code
			}
		case t.kind == tokChar && katexScriptCharMap[t.text].char != "":
			isSub := katexScriptCharMap[t.text].sub
			mapped := ""
			for {
				c := katexScriptCharMap[p.peek().text]
				if c.char == "" || c.sub != isSub {
					break
				}
				mapped += c.text
				p.next()
			}
			code := p.subParse(mapped, modeMath, p.style.script()).code
			if isSub {
				sub, subSet = code, true
			} else {
				sup, supSet = code, true
			}
		default:
			break done
		}
	}
	if primes > 0 {
		marks := strings.TrimSuffix(strings.Repeat("prime ", primes), " ")
		if sup == "" {
			sup = marks
		} else {
			sup = marks + " " + sup
		}
	}
	if !supSet && !subSet {
		return base
	}
	if sup == "" && sub == "" {
		return base
	}
	if base.skip == 2 {
		// 开关本身不占位置：上下标挂在零宽空盒上（Typst 数学模式里 nothing 是空集符号 ∅，严禁使用）。
		return texVal{code: "attach(#h(0pt), " + scriptArgs(sup, sub) + ")", atom: true, sw: base.sw, skip: 2}
	}
	code := base.code
	switch {
	case op != nil:
		code = renderOp(op, p.style, sup, sub)
	case base.atom && !isString(code):
		if needsSideScripts(base) {
			code = "scripts(" + code + ")"
		}
		code += scriptSuffix(sup, sub)
	default:
		code = "attach(" + content(base) + ", " + scriptArgs(sup, sub) + ")"
	}
	return texVal{code: code, atom: true, group: base.group}
}

// needsSideScripts 报告一个非 op 原子在 Typst 里附着上下标时是否需要显式包一层 scripts(...)，
// 防止 Typst 把关系符（=、→、\mid 等）或含 limits(...) 的堆叠基座（\overset/\underset/\stackrel）
// 的外层上下标错误地排到正上方/正下方。
func needsSideScripts(base texVal) bool {
	if base.cls == "rel" {
		return true
	}
	if strings.Contains(base.code, "limits(") || strings.Contains(base.code, `"relation"`) {
		return true
	}
	switch base.sym {
	case "=", "<", ">", "≤", "≥", "→", "←", "↔", "⇒", "⇐", "⇔", "↦",
		"∼", "≈", "≡", "≠", "∝", "⊂", "⊃", "⊆", "⊇", "∈", "∉", "∋",
		"⊢", "⊣", "⊨", "⊥", "⊤", "≝", "≜", "≔", "≕",
		"⟶", "⟵", "⟷", "⟹", "⟸", "⟺", "⟼":
		return true
	}
	return false
}

// scriptStart 报告 t 是不是上下标、撇号（含 \rq）的开头（前面没有对象时也允许出现）。
func scriptStart(t token) bool {
	return isChar(t, "^") || isChar(t, "_") || isChar(t, "'") || isCtrl(t, "rq")
}

// scriptSuffix 是直接接在对象后面的上下标。
func scriptSuffix(sup, sub string) string {
	var b strings.Builder
	if sup != "" {
		b.WriteString("^(" + sup + ")")
	}
	if sub != "" {
		b.WriteString("_(" + sub + ")")
	}
	return b.String()
}

// scriptArgs 是 attach 的上下标参数（使用 tr/br 固定在右上/右下，避免 Typst 对非原子基座堆叠到正上下）。
func scriptArgs(sup, sub string) string {
	var parts []string
	if sup != "" {
		parts = append(parts, "tr: "+sup)
	}
	if sub != "" {
		parts = append(parts, "br: "+sub)
	}
	return strings.Join(parts, ", ")
}

// renderOp 给运算符接上下标：排在上下方的用 limits(op)_(...)，排在两侧的用 scripts(op)_(...)，与内嵌 KaTeX一致。
func renderOp(op *texOp, style texStyle, sup, sub string) string {
	stacked := op.limits && (style == styleDisplay || op.always)
	if op.sticky {
		stacked = op.always && (style == styleDisplay || op.limits)
	}
	suffix := scriptSuffix(sup, sub)
	if stacked {
		return "limits(" + op.code + ")" + suffix
	}
	return "scripts(" + op.code + ")" + suffix
}

// scriptArg 读 ^ 或 _ 后面的对象。内嵌 KaTeX遇到什么都不排的内部命令会越过它。
func (p *texParser) scriptArg(at token) texVal {
	saveStyle := p.style
	p.style = saveStyle.script()
	defer func() { p.style = saveStyle }()
	for {
		p.skipSpaces()
		if p.expandIfBraket() {
			continue
		}
		t := p.peek()
		if t.kind == tokEOF || atEndToken(t) || isRowBreak(t) {
			p.red(at.pos, "上下标后面没有内容")
		}
		if t.kind == tokCtrl && texInternal[t.text] {
			p.next()
			continue
		}
		if t.kind == tokCtrl && isBareRejected(t.text) {
			p.red(t.pos, "现有引擎不接受把 "+tokenShown(t)+" 直接放在上下标位置")
		}
		if isCtrl(t, "cr") && p.multiRow {
			p.red(t.pos, "现有引擎不接受把 "+tokenShown(t)+" 放在上下标位置")
		}
		v := p.parseGroup()
		if v.skip == 1 {
			continue
		}
		if v.skip != 0 {
			p.fail(t.pos, "自研不支持把 "+tokenShown(t)+" 放在上下标位置")
		}
		return v
	}
}

// isBareRejected：内嵌 KaTeX不允许不加花括号直接当上标、下标的函数。清单生成器测出了绝大部分；
// begin、left、middle、right 取参数时自己往后读记号，生成器没有收，实测同样会报错，这里补上。
func isBareRejected(name string) bool {
	return katexNoBareSet[name] || name == "begin" || name == "left" || name == "middle" || name == "right" || name == "rq" ||
		name == "," || name == ":" || name == ";" || name == ">" || name == "!"
}

// subParse 把一段 TeX 原文另起一层解析。
func (p *texParser) subParse(tex string, mode texMode, style texStyle) texVal {
	toks, bad := lexTeX(tex)
	if bad != nil {
		p.stop(bad)
	}
	save := *p
	p.toks, p.i, p.groups = toks, 0, p.groups+1
	p.noCr = 0
	p.setMode(mode)
	p.style, p.font = style, save.font
	v := p.parseExpr(false)
	p.skipSpaces()
	closed := p.peek().kind == tokEOF
	tag := p.tag
	*p = save
	if !closed {
		p.red(save.toks[save.i].pos, "这一段内容的括号不配对")
	}
	// \tag 属于整条公式，写在参数里也照样算数（自带编号环境已由 groups 深度检查拦截）。
	p.tag = tag
	return v
}

// ---- 组与参数 ----

// content 是一段解析结果作为 attach 底座的写法；空内容给零宽空盒（Typst 数学模式里 nothing 会画出空集符号 ∅）。
func content(v texVal) string {
	if v.code == "" {
		return "#h(0pt)"
	}
	return v.code
}

// argOf 是一段解析结果作为数学函数参数的写法；空内容给一个不占地方的盒子。
func argOf(v texVal) string {
	if v.code == "" {
		return "#h(0pt)"
	}
	return v.code
}

func atomv(code string) texVal { return texVal{code: code, atom: true} }

// mathIn 把一段数学写法包成嵌在代码层里的行内公式，并保持当前样式。
func (p *texParser) mathIn(code string) string {
	if code == "" {
		code = "#h(0pt)"
	}
	return "$ " + p.style.wrap(code) + " $"
}

// parseGroup 读一个对象：花括号组、命令或者单个字符。
func (p *texParser) parseGroup() texVal {
	p.skipSpaces()
	for p.expandIfBraket() {
		p.skipSpaces()
	}
	t := p.peek()
	switch {
	case t.kind == tokEOF:
		p.red(t.pos, "这里缺少内容")
	case isChar(t, "{"):
		p.next()
		v, _ := p.braceGroup("}")
		return v
	case isCtrl(t, "bgroup"):
		p.next()
		v, _ := p.braceGroup("}")
		return v
	case isCtrl(t, "begingroup"):
		p.next()
		v, _ := p.braceGroup("endgroup")
		return v
	case t.kind == tokCtrl:
		p.next()
		return p.command(t)
	case t.kind == tokVerb:
		p.next()
		return p.verb(t)
	}
	p.next()
	if p.mode == modeText {
		if isChar(t, "$") {
			return p.nestedMath(t, "$")
		}
		return p.textChar(t)
	}
	return p.mathChar(t)
}

// braceGroup 读 {… } 的内容（左花括号已经读过），closes 是应当闭合它的记号。
// 组内的样式、字体、模式改变到组末为止。single 报告组里是不是只有单独一个符号。
func (p *texParser) braceGroup(closes string) (texVal, bool) {
	save := *p
	p.groups++
	noCr := p.noCr
	p.noCr = 0
	v := p.parseExpr(false)
	p.skipSpaces()
	t := p.peek()
	var matched bool
	if closes == "endgroup" {
		matched = isCtrl(t, "endgroup")
	} else {
		matched = isChar(t, closes) || isCtrl(t, "egroup")
	}
	if !matched {
		p.red(t.pos, "花括号组没有闭合")
	}
	p.next()
	p.groups--
	p.noCr = noCr
	p.restore(&save)
	single := v.atom && v.sym != ""
	v.group, v.atom = true, false
	return v, single
}

// readArg 读一个参数：花括号组，或者单个记号。mode 是内嵌 KaTeX读这个参数时用的模式。
// 不加花括号时，内嵌 KaTeX只给这一个记号：自己还要参数的命令一律报错；什么都不排的命令
// （\relax、\displaystyle 这类）排出来是空的。single 报告这个参数是不是单独一个符号。
func (p *texParser) readArg(cmd token, mode texMode, what string) (texVal, bool) {
	p.skipSpaces()
	t := p.peek()
	if t.kind == tokEOF {
		p.red(t.pos, what+"没有写完")
	}
	if isChar(t, "{") {
		p.next()
		save := *p
		p.setMode(mode)
		v, single := p.braceGroup("}")
		p.restore(&save)
		return v, single
	}
	if atEndToken(t) || isRowBreak(t) || (mode == modeText && isChar(t, "$")) {
		p.red(t.pos, what+"后面缺少内容")
	}
	if mode == modeMath && (isChar(t, "_") || isChar(t, "^")) {
		p.red(t.pos, what+"不能以脚标记号开头")
	}
	if t.kind == tokCtrl {
		switch t.text {
		case "begin", "left", "middle", "right":
			p.red(t.pos, "现有引擎不接受把 "+tokenShown(t)+" 直接当参数")
		default:
			if katexArgRejectSet[t.text] {
				p.red(t.pos, "现有引擎不接受不加花括号的 "+tokenShown(t)+" 参数")
			}
		}
	}
	save := *p
	p.setMode(mode)
	p.noCr++
	// 不加花括号的单记号参数必须在有界记号流里解析，禁止 \( 或固定宏越过参数边界继续消费外层记号。
	p.toks = []token{t, {kind: tokEOF, pos: t.pos}}
	p.i = 1
	var v texVal
	if t.kind == tokVerb {
		v = p.verb(t)
	} else if t.kind == tokChar && mode == modeText && isChar(t, "$") {
		v = p.nestedMath(t, "$")
	} else {
		v = p.parseSymbol(t)
	}
	if mode == modeText && v.code == "" {
		if f := p.textFlush(); f.text != "" {
			v.text += f.text
		}
		if v.text != "" {
			v.code = typstString(v.text)
		}
	}
	tag := p.tag
	rowNo := p.rowNo
	p.toks, p.i = save.toks, save.i+1
	p.noCr--
	p.restore(&save)
	p.tag, p.rowNo = tag, rowNo
	if v.skip != 0 {
		v = texVal{}
	}
	v.group = true
	return v, v.atom && v.sym != ""
}

// readItem 读一个参数，但不限制成一个记号：命令带着它自己的参数一起读。
// 内嵌 KaTeX只有 \sqrt、\mathchoice 的参数这样取。primitive 为 true 表示 \sqrt 这种取法：它连同什么都不排的
// 内部命令、\cr 一律不接受。
func (p *texParser) readItem(cmd token, what string, primitive bool) texVal {
	p.skipSpaces()
	for p.expandIfBraket() {
		p.skipSpaces()
	}
	t := p.peek()
	if t.kind == tokEOF || atEndToken(t) || isRowBreak(t) {
		p.red(cmd.pos, what+"没有写完")
	}
	if p.mode == modeMath && (isChar(t, "_") || isChar(t, "^")) {
		p.red(t.pos, what+"不能以脚标记号开头")
	}
	if isChar(t, "{") {
		p.next()
		v, _ := p.braceGroup("}")
		return v
	}
	if isCtrl(t, "cr") && !primitive && p.multiRow {
		p.fail(t.pos, "自研无法确定 \\cr 作为参数时现有引擎的排法")
	}
	if t.kind == tokCtrl && (primitive && (texInternal[t.text] || isCtrl(t, "cr")) || isBareRejected(t.text)) {
		p.red(t.pos, "现有引擎不接受把 "+tokenShown(t)+" 直接当参数")
	}
	v := p.parseGroup()
	if v.skip != 0 {
		p.fail(t.pos, "自研不支持把 "+tokenShown(t)+" 直接当参数")
	}
	v.group = true
	return v
}

// rawArg 读一个原样参数（颜色、长度，或者 \TextOrMath 的参数），返回它的原文。
func (p *texParser) rawArg(cmd token, what string) string {
	p.skipSpaces()
	t := p.peek()
	if t.kind == tokEOF {
		p.red(t.pos, what+"没有写完")
	}
	if isChar(t, "{") {
		p.next()
		return p.rawBody("}")
	}
	if atEndToken(t) {
		p.red(t.pos, what+"后面缺少内容")
	}
	p.next()
	return tokenRaw(t)
}

// optionalRaw 读可选参数 […] 的原文；没有则 ok=false。
func (p *texParser) optionalRaw(cmd token) (string, bool) {
	p.skipSpaces()
	if !p.peekIs("[") {
		return "", false
	}
	p.next()
	return p.rawBody("]"), true
}

// rawBody 把记号原文读到 stop 为止并吃掉它；花括号里的 stop 不算。
func (p *texParser) rawBody(stop string) string {
	var b strings.Builder
	depth := 0
	for {
		t := p.peek()
		if t.kind == tokEOF {
			p.red(t.pos, "参数没有用 "+stop+" 结束")
		}
		p.next()
		switch t.kind {
		case tokSpace:
			b.WriteString(tokenRaw(t))
		case tokCtrl:
			b.WriteString(tokenRaw(t))
			if len(t.text) > 0 && isTeXLetter(t.text[0]) {
				b.WriteByte(' ')
			}
		case tokVerb:
			sep := verbSep(t.text)
			if t.star {
				b.WriteString("\\verb*" + sep + t.text + sep)
			} else {
				b.WriteString("\\verb" + sep + t.text + sep)
			}
		default:
			if t.text == "{" {
				depth++
			} else if t.text == "}" {
				if depth == 0 {
					if stop != "}" {
						p.red(t.pos, "多出的「}」")
					}
					return b.String()
				}
				depth--
			} else if t.text == stop && depth == 0 {
				return b.String()
			}
			b.WriteString(t.text)
		}
	}
}

func verbSep(body string) string {
	for _, c := range []string{"|", "/", "~", "!", "@", "#", "$", "%", "^", "&", "+", "="} {
		if !strings.Contains(body, c) {
			return c
		}
	}
	for r := byte('!'); r <= '~'; r++ {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			continue
		}
		c := string(r)
		if !strings.Contains(body, c) {
			return c
		}
	}
	return "|"
}

// nestedMath 读文本模式里的 $…$ 或 \(…\)。
func (p *texParser) nestedMath(t token, closes string) texVal {
	save := *p
	p.mode, p.style, p.font = modeMath, styleText, ""
	p.run, p.nested, p.noCr = texTextRun{}, closes[0], 0
	v := p.parseExpr(false)
	p.skipSpaces()
	c := p.peek()
	closed := p.atNestedEnd(c)
	if closed {
		p.next()
	}
	tag := p.tag
	p.restore(&save)
	p.nested, p.tag = save.nested, tag
	if p.autoPos >= 0 && save.autoPos < 0 {
		p.fail(t.pos, "自带编号的环境只能单独成一条行间公式")
	}
	if !closed {
		p.red(t.pos, "这段公式没有结束")
	}
	if v.code == "" {
		return texVal{group: true}
	}
	return texVal{code: "$ " + v.code + " $", group: true}
}

// ---- 字符 ----

func (p *texParser) verb(t token) texVal {
	body := t.text
	if t.star {
		body = strings.ReplaceAll(body, " ", "\u2423")
	}
	call := `text(font: ("DejaVu Sans Mono",))[#` + typstString(body) + `]`
	if p.mode == modeText {
		return texVal{code: call, group: true}
	}
	return atomv("#" + call)
}

// controlSymbol 处理 \x（x 为单个字符）。
func (p *texParser) controlSymbol(t token) texVal {
	if t.text == " " {
		return p.emit(texCmd{kind: kCtrlSym, payload: t.text}, t)
	}
	defined := katexCtrlMathNames
	if p.mode == modeText {
		defined = katexCtrlTextNames
	}
	if len(t.text) != 1 || strings.IndexByte(defined, t.text[0]) < 0 {
		if p.mode == modeText && len(t.text) == 1 && strings.IndexByte(katexCtrlMathNames, t.text[0]) >= 0 {
			p.red(t.pos, "现有引擎不允许在文本里用 "+tokenShown(t))
		}
		p.red(t.pos, "现有引擎没有定义 "+tokenShown(t))
	}
	return p.emit(texCmd{kind: kCtrlSym, payload: t.text}, t)
}

// mathChar 处理数学模式下的单个原始字符。连着写的数字（带小数点）并成一个数。
func (p *texParser) mathChar(t token) texVal {
	ch := t.text
	if isDigit(ch) {
		for {
			n := p.peek()
			if isDigit(n.text) && n.kind == tokChar {
				ch += n.text
				p.next()
			} else if isChar(n, ".") && isDigit(p.toks[p.i+1].text) && p.toks[p.i+1].kind == tokChar {
				ch += "." + p.toks[p.i+1].text
				p.next()
				p.next()
			} else {
				break
			}
		}
	}
	return p.rawMath(t, ch)
}

func isDigit(s string) bool { return len(s) == 1 && s[0] >= '0' && s[0] <= '9' }

// leaf 是一个按内嵌 KaTeX排法给出的符号：套上当前数学字体和它的间距类别。
// 非关系类（cls != "rel"）的 ∣ (U+2223) / ∥ (U+2225) 统一映射为 | (U+007C) / ‖ (U+2016)，
// 避免 Typst 把 |、\vert、\lvert、\rvert、\|、\Vert、\lVert、\rVert 当成关系符并把上下标堆到正上方/正下方；
// 真正的关系符 \mid / \parallel（cls == "rel"）保留原字形与关系间距。
func (p *texParser) leaf(text, variant, cls string) texVal {
	origSym := text
	if cls != "rel" {
		switch text {
		case "∣":
			text = "|"
		case "∥":
			text = "‖"
		}
	}
	class := leafClass(text, variant)
	code := p.fontCode(class, symbolCode(text, variant))
	return texVal{code: withClass(code, text, cls, class), sym: origSym, cls: cls, atom: true}
}

// namedLeaf 同 leaf，并记下它在 TeX 源里的记号：\genfrac 的定界符参数只认单独一个记号。
func (p *texParser) namedLeaf(text, variant, cls, tok string) texVal {
	v := p.leaf(text, variant, cls)
	v.tok = tok
	return v
}

// 记号的类别，决定数学字体怎么套。
const (
	leafItalic  = 0 // 默认斜体的字母
	leafUpright = 1 // 正体的字母
	leafDigit   = 2
	leafOther   = 3
)

func leafClass(text, variant string) int {
	r, _ := utf8.DecodeRuneInString(text)
	if unicode.IsDigit(r) {
		return leafDigit
	}
	if !unicode.IsLetter(r) || utf8.RuneCountInString(text) > 1 {
		return leafOther
	}
	if variant == "normal" || variant != "" {
		return leafUpright
	}
	return leafItalic
}

func (p *texParser) fontCode(class int, code string) string {
	if p.font == "" {
		return code
	}
	f := texMathFonts[p.font]
	var wrap []string
	switch class {
	case leafItalic:
		wrap = f.italic
	case leafUpright:
		wrap = f.upright
	case leafDigit:
		wrap = f.digit
	default:
		if utf8.RuneCountInString(code) > 1 && !strings.HasPrefix(code, "upright(") {
			// 由几个字符拼成的记号套不了字体函数
			return code
		}
		wrap = f.other
	}
	for i := len(wrap) - 1; i >= 0; i-- {
		code = wrap[i] + "(" + code + ")"
	}
	return code
}

// textChar 处理文本模式下的单个字符，连同它前面的连字一起交出去。
func (p *texParser) textChar(t token) texVal {
	ch := t.text
	switch ch {
	case "-", "'", "`":
		if p.run.kind != 0 && p.run.kind != ch[0] {
			f := p.textFlush()
			p.run = texTextRun{kind: ch[0], n: 1}
			return texVal{text: f.text, hold: true}
		}
		p.run = texTextRun{kind: ch[0], n: p.run.n + 1}
		return texVal{hold: true}
	}
	if p.tcal && len(ch) == 1 && ch[0] >= 'A' && ch[0] <= 'Z' {
		f := p.textFlush()
		calCode := "$cal(" + ch + ")$"
		if f.text != "" {
			return texVal{code: typstString(f.text) + " + " + calCode, hold: true}
		}
		return texVal{code: calCode, hold: true}
	}
	ch = p.textMapped(t)
	f := p.textFlush()
	return texVal{text: f.text + ch, hold: true}
}

// textFlush 把攒着的连字字符按内嵌 KaTeX的规则并好：连字符三个一组是长横，两个一组是短横，
// 不足三个的照原样；两种引号两个一组并成双引号，多出的一个照原样。
func (p *texParser) textFlush() texVal {
	var b strings.Builder
	switch p.run.kind {
	case '-':
		for n := p.run.n; n > 0; {
			switch {
			case n >= 3:
				b.WriteString("—")
				n -= 3
			case n == 2:
				b.WriteString("–")
				n -= 2
			default:
				b.WriteString("-")
				n--
			}
		}
	case '\'':
		for ; p.run.n >= 2; p.run.n -= 2 {
			b.WriteString("”")
		}
		if p.run.n == 1 {
			b.WriteString("’")
		}
	case '`':
		for ; p.run.n >= 2; p.run.n -= 2 {
			b.WriteString("“")
		}
		if p.run.n == 1 {
			b.WriteString("‘")
		}
	}
	p.run = texTextRun{}
	return texVal{text: b.String()}
}

// textMapped 是文本模式下一个原始字符排出来的样子。
func (p *texParser) textMapped(t token) string {
	ch := t.text
	switch ch {
	case "#", "&", "^", "_":
		p.red(t.pos, "现有引擎不接受直接写在文本里的「"+ch+"」")
	case "~":
		return "\u00a0"
	}
	if hasCombining(ch) {
		// 字母带着重音：直接写这个字，由字体合成
		return ch
	}
	if c, ok := katexRawTextCharMap[ch]; ok {
		if c.italic {
			p.fail(t.pos, "自研暂不支持文本里的字符「"+ch+"」")
		}
		return c.text
	}
	if katexRawTextRejectedSet[ch] {
		p.red(t.pos, "现有引擎不接受在文本里直接写「"+ch+"」")
	}
	r, _ := utf8.DecodeRuneInString(ch)
	if r >= 0x1d400 && r <= 0x1d7ff && !isAssignedMathAlnum(r) {
		p.fail(t.pos, "自研暂不支持文本里的字符「"+ch+"」")
	}
	return ch
}

func hasCombining(s string) bool {
	for _, r := range s {
		if r >= 0x300 && r <= 0x36f {
			return true
		}
	}
	return false
}

// command 处理控制词。先定它在当前模式下有没有定义，再查手写表和生成表。
func (p *texParser) command(t token) texVal {
	name := t.text
	shown := tokenShown(t)
	if isRowBreak(t) {
		gap, hasGap := p.lineBreak(t)
		return p.breakValue(gap, hasGap)
	}
	if isCtrl(t, "cr") {
		// \cr 在可以有多行的环境里是换行的另一种写法（后面不能跟行距），别处内嵌 KaTeX没有定义它
		if !p.multiRow {
			p.red(t.pos, "现有引擎没有定义 "+shown)
		}
		if p.noCr > 0 {
			p.fail(t.pos, "自研无法确定 "+shown+" 在这里的排法")
		}
		return p.breakValue(0, false)
	}
	if isCtrl(t, "hline") || isCtrl(t, "hdashline") {
		// 环境每行开头的横线已经被读环境的代码吃掉，走到这里的都是内嵌 KaTeX报错的写法
		p.red(t.pos, "现有引擎只允许在环境里每行的开头用 "+shown)
	}
	if !isTeXLetter(name[0]) {
		return p.controlSymbol(t)
	}
	if c, known := texCommands[name]; known {
		if p.mode == modeText && !c.inText {
			if katexTextSet[name] {
				p.fail(t.pos, "自研暂不支持文本里的 "+shown)
			}
			p.red(t.pos, "现有引擎不允许在文本里用 "+shown)
		}
		return p.emit(c, t)
	}
	if p.mode == modeMath {
		if s, ok := katexSymbolMap[name]; ok {
			return p.opOrSymbol(t, s)
		}
	} else if txt, ok := katexTextSymbolMap[name]; ok {
		return texVal{text: p.textFlush().text + txt, hold: true}
	} else if txt, ok := texTextMore[name]; ok {
		return texVal{text: p.textFlush().text + txt, hold: true}
	}
	if name == "verb" {
		// 只有没写完整的 \verb 才会走到这里；内嵌 KaTeX对它一律报错
		p.red(t.pos, "现有引擎不接受这条写得不完整的 \\verb")
	}
	if p.mode == modeMath {
		if katexMathSet[name] {
			p.fail(t.pos, "自研暂不支持 "+shown)
		}
	} else {
		if katexTextSet[name] {
			p.fail(t.pos, "自研暂不支持文本里的 "+shown)
		}
		if katexMathSet[name] {
			p.red(t.pos, "现有引擎不允许在文本里用 "+shown)
		}
	}
	p.recordRed(t.pos, "现有引擎没有定义 "+shown)
	return atomv("")
}

// unauditedCommands 显式列出宏定义、展开控制、条件分支与特殊词法命令：
// 只要在生效求值上下文中出现，整条公式就超出已审计判红范围，必须归为 FormulaUnsupported。
var unauditedCommands = setOf([]string{
	"def", "gdef", "edef", "xdef", "let", "futurelet", "global", "long",
	"newcommand", "renewcommand", "providecommand",
	"noexpand", "expandafter",
	"@firstoftwo", "@secondoftwo", "@ifnextchar", "@ifstar",
	"message", "errmessage", "show",
	"char", "@char", "html@mathml",
})

func isAuditedControlWord(name string) bool {
	if unauditedCommands[name] {
		return false
	}
	if _, ok := texCommands[name]; ok {
		return true
	}
	if _, ok := katexSymbolMap[name]; ok {
		return true
	}
	if _, ok := katexTextSymbolMap[name]; ok {
		return true
	}
	if _, ok := texTextMore[name]; ok {
		return true
	}
	if _, ok := texInfixNames[name]; ok {
		return true
	}
	if texInternal[name] {
		return true
	}
	switch name {
	case "newline", "cr", "hline", "hdashline", "limits", "nolimits",
		"end", "right", "bgroup", "egroup", "begingroup", "endgroup", "verb":
		return true
	}
	return false
}

// auditScopeForRed 在返回 FormulaRed 前按上下文核对整条公式的记号流是否全部处于已审计语法范围内。
// 保留注释（词法已剥离）、\verb、URL/HTML/颜色/长度等原样参数、\TextOrMath 分支和数学/文本模式上下文。
func auditScopeForRed(toks []token) (int, string, bool) {
	return auditTokens(toks, modeMath)
}

func auditTokens(toks []token, startMode texMode) (int, string, bool) {
	const (
		pendNone = 0
		pendText = 1
		pendMath = 2
	)
	mode := startMode
	var braceStack []texMode
	var nestedStack []texMode
	pendingMode := pendNone

	skipWS := func(i int) int {
		for i < len(toks) && toks[i].kind == tokSpace {
			i++
		}
		return i
	}
	readRawArg := func(i int) ([]token, int) {
		i = skipWS(i)
		if i >= len(toks) || toks[i].kind == tokEOF {
			return nil, i
		}
		if isChar(toks[i], "{") {
			start := i + 1
			depth := 1
			i++
			for i < len(toks) && toks[i].kind != tokEOF {
				if isChar(toks[i], "{") {
					depth++
				} else if isChar(toks[i], "}") {
					depth--
					if depth == 0 {
						return toks[start:i], i + 1
					}
				}
				i++
			}
			return toks[start:i], i
		}
		return toks[i : i+1], i + 1
	}
	skipOptBracket := func(i int) int {
		i = skipWS(i)
		if i >= len(toks) || !isChar(toks[i], "[") {
			return i
		}
		depth := 0
		i++
		for i < len(toks) && toks[i].kind != tokEOF {
			if isChar(toks[i], "{") {
				depth++
			} else if isChar(toks[i], "}") {
				if depth > 0 {
					depth--
				}
			} else if isChar(toks[i], "]") && depth == 0 {
				return i + 1
			}
			i++
		}
		return i
	}

	for i := 0; i < len(toks); {
		t := toks[i]
		if t.kind == tokEOF {
			break
		}
		i++
		switch t.kind {
		case tokSpace, tokVerb:
			continue
		case tokChar:
			switch t.text {
			case "{":
				braceStack = append(braceStack, mode)
				switch pendingMode {
				case pendText:
					mode = modeText
				case pendMath:
					mode = modeMath
				}
				pendingMode = pendNone
			case "}":
				pendingMode = pendNone
				if len(braceStack) > 0 {
					mode = braceStack[len(braceStack)-1]
					braceStack = braceStack[:len(braceStack)-1]
				}
			case "$":
				pendingMode = pendNone
				if mode == modeText {
					nestedStack = append(nestedStack, modeText)
					mode = modeMath
				} else if len(nestedStack) > 0 {
					mode = nestedStack[len(nestedStack)-1]
					nestedStack = nestedStack[:len(nestedStack)-1]
				}
			default:
				pendingMode = pendNone
			}
		case tokCtrl:
			name := t.text
			effMode := mode
			switch pendingMode {
			case pendText:
				effMode = modeText
			case pendMath:
				effMode = modeMath
			}
			pendingMode = pendNone
			if len(name) == 0 || !isTeXLetter(name[0]) {
				if name == "(" && effMode == modeText {
					nestedStack = append(nestedStack, modeText)
					mode = modeMath
				} else if name == ")" && effMode == modeMath && len(nestedStack) > 0 {
					mode = nestedStack[len(nestedStack)-1]
					nestedStack = nestedStack[:len(nestedStack)-1]
				}
				continue
			}
			if name == "begin" {
				envArg, nextIdx := readRawArg(i)
				i = nextIdx
				var eb strings.Builder
				for _, et := range envArg {
					if et.kind == tokChar {
						eb.WriteString(et.text)
					}
				}
				envName := eb.String()
				if envName != "" {
					if _, inKatex := katexEnvArgs[envName]; inKatex {
						if _, supported := texEnvs[envName]; !supported && envName != "CD" {
							return t.pos, "公式包含自研暂不支持的环境 {" + envName + "}", false
						}
					}
				}
				continue
			}
			if unauditedCommands[name] {
				return t.pos, "公式包含未审计的宏或展开控制命令 \\" + name, false
			}
			if (katexMathSet[name] || katexTextSet[name]) && !isAuditedControlWord(name) {
				return t.pos, "公式包含自研未审计的命令 \\" + name, false
			}
			if spec := repair.TeXCmdSpec(name); len(spec) > 0 {
				branched := false
				for _, kind := range spec {
					switch kind {
					case repair.TeXArgOptStar:
						j := skipWS(i)
						if j < len(toks) && isChar(toks[j], "*") {
							i = j + 1
						}
					case repair.TeXArgOptRaw:
						i = skipOptBracket(i)
					case repair.TeXArgRaw, repair.TeXArgURL:
						// \hspace 参数在 KaTeX 中会展开进词法长度扫描，不按不透明原样参数跳过，确保内部的未审计命令能被检出。
						if name != "hspace" {
							_, i = readRawArg(i)
						}
					case repair.TeXArgText:
						pendingMode = pendText
					case repair.TeXArgMath:
						pendingMode = pendMath
					case repair.TeXArgBranch:
						arg1, next1 := readRawArg(i)
						arg2, next2 := readRawArg(next1)
						i = next2
						active := arg2
						if effMode == modeText {
							active = arg1
						}
						if pos, reason, ok := auditTokens(active, effMode); !ok {
							return pos, reason, false
						}
						branched = true
					}
					if branched {
						break
					}
				}
			} else if _, isTextFace := texTextFaces[name]; isTextFace {
				pendingMode = pendText
			}
		}
	}
	return 0, "", true
}

// breakValue 是一个换行（可选附带 \\[长度] 指定的额外垂直间距）。
func (p *texParser) breakValue(gap float64, hasGap bool) texVal {
	if p.mode == modeText {
		if hasGap && gap != 0 {
			return texVal{code: "linebreak() + v(" + emLength(gap) + ")", group: true}
		}
		return texVal{code: "linebreak()", group: true}
	}
	if hasGap && gap != 0 {
		return atomv("#linebreak() #v(" + emLength(gap) + ")")
	}
	return atomv("#linebreak()")
}

// opOrSymbol 发一个生成表里的符号：函数名、大运算符记下排上下标的方式。
func (p *texParser) opOrSymbol(t token, s katexSymbol) texVal {
	if !s.op && !s.ctrl {
		return p.namedLeaf(s.text, s.variant, s.class, s.name)
	}
	op := texOp{limits: s.limits, ctrl: s.ctrl, sticky: s.sticky, always: s.always}
	if s.op {
		op.code = "op(" + typstString(s.text) + ")"
	} else if utf8.RuneCountInString(s.text) == 1 {
		op.code = typstAtom(s.text)
	} else {
		op.code = "op(" + typstString(s.text) + ")"
	}
	return texVal{code: op.code, atom: true, op: &op}
}

// parseSymbol 读已经取出的一个记号：控制序列或者单个字符。
func (p *texParser) parseSymbol(t token) texVal {
	switch t.kind {
	case tokCtrl:
		return p.command(t)
	case tokVerb:
		return p.verb(t)
	}
	if p.mode == modeText {
		return p.textChar(t)
	}
	return p.mathChar(t)
}
