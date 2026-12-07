package typstconv

// braketMacro 定义 KaTeX 0.16.22 中 8 个狄拉克/集合固定宏（\bra、\ket、\braket、
// \Bra、\Ket、\Braket、\set、\Set）的受控展开规则，严格复现内嵌 KaTeX 的
// \bra@ket / \bra@set 行为，不引入任意 TeX 宏引擎。
type braketMacro struct {
	onlyOnce  bool
	hasRule   bool
	wrapInner bool // \bra/\ket/\braket 外层包 \mathinner{...} 且参数再套一层 {...}
	left      string
	single    string
	double    string
	right     string
}

var texBraketMacros = map[string]braketMacro{
	"bra":    {wrapInner: true, left: `\langle`, right: `|`},
	"ket":    {wrapInner: true, left: `|`, right: `\rangle`},
	"braket": {wrapInner: true, left: `\langle`, right: `\rangle`},
	"Bra":    {left: `\left\langle`, right: `\right|`},
	"Ket":    {left: `\left|`, right: `\right\rangle`},
	"Braket": {
		hasRule: true, onlyOnce: false,
		left:   `\left\langle`,
		single: `\,\middle\vert\,`,
		double: `\,\middle\vert\,`,
		right:  `\right\rangle`,
	},
	"Set": {
		hasRule: true, onlyOnce: true,
		left:   `\left\{\:`,
		single: `\;\middle\vert\;`,
		double: `\;\middle\Vert\;`,
		right:  `\:\right\}`,
	},
	"set": {
		hasRule: true, onlyOnce: true,
		left:   `\{\,`,
		single: `\mid`,
		double: "",
		right:  `\,\}`,
	},
}

const (
	maxBraketExpandDepth = 64
	maxBraketTokens      = 16384
)

type braketRule struct {
	onlyOnce bool
	active   bool
	single   []token
	double   []token
}

func lexStaticTokens(src string, pos int) []token {
	if src == "" {
		return nil
	}
	toks, _ := lexTeX(src)
	if n := len(toks); n > 0 && toks[n-1].kind == tokEOF {
		toks = toks[:n-1]
	}
	for i := range toks {
		toks[i].pos = pos
	}
	return toks
}

// consumeMacroArg 从主记号流读取一个 TeX 宏参数（跳过前导空白后读花括号组或单个记号）。
func (p *texParser) consumeMacroArg(cmd token) []token {
	p.skipSpaces()
	t := p.peek()
	if t.kind == tokEOF {
		p.red(t.pos, tokenShown(cmd)+" 缺少参数")
	}
	if isChar(t, "}") {
		p.red(t.pos, tokenShown(cmd)+" 后面多出了「}」")
	}
	if isChar(t, "{") {
		p.next()
		start := p.i
		depth := 1
		for {
			cur := p.peek()
			if cur.kind == tokEOF {
				p.red(cur.pos, tokenShown(cmd)+" 的参数没有用 } 结束")
			}
			if isChar(cur, "{") {
				depth++
			} else if isChar(cur, "}") {
				depth--
				if depth == 0 {
					arg := append([]token(nil), p.toks[start:p.i]...)
					p.next()
					return arg
				}
			}
			p.next()
		}
	}
	p.next()
	return []token{t}
}

// consumeMacroArgFromSlice 从局部记号切片 toks[i:] 读取一个宏参数，返回参数切片和新的下标。
func (p *texParser) consumeMacroArgFromSlice(toks []token, i int, cmd token) ([]token, int) {
	for i < len(toks) && toks[i].kind == tokSpace {
		i++
	}
	if i >= len(toks) || toks[i].kind == tokEOF {
		p.red(cmd.pos, tokenShown(cmd)+" 缺少参数")
	}
	if isChar(toks[i], "}") {
		p.red(toks[i].pos, tokenShown(cmd)+" 后面多出了「}」")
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
		p.red(cmd.pos, tokenShown(cmd)+" 的参数没有用 } 结束")
	}
	return toks[i : i+1], i + 1
}

// expandBraketCall 展开单次狄拉克/集合宏调用。outer 为外层仍在生效的竖线替换规则。
func (p *texParser) expandBraketCall(cmd token, m braketMacro, arg []token, outer *braketRule, depth int) []token {
	if depth > maxBraketExpandDepth {
		p.fail(cmd.pos, tokenShown(cmd)+" 嵌套层数过深")
	}
	var out []token
	if m.wrapInner {
		out = append(out, token{kind: tokCtrl, text: "mathinner", pos: cmd.pos})
		out = append(out, token{kind: tokChar, text: "{", pos: cmd.pos})
		out = append(out, lexStaticTokens(m.left, cmd.pos)...)
		out = append(out, token{kind: tokChar, text: "{", pos: cmd.pos})
		out = append(out, p.expandBraketTokens(arg, outer, depth+1)...)
		out = append(out, token{kind: tokChar, text: "}", pos: cmd.pos})
		out = append(out, lexStaticTokens(m.right, cmd.pos)...)
		out = append(out, token{kind: tokChar, text: "}", pos: cmd.pos})
		return out
	}
	rule := outer
	if m.hasRule {
		rule = &braketRule{
			onlyOnce: m.onlyOnce,
			active:   true,
			single:   lexStaticTokens(m.single, cmd.pos),
			double:   lexStaticTokens(m.double, cmd.pos),
		}
	}
	out = append(out, lexStaticTokens(m.left, cmd.pos)...)
	out = append(out, p.expandBraketTokens(arg, rule, depth+1)...)
	out = append(out, lexStaticTokens(m.right, cmd.pos)...)
	return out
}

