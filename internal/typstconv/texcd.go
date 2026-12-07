package typstconv

import "strings"

// emitCD 解析 KaTeX 0.16.22 的交换图环境 \begin{CD} ... \end{CD}（仅限行间公式），
// 输出隔离的 Typst #grid（不触发正文 Markdown 表格的 #show table.cell 规则）。
func (p *texParser) emitCD(at token) texVal {
	if !p.display {
		p.red(at.pos, "{CD} 只能用在行间公式里")
	}
	p.env++
	defer func() { p.env-- }()

	var rawRows [][]cdAtom
	for {
		rowAtoms, stop := p.readCDRowAtoms(at)
		rawRows = append(rawRows, rowAtoms)
		if isCtrl(stop, "end") {
			if len(rawRows) > 0 && len(rawRows[len(rawRows)-1]) == 0 {
				rawRows = rawRows[:len(rawRows)-1]
			}
			break
		}
		// \\、\newline、\cr、& 均在 CD 中直接结束当前行，且 CD 内的 \\ 不消费后续 [长度]。
		p.next()
	}

	p.next() // 消费 \end
	if end := p.envName(at, "\\end"); end != "CD" {
		p.red(at.pos, "\\begin{CD} 与 \\end{"+end+"} 不配对")
	}

	if len(rawRows) == 0 {
		return texVal{code: "#h(0pt)", atom: true, group: true, node: true}
	}

	gridRows := make([][]string, 0, len(rawRows))
	maxCols := 0
	for rIdx, ra := range rawRows {
		cells := p.groupCDRowCells(ra, rIdx%2 == 1, at.pos)
		if len(cells) > maxCols {
			maxCols = len(cells)
		}
		gridRows = append(gridRows, cells)
	}
	if maxCols == 0 {
		return texVal{code: "#h(0pt)", atom: true, group: true, node: true}
	}

	colTracks := make([]string, maxCols)
	for i := range colTracks {
		colTracks[i] = "auto"
	}
	var items []string
	for _, row := range gridRows {
		for j := 0; j < maxCols; j++ {
			code := "#h(0pt)"
			if j < len(row) && row[j] != "" {
				code = row[j]
			}
			items = append(items, "$ display("+code+") $")
		}
	}

	var b strings.Builder
	b.WriteString("#context { let _fs = text.size; show math.equation: set text(size: _fs); box(baseline: 50% - 0.25 * text.size, grid(")
	b.WriteString("columns: (" + strings.Join(colTracks, ", ") + ",), ")
	b.WriteString("column-gutter: 0.5em, row-gutter: 0.25em, align: center + horizon, ")
	b.WriteString(strings.Join(items, ", "))
	b.WriteString(")) }")
	return texVal{code: b.String(), atom: true, group: true, node: true}
}

type cdAtom struct {
	item texItem
	raw  string // 仅当该顶层原子为未带上下标/撇号的裸单字符时非空（用于匹配 @ 与 <>AV=|.）
	pos  int
	toks []token
}

func cdHasScriptToken(toks []token) bool {
	for _, tk := range toks {
		if scriptStart(tk) || (tk.kind == tokChar && katexScriptCharMap[tk.text].char != "") {
			return true
		}
	}
	return false
}

// readCDRowAtoms 复用主解析器的 parseAtom 读取 CD 的一整行语法原子，
// 与 KaTeX 的 parseCD 一致：\text>、x^>、\sqrt>、\bgroup...\egroup 与 \left(A\\B\right)
// 都会先作为完整语法对象消费完毕，绝不会被内部的 >、@ 或 \\ 误截断。
func (p *texParser) readCDRowAtoms(at token) ([]cdAtom, token) {
	save := *p
	p.groups++
	p.multiRow = true
	p.noCr = 0
	p.setMode(modeMath)
	p.style = styleDisplay
	defer func() {
		p.groups = save.groups
		p.multiRow = save.multiRow
		p.noCr = save.noCr
		p.restore(&save)
	}()

	var atoms []cdAtom
	for {
		p.skipSpaces()
		if p.expandIfBraket() {
			continue
		}
		t := p.peek()
		if t.kind == tokEOF {
			p.red(t.pos, "\\begin{CD} 缺少配对的 \\end{CD}")
		}
		if isCtrl(t, "end") || isRowBreak(t) || isCtrl(t, "cr") || isChar(t, "&") {
			return atoms, t
		}
		if isChar(t, "}") {
			p.red(t.pos, "{CD} 中多出了「}」")
		}
		if isCtrl(t, "right") || isCtrl(t, "endgroup") || isCtrl(t, "egroup") {
			p.red(t.pos, "{CD} 中多出了 "+tokenShown(t))
		}
		tokStart := p.i
		v := p.parseAtom()
		tokEnd := p.i
		if v.skip == 1 {
			continue
		}
		span := append([]token(nil), p.toks[tokStart:tokEnd]...)
		if v.skip == 2 {
			atoms = append(atoms, cdAtom{item: texItem{sw: v.sw}, pos: t.pos, toks: span})
			continue
		}
		raw := ""
		if t.kind == tokChar && len(t.text) == 1 && !v.group && v.tok == t.text && !cdHasScriptToken(p.toks[tokStart+1:tokEnd]) {
			raw = t.text
		}
		atoms = append(atoms, cdAtom{item: texItem{val: v}, raw: raw, pos: t.pos, toks: span})
	}
}