// expandBraketTokens 复现宏展开阶段的 expandTokens：按出现顺序替换 |、|| 与 \|
// （包括嵌套花括号与 \text 内部），同时遇到内层固定宏时按局部作用域递归展开。
func (p *texParser) expandBraketTokens(toks []token, rule *braketRule, depth int) []token {
	if depth > maxBraketExpandDepth {
		pos := 0
		if len(toks) > 0 {
			pos = toks[0].pos
		}
		p.fail(pos, "狄拉克/集合宏嵌套层数过深")
	}
	out := make([]token, 0, len(toks))
	for i := 0; i < len(toks); {
		t := toks[i]
		if t.kind == tokEOF {
			break
		}
		if t.kind == tokVerb {
			// 在 \bra@ket / \bra@set 的宏展开阶段上下文（\Braket、\Set、\set 及其内部调用）
			// 会拒绝 \verb；普通 \bra/\ket/\braket/\Bra/\Ket 顶层（rule == nil）则允许 \verb。
			if rule != nil {
				p.red(t.pos, "现有引擎不接受在狄拉克/集合分隔符展开中使用 \\verb")
			}
			out = append(out, t)
			i++
			continue
		}
		if t.kind == tokCtrl {
			if inner, ok := texBraketMacros[t.text]; ok {
				arg, nextIdx := p.consumeMacroArgFromSlice(toks, i+1, t)
				out = append(out, p.expandBraketCall(t, inner, arg, rule, depth+1)...)
				i = nextIdx
				continue
			}
			if rule != nil && rule.active && t.text == "|" && len(rule.double) > 0 {
				out = append(out, rule.double...)
				if rule.onlyOnce {
					rule.active = false
				}
				i++
				continue
			}
			out = append(out, t)
			i++
			continue
		}
		if rule != nil && rule.active && isChar(t, "|") {
			if len(rule.double) > 0 && i+1 < len(toks) && isChar(toks[i+1], "|") {
				out = append(out, rule.double...)
				i += 2
			} else {
				out = append(out, rule.single...)
				i++
			}
			if rule.onlyOnce {
				rule.active = false
			}
			continue
		}
		out = append(out, t)
		i++
	}
	return out
}

// expandIfBraket 在当前位置命中 8 个狄拉克/集合固定宏且当前模式允许时，
// 按 TeX 宏展开语义把展开后的记号直接接回主记号流（分配新切片，不改动 Formula 保留给
// auditScopeForRed 的原始切片），不人为增加外层分组或 atom 包装。
func (p *texParser) expandIfBraket() bool {
	t := p.peek()
	if t.kind != tokCtrl {
		return false
	}
	m, ok := texBraketMacros[t.text]
	if !ok {
		return false
	}
	if p.mode == modeText && !texCommands[t.text].inText {
		return false
	}
	cmdStart := p.i
	p.next()
	arg := p.consumeMacroArg(t)
	expanded := p.expandBraketCall(t, m, arg, nil, 1)
	p.spliceBraketTokens(t, cmdStart, expanded)
	return true
}

func (p *texParser) spliceBraketTokens(cmd token, cmdStart int, expanded []token) {
	tail := p.toks[p.i:]
	total := cmdStart + len(expanded) + len(tail)
	if total > maxBraketTokens {
		p.fail(cmd.pos, tokenShown(cmd)+" 展开后的记号数量过多")
	}
	next := make([]token, 0, total)
	next = append(next, p.toks[:cmdStart]...)
	next = append(next, expanded...)
	next = append(next, tail...)
	p.toks = next
	p.i = cmdStart
}

// emitBraket 仅在绕过 expandIfBraket 直接调用 command(t) 时触发（例如 readArg 的单记号有界流，
// 此时 consumeMacroArg 会因遇到 tokEOF 按 KaTeX 语义判红）。
func (p *texParser) emitBraket(t token) texVal {
	m := texBraketMacros[t.text]
	cmdStart := p.i - 1
	if cmdStart < 0 {
		cmdStart = 0
	}
	arg := p.consumeMacroArg(t)
	expanded := p.expandBraketCall(t, m, arg, nil, 1)
	p.spliceBraketTokens(t, cmdStart, expanded)
	return p.parseGroup()
}