// groupCDRowCells 按 KaTeX CD 规则把一行已解析的顶层原子拆分为交替的对象格与 @ 箭头格。
// 偶数行（对象行）为 [obj0, arrow0, obj1, ...]；奇数行（竖箭头行）丢弃首个 @ 之前的前导格。
func (p *texParser) groupCDRowCells(atoms []cdAtom, oddRow bool, fallbackPos int) []string {
	var cells []string
	var obj []texItem

	flushObj := func() {
		cells = append(cells, joinMath(obj).code)
		obj = nil
	}

	for i := 0; i < len(atoms); {
		a := atoms[i]
		if a.raw == "@" {
			flushObj()
			i++
			if i >= len(atoms) {
				p.red(a.pos, "{CD} 中 @ 后面缺少箭头类型（<>AV=|.）")
			}
			kindAtom := atoms[i]
			if kindAtom.raw == "" || !strings.Contains("<>AV=|.", kindAtom.raw) {
				p.red(kindAtom.pos, "{CD} 中 @ 后面只能是 <、>、A、V、=、| 或 .")
			}
			arrowCh := kindAtom.raw
			i++
			var labels [2][]token
			if strings.Contains("<>AV", arrowCh) {
				for li := 0; li < 2; li++ {
					closed := false
					for i < len(atoms) {
						la := atoms[i]
						if la.raw == arrowCh {
							i++
							closed = true
							break
						}
						if la.raw == "@" {
							p.red(la.pos, "{CD} 箭头缺少结束字符 "+arrowCh)
						}
						labels[li] = append(labels[li], la.toks...)
						i++
					}
					if !closed {
						p.red(kindAtom.pos, "{CD} 箭头缺少结束字符 "+arrowCh)
					}
				}
			}
			l0 := p.reparseCDLabel(labels[0], kindAtom.pos)
			l1 := p.reparseCDLabel(labels[1], kindAtom.pos)
			cells = append(cells, cdArrowCode(arrowCh, l0, l1))
			continue
		}
		obj = append(obj, a.item)
		i++
	}

	if oddRow {
		if len(cells) > 0 {
			cells = cells[1:]
		}
	} else {
		flushObj()
	}
	return cells
}

func (p *texParser) reparseCDLabel(toks []token, fallbackPos int) string {
	if len(toks) == 0 {
		return ""
	}
	buf := make([]token, len(toks)+1)
	copy(buf, toks)
	buf[len(toks)] = token{kind: tokEOF, pos: fallbackPos}

	save := *p
	p.toks, p.i = buf, 0
	p.groups++
	p.multiRow = true
	p.noCr = 0
	p.tag = texTagState{}
	p.setMode(modeMath)
	p.style = styleScript
	v := p.parseExpr(false)
	p.skipSpaces()
	closed := p.peek().kind == tokEOF
	*p = save
	if !closed {
		p.red(fallbackPos, "{CD} 单元格内的括号或记号不配对")
	}
	return v.code
}

func cdArrowCode(kind, l0, l1 string) string {
	switch kind {
	case ">":
		return arrowCode(texArrowSpec{sym: "math.arrow.r", minEm: 3.0}, l0, l1, styleDisplay)
	case "<":
		return arrowCode(texArrowSpec{sym: "math.arrow.l", minEm: 3.0}, l0, l1, styleDisplay)
	case "=":
		return arrowCode(texArrowSpec{sym: "$=$", minEm: 3.0}, "", "", styleDisplay)
	case "|":
		return `#context { let _fs = text.size; show math.equation: set text(size: _fs); $ #math.stretch($‖$, size: 1.9 * text.size) $ }`
	case "V":
		return cdVertArrowCode("math.arrow.b", l0, l1)
	case "A":
		return cdVertArrowCode("math.arrow.t", l0, l1)
	default: // "."
		return "#h(0pt)"
	}
}

// cdVertArrowCode 居中绘制竖直 CD 箭头，左右对称留出标签宽度以防箭杆偏离对象列中心或被裁剪。
func cdVertArrowCode(sym, leftLbl, rightLbl string) string {
	if leftLbl == "" && rightLbl == "" {
		return `#context { let _fs = text.size; show math.equation: set text(size: _fs); $ #math.stretch(` + sym + `, size: 1.9 * text.size) $ }`
	}
	var b strings.Builder
	b.WriteString("#context { let _fs = text.size; show math.equation: set text(size: _fs); ")
	b.WriteString("let shaft = $ #math.stretch(" + sym + ", size: 1.9 * text.size) $; ")
	if leftLbl != "" {
		b.WriteString("let ll = $ " + styleScript.wrap(leftLbl) + " $; let wl = measure(ll).width; ")
	} else {
		b.WriteString("let ll = none; let wl = 0pt; ")
	}
	if rightLbl != "" {
		b.WriteString("let rl = $ " + styleScript.wrap(rightLbl) + " $; let wr = measure(rl).width; ")
	} else {
		b.WriteString("let rl = none; let wr = 0pt; ")
	}
	b.WriteString("let side = calc.max(wl, wr) + 0.22 * text.size; ")
	b.WriteString("grid(columns: (side, auto, side), align: (right + horizon, center + horizon, left + horizon), ")
	b.WriteString("if ll == none { [] } else { pad(right: 0.22 * text.size, ll) }, ")
	b.WriteString("shaft, ")
	b.WriteString("if rl == none { [] } else { pad(left: 0.22 * text.size, rl) }) }")
	return b.String()
}
