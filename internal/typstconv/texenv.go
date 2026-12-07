package typstconv

import (
	"strconv"
	"strings"
)

// texEnvSpec 是一种环境的排法。
// style 是格子里的内容按哪种样式排：内嵌 KaTeX给每个格子套一层固定的样式，与外面是行间还是行内无关
// （matrix 一律按行内样式，aligned 一律按行间样式）。
// above、below 是每一行至少高出、低于基线多少 em：内嵌 KaTeX在每行前后留出这些，Typst 里用一个
// 看不见的盒子垫在格子里做到（见 envStrut）。
type texEnvSpec struct {
	kind     int
	style    texStyle
	display  bool   // 只能用在行间公式里
	rows     bool   // 自带编号的一族：逐行记下 \tag、\nonumber
	number   bool   // 不带星号时自动编号
	keepRow  bool   // 末尾只剩一个空格子的行也留着
	single   bool   // 只有一行：换行命令在格子里换行，不分行
	strict   bool   // 格子数到了上限再多写 & 就报错
	maxCols  int    // 一行最多几个格子；0 不限
	pairArg  bool   // 带一个「几对」的参数（alignat 一族）
	colArg   bool   // 带列格式参数（array、subarray）
	alignArg bool   // 带可选的列对齐参数（带星号的 matrix）
	oneCol   bool   // 只能有一列（subarray）
	pairGap  bool   // 每对之间留 1em（align 一族）
	pad      bool   // 两侧各留 0.5em（array）
	left     string // 左定界符的 Typst 写法；空表示没有
	right    string // 右定界符的 Typst 写法；空表示没有
	gap      float64
	above    float64
	below    float64
}

// 环境的几类排法，决定每列怎样对齐、列与列之间留多少。
const (
	envMatrix = iota // 全部居中（带星号时按给定的对齐），列间距一律是 gap
	envArray         // 按列格式对齐，可以带竖线
	envCases         // 全部靠左；第一、二列之间 1em，再往后的列之间 0.5em
	envAlign         // 右、左交替成对；pairGap 时每对之间 1em
	envGather        // 一列，居中
)

var texEnvs = map[string]texEnvSpec{}

func init() {
	matrix := func(left, right string, star bool) texEnvSpec {
		return texEnvSpec{kind: envMatrix, style: styleText, left: left, right: right, alignArg: star, gap: 1, above: 0.84, below: 0.36}
	}
	for name, d := range map[string][2]string{
		"matrix": {"", ""}, "pmatrix": {`\(`, `\)`}, "bmatrix": {`\[`, `\]`},
		"Bmatrix": {`\{`, `\}`}, "vmatrix": {`\|`, `\|`}, "Vmatrix": {`\‖`, `\‖`},
	} {
		texEnvs[name] = matrix(d[0], d[1], false)
		texEnvs[name+"*"] = matrix(d[0], d[1], true)
	}
	texEnvs["smallmatrix"] = texEnvSpec{kind: envMatrix, style: styleScript, gap: 0.38892, above: 0.42, below: 0.18}
	cases := func(style texStyle, left, right string) texEnvSpec {
		return texEnvSpec{kind: envCases, style: style, left: left, right: right, above: 1.008, below: 0.432}
	}
	texEnvs["cases"] = cases(styleText, `\{`, "")
	texEnvs["rcases"] = cases(styleText, "", `\}`)
	texEnvs["dcases"] = cases(styleDisplay, `\{`, "")
	texEnvs["drcases"] = cases(styleDisplay, "", `\}`)
	array := func(style texStyle) texEnvSpec {
		return texEnvSpec{kind: envArray, style: style, colArg: true, pad: true, gap: 1, above: 0.84, below: 0.36}
	}
	texEnvs["array"] = array(styleText)
	texEnvs["darray"] = array(styleDisplay)
	texEnvs["subarray"] = texEnvSpec{kind: envGather, style: styleScript, colArg: true, oneCol: true, above: 0.42, below: 0.18}
	align := func(display, pairArg, rows, number bool) texEnvSpec {
		return texEnvSpec{kind: envAlign, style: styleDisplay, display: display, rows: rows, number: number,
			keepRow: true, pairArg: pairArg, above: 0.84, below: 0.66}
	}
	texEnvs["align"] = align(true, false, true, true)
	texEnvs["align*"] = align(true, false, true, false)
	texEnvs["aligned"] = align(false, false, false, false)
	texEnvs["split"] = texEnvSpec{kind: envAlign, style: styleDisplay, display: true, keepRow: true, strict: true,
		maxCols: 2, above: 0.84, below: 0.66}
	texEnvs["alignat"] = align(true, true, true, true)
	texEnvs["alignat*"] = align(true, true, true, false)
	texEnvs["alignedat"] = align(false, true, false, false)
	gather := func(display, rows, number bool) texEnvSpec {
		return texEnvSpec{kind: envGather, style: styleDisplay, display: display, rows: rows, number: number,
			keepRow: true, above: 0.84, below: 0.66}
	}
	texEnvs["gathered"] = gather(false, false, false)
	texEnvs["gather"] = gather(true, true, true)
	texEnvs["gather*"] = gather(true, true, false)
	equation := func(number bool) texEnvSpec {
		return texEnvSpec{kind: envGather, style: styleDisplay, display: true, rows: true, number: number,
			keepRow: true, single: true, strict: true, maxCols: 1, above: 0.84, below: 0.36}
	}
	texEnvs["equation"] = equation(true)
	texEnvs["equation*"] = equation(false)
}

// texEnvCell 是环境里的一个格子。
type texEnvCell struct {
	code string // 内容的 Typst 数学写法
	node bool   // 排出来至少有一个节点（空格子、只写了 \relax 的格子没有）
}

// texEnvRow 是环境里的一行。
type texEnvRow struct {
	cells    []texEnvCell
	tag      texTagState // 这一行 \tag 的内容
	numbered bool        // 这一行要自动编号
	gap      float64     // 这一行末尾 \\[长度] 指定的额外行距（em）
}

// texColumn 是列格式里的一个记号：l、c、r、|，或者什么都不是。
type texColumn struct {
	spec string
	pos  int
}

// environment 处理 \begin{…} … \end{…}。
func (p *texParser) environment(at token) texVal {
	name := p.envName(at, "\\begin")
	if name == "CD" {
		return p.emitCD(at)
	}
	e, known := texEnvs[name]
	if !known {
		if _, ok := katexEnvArgs[name]; ok {
			p.fail(at.pos, "自研暂不支持 {"+name+"} 环境")
		}
		p.red(at.pos, "现有引擎没有 {"+name+"} 环境")
	}
	if e.display && !p.display {
		p.red(at.pos, "{"+name+"} 只能用在行间公式里")
	}
	if e.rows {
		if p.autoPos >= 0 || p.env > 0 || p.groups > 0 || p.left > 0 {
			p.fail(at.pos, "自带编号的环境只能单独占据整条顶层行间公式，不能嵌套或重复出现")
		}
	}
	var cols []texColumn
	align, pairs := "c", 0.0
	switch {
	case e.alignArg:
		align = p.envAlignArg(name)
	case e.pairArg:
		pairs = p.envPairs(name)
	case e.colArg:
		cols = p.envColumns(name, e.oneCol)
	}
	e.pairGap = e.pairGap || (e.kind == envAlign && pairs == 0)
	rows, hlines := p.envRows(at, e, name, true)
	p.next()
	if end := p.envName(at, "\\end"); end != name {
		p.red(at.pos, "\\begin{"+name+"} 与 \\end{"+end+"} 不配对")
	}
	p.envCheck(at, name, e, cols, pairs, rows, hlines)
	if e.rows {
		p.autoEnd = p.i
	}
	return texVal{code: envCode(e, cols, align, rows, hlines), atom: true, group: true, node: true}
}

// envCheck 是内嵌 KaTeX把整个环境读完之后才做的几项检查。
func (p *texParser) envCheck(at token, name string, e texEnvSpec, cols []texColumn, pairs float64, rows []texEnvRow, hlines [][]bool) {
	if e.oneCol && len(rows) > 0 && len(rows[0].cells) > 1 {
		p.red(at.pos, "{"+name+"} 只能有一列")
	}
	if pairs > 0 {
		for _, r := range rows {
			if float64(len(r.cells))/2 > pairs {
				p.red(at.pos, "{"+name+"} 只安排了 "+strings.TrimSuffix(strconv.FormatFloat(pairs, 'f', -1, 64), ".0")+" 对，有一行却超出了")
			}
		}
	}
	if e.rows {
		p.autoPairGap = e.pairGap
		for _, r := range rows {
			cells := make([]string, len(r.cells))
			for i, c := range r.cells {
				cells[i] = c.code
			}
			p.autoRows = append(p.autoRows, FormulaRow{Cells: cells, Tag: r.tag.code, Star: r.tag.starred, Number: r.numbered, Gap: r.gap})
		}
		p.autoHlines = hlines
	}
}

// envName 读 \begin、\end 后面的环境名：花括号里的字母和星号（其中的 \relax 一类不算），或者单个记号。
// 内嵌 KaTeX只认这样的名字；其余写法要么报错，要么找不到环境。
func (p *texParser) envName(at token, what string) string {
	p.skipSpaces()
	if t := p.peek(); t.kind == tokEOF {
		p.red(t.pos, what+" 后面没有写环境名")
	} else if !isChar(t, "{") {
		p.next()
		p.red(at.pos, "现有引擎没有以 "+tokenShown(t)+" 开头的环境")
	}
	p.next()
	var name strings.Builder
	for {
		t := p.peek()
		switch {
		case t.kind == tokEOF:
			p.red(t.pos, what+" 的环境名没有用 } 结束")
		case isChar(t, "}"):
			p.next()
			return name.String()
		case t.kind == tokCtrl && texInternal[t.text]:
			p.next()
		case t.kind == tokChar && isEnvNameChar(t.text):
			name.WriteString(t.text)
			p.next()
		default:
			p.red(t.pos, "现有引擎不接受环境名里的 "+tokenShown(t))
		}
	}
}

func isEnvNameChar(s string) bool {
	return len(s) == 1 && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z' || s[0] == '*')
}

// envAlignArg 读带星号的 matrix 的可选参数 [l]、[c]、[r]；没有时居中。
func (p *texParser) envAlignArg(name string) string {
	p.skipSpaces()
	if !p.peekIs("[") {
		return "c"
	}
	p.next()
	p.skipSpaces()
	t := p.next()
	if t.kind != tokChar || !strings.Contains("lcr", t.text) {
		p.red(t.pos, "现有引擎要求 {"+name+"} 的可选参数是 l、c 或者 r")
	}
	p.skipSpaces()
	if t := p.peek(); !isChar(t, "]") {
		p.red(t.pos, "现有引擎要求 {"+name+"} 的可选参数用 ] 结束")
	}
	p.next()
	return t.text
}

// envPairs 读 alignat 一族的「几对」参数。花括号里只能有数字和小数点（空白、\relax 一类不算），
// 不加花括号时只有一个记号。结果是 0（包括空参数、只有一个点）表示不限。
func (p *texParser) envPairs(name string) float64 {
	p.skipSpaces()
	t := p.peek()
	if t.kind == tokEOF {
		p.red(t.pos, "{"+name+"} 后面没有写「几对」")
	}
	if !isChar(t, "{") {
		p.next()
		switch {
		case t.kind == tokChar && isDigit(t.text):
			return float64(t.text[0] - '0')
		case t.kind == tokChar && t.text == ".":
			return 0
		case t.kind == tokCtrl && texInternal[t.text]:
			return 0
		case t.kind == tokCtrl && katexMathSet[t.text]:
			p.fail(t.pos, "自研无法确定 "+tokenShown(t)+" 作为 {"+name+"} 的参数时现有引擎怎样处理")
		}
		p.red(t.pos, "现有引擎要求 {"+name+"} 的参数是数字")
	}
	p.next()
	text := ""
	for {
		t := p.peek()
		switch {
		case t.kind == tokEOF:
			p.red(t.pos, "{"+name+"} 的参数没有用 } 结束")
		case isChar(t, "}"):
			p.next()
			n, err := strconv.ParseFloat(text, 64)
			if err != nil || n < 0 {
				return 0
			}
			return n
		case t.kind == tokSpace, t.kind == tokCtrl && texInternal[t.text]:
			p.next()
		case t.kind == tokChar && (isDigit(t.text) || t.text == "."):
			text += t.text
			p.next()
		default:
			p.red(t.pos, "现有引擎不接受 {"+name+"} 的参数里的 "+tokenShown(t))
		}
	}
}

// envColumns 读 array、subarray 的列格式。
func (p *texParser) envColumns(name string, oneCol bool) []texColumn {
	p.skipSpaces()
	t := p.peek()
	if t.kind == tokEOF {
		p.red(t.pos, "{"+name+"} 后面没有写列格式")
	}
	if !isChar(t, "{") {
		p.next()
		if spec := p.envColumn(t, oneCol); spec != "" {
			return []texColumn{{spec: spec, pos: t.pos}}
		}
		return nil
	}
	p.next()
	var cols []texColumn
	for {
		t := p.peek()
		if t.kind == tokEOF {
			p.red(t.pos, "{"+name+"} 的列格式没有用 } 结束")
		}
		p.next()
		if isChar(t, "}") {
			break
		}
		if spec := p.envColumn(t, oneCol); spec != "" {
			cols = append(cols, texColumn{spec: spec, pos: t.pos})
		}
	}
	if oneCol && len(cols) > 1 {
		p.red(t.pos, "{subarray} 只能有一列")
	}
	return cols
}

// envColumn 把列格式里的一个记号换成对齐方式（l、c、r）或者线（| 实线、: 虚线）；空白、\relax 一类
// 不占一列，返回空串。
func (p *texParser) envColumn(t token, oneCol bool) string {
	switch {
	case t.kind == tokSpace, t.kind == tokCtrl && texInternal[t.text]:
		return ""
	case t.kind == tokChar && strings.Contains("lcr", t.text) && !(oneCol && t.text == "r"):
		return t.text
	case t.kind == tokChar && (t.text == "|" || t.text == ":") && !oneCol:
		return t.text
	}
	p.red(t.pos, "现有引擎不认识列格式里的 "+tokenShown(t))
	return ""
}

// envRows 读环境的各个行与每行边界的横线列表（len(hlines) == len(rows)+1）。closes 为 true 表示后面有 \end。
func (p *texParser) envRows(at token, e texEnvSpec, name string, closes bool) ([]texEnvRow, [][]bool) {
	p.env++
	multiRow := p.multiRow
	p.multiRow = !e.single
	defer func() {
		p.env--
		p.multiRow = multiRow
	}()
	if e.rows {
		p.autoPos, p.autoName = at.pos, name
		p.rowNo = false
	}
	hlines := [][]bool{p.rowLines()}
	var rows []texEnvRow
	var cells []texEnvCell
	for {
		save := *p
		p.style = e.style
		v := p.parseExpr(!e.single)
		p.restore(&save)
		cells = append(cells, texEnvCell{code: v.code, node: v.node})
		t := p.peek()
		switch {
		case isChar(t, "&"):
			if e.maxCols > 0 && len(cells) == e.maxCols && e.strict {
				p.red(t.pos, "{"+name+"} 的一行最多 "+strconv.Itoa(e.maxCols)+" 个格子")
			}
			p.next()
		case isCtrl(t, "end"), t.kind == tokEOF && !closes:
			rows = append(rows, p.envRowEnd(cells, e, envNumbered(e, name)))
			cells = nil
			// 末尾只剩一个空格子的行丢掉；此时 hlines[n-1] 恰好保留为末行之后的尾线列表。
			if n := len(rows); n > 0 && len(rows[n-1].cells) == 1 && !rows[n-1].cells[0].node && (n > 1 || !e.keepRow) {
				rows = rows[:n-1]
			} else {
				hlines = append(hlines, nil)
			}
			return rows, hlines
		case p.atRowBreak(t):
			p.next()
			gap := 0.0
			if isCtrl(t, "\\") {
				gap, _ = p.lineBreak(t)
			}
			row := p.envRowEnd(cells, e, envNumbered(e, name))
			row.gap = gap
			rows = append(rows, row)
			cells = nil
			hlines = append(hlines, p.rowLines())
		default:
			p.red(t.pos, "格子的内容后面只能是 &、换行或者 \\end，这里是 "+tokenShown(t))
		}
	}
}

func envNumbered(e texEnvSpec, name string) bool { return e.number && !strings.HasSuffix(name, "*") }

// envRowEnd 记下一行。自带编号的环境里，每一行的 \tag、\nonumber 只管这一行。
func (p *texParser) envRowEnd(cells []texEnvCell, e texEnvSpec, number bool) texEnvRow {
	if !e.rows {
		return texEnvRow{cells: cells}
	}
	row := texEnvRow{cells: cells, numbered: number && !p.tag.set && !p.rowNo}
	if p.tag.set {
		row.tag = p.tag
	}
	p.tag, p.rowNo = texTagState{}, false
	return row
}

// rowLines 读每行开头的 \hline、\hdashline 列表（false=实线，true=虚线）。
// 内嵌 KaTeX 只在每行开头（前面最多允许一个 \relax）把它们当作横线吃掉；别处一律判红。
func (p *texParser) rowLines() []bool {
	p.skipSpaces()
	if isCtrl(p.peek(), "relax") {
		p.next()
	}
	var lines []bool
	for {
		p.skipSpaces()
		t := p.peek()
		if !isCtrl(t, "hline") && !isCtrl(t, "hdashline") {
			break
		}
		lines = append(lines, isCtrl(t, "hdashline"))
		p.next()
	}
	return lines
}

// envStrut 是垫在格子里的看不见的盒子：把这一行撑到内嵌 KaTeX的高度，并计入 \\[长度] 的额外行距。
func envStrut(e texEnvSpec, extraBelow float64) string {
	below := e.below + extraBelow
	if below < 0 {
		below = 0
	}
	return "#hide(box(height: " + emLength(e.above+below) + ", baseline: " + emLength(below) + "))"
}

// envAlignOf 是第 j 列的对齐方式。
func envAlignOf(e texEnvSpec, cols []texColumn, align string, j int) string {
	switch e.kind {
	case envMatrix:
		return align
	case envArray:
		colIdx := 0
		for _, c := range cols {
			if strings.Contains("lcr", c.spec) {
				if colIdx == j {
					return c.spec
				}
				colIdx++
			}
		}
	case envCases:
		return "l"
	case envAlign:
		if j%2 == 1 {
			return "l"
		}
		return "r"
	}
	return "c"
}

// envGapBefore 是第 j 列（从 0 数，j ≥ 1）前面留多少 em。只有列间距不统一的几类需要它。
func envGapBefore(e texEnvSpec, j int) float64 {
	switch e.kind {
	case envCases:
		if j == 1 {
			return 1
		}
		return 0.5
	case envAlign:
		if j >= 2 && j%2 == 0 && e.pairGap {
			return 1
		}
	}
	return 0
}

// envCell 是一个格子的 Typst 写法：先垫上盒子，再放按环境样式排的内容。
func envCell(e texEnvSpec, c texEnvCell, alignment string, extraBelow float64) string {
	code := c.code
	if code == "" {
		code = "#h(0pt)"
	}
	cell := "$ inline(" + envStrut(e, extraBelow) + ") " + e.style.wrap(code) + " $"
	switch alignment {
	case "l":
		return "align(left, " + cell + ")"
	case "r":
		return "align(right, " + cell + ")"
	}
	return cell
}

func ruleStroke(dashed bool) string {
	if dashed {
		return `(thickness: 0.048em, paint: text.fill, dash: "dashed")`
	}
	return `0.048em + text.fill`
}

// envCode 把各个行、格子与框线排成 Typst 表达式：
// - 无框线或单一线型且无双线/外框角点交叉时，留在原生 #math.mat(augment: ...)；
// - 混合实虚线、双竖线 ||、连续双横线、外侧虚线或外框交叉时，改用隔离的 #grid（不触发 #show table.cell）。
func envCode(e texEnvSpec, cols []texColumn, align string, rows []texEnvRow, hlines [][]bool) string {
	body := "#h(0pt)"
	normH := make([][]bool, len(rows)+1)
	copy(normH, hlines)

	hasAnyH, hasDouble, hasSolid, hasDashed := false, false, false, false
	for _, hl := range normH {
		if len(hl) > 0 {
			hasAnyH = true
		}
		if len(hl) > 1 {
			hasDouble = true
		}
		for _, d := range hl {
			if d {
				hasDashed = true
			} else {
				hasSolid = true
			}
		}
	}

	if len(rows) == 0 {
		if hasAnyH {
			var parts []string
			for _, d := range normH[0] {
				parts = append(parts, "line(length: 1em, stroke: "+ruleStroke(d)+")")
			}
			body = "#context box(baseline: -0.25 * text.size, stack(dir: ttb, spacing: 0.15em, " + strings.Join(parts, ", ") + "))"
		}
	} else {
		width := 0
		for _, r := range rows {
			if len(r.cells) > width {
				width = len(r.cells)
			}
		}
		if width == 0 {
			width = 1
		}
		vlines := make([][]bool, width+1)
		n := 0
		for _, c := range cols {
			if c.spec == "|" || c.spec == ":" {
				idx := n
				if idx > width {
					idx = width
				}
				vlines[idx] = append(vlines[idx], c.spec == ":")
				continue
			}
			n++
		}
		for _, vl := range vlines {
			if len(vl) > 1 {
				hasDouble = true
			}
			for _, d := range vl {
				if d {
					hasDashed = true
				} else {
					hasSolid = true
				}
			}
		}
		hasNegGap := false
		for i := 0; i+1 < len(rows); i++ {
			if rows[i].gap < 0 {
				hasNegGap = true
				break
			}
		}
		hasOuterV := len(vlines[0]) > 0 || len(vlines[width]) > 0
		useGrid := hasDouble || hasOuterV || (hasSolid && hasDashed) || hasNegGap
		if useGrid {
			body = envGridCode(e, cols, align, rows, width, normH, vlines)
		} else {
			body = envMatCode(e, cols, align, rows, width, normH, vlines, hasDashed)
		}
	}
	if e.left != "" || e.right != "" {
		body = "lr(" + e.left + " " + body + " " + e.right + ")"
	}
	return body
}

func envMatCode(e texEnvSpec, cols []texColumn, align string, rows []texEnvRow, width int, hlines, vlines [][]bool, dashed bool) string {
	lines := make([]string, len(rows))
	for i, r := range rows {
		parts := make([]string, width)
		extraBelow := 0.0
		if i+1 < len(rows) {
			extraBelow = r.gap
		}
		for j := 0; j < width; j++ {
			var c texEnvCell
			if j < len(r.cells) {
				c = r.cells[j]
			}
			cell := envCell(e, c, envAlignOf(e, cols, align, j), extraBelow)
			if j+1 < len(r.cells) {
				if gap := envGapBefore(e, j+1); gap > 0 {
					cell += " + h(" + emLength(gap) + ")"
				}
			}
			parts[j] = cell + ","
		}
		lines[i] = "(" + strings.Join(parts, " ") + ")"
	}
	args := []string{strings.Join(lines, ", "), "delim: none", "row-gap: 0em"}
	switch e.kind {
	case envMatrix, envArray:
		args = append(args, "column-gap: "+emLength(e.gap))
	default:
		args = append(args, "column-gap: 0pt")
	}
	var hIdx, vIdx []string
	for i, hl := range hlines {
		if len(hl) > 0 {
			hIdx = append(hIdx, strconv.Itoa(i))
		}
	}
	for j := 1; j < width; j++ {
		if len(vlines[j]) > 0 {
			vIdx = append(vIdx, strconv.Itoa(j))
		}
	}
	if len(hIdx) > 0 || len(vIdx) > 0 {
		var aug []string
		if len(hIdx) > 0 {
			aug = append(aug, "hline: ("+strings.Join(hIdx, ", ")+",)")
		}
		if len(vIdx) > 0 {
			aug = append(aug, "vline: ("+strings.Join(vIdx, ", ")+",)")
		}
		if dashed {
			aug = append(aug, `stroke: (dash: "dashed")`)
		}
		args = append(args, "augment: ("+strings.Join(aug, ", ")+")")
	}
	body := "inline(#math.mat(" + strings.Join(args, ", ") + "))"
	if e.pad {
		body = "#h(0.5em) " + body + " #h(0.5em)"
	}
	if len(vlines[0]) > 0 {
		body = `\| ` + body
	}
	if len(vlines[width]) > 0 {
		body += ` \|`
	}
	return body
}

// envGridCode 使用 Typst 原生 #grid 绘制含混合实虚线、双线或闭合外框的数学环境，
// 彻底隔离正文 Markdown 表格的 #show table.cell 规则，并将垂直基线对准数学轴线。
func envGridCode(e texEnvSpec, cols []texColumn, align string, rows []texEnvRow, width int, hlines, vlines [][]bool) string {
	var colTracks []string
	var vDecls []string
	dataColPos := make([]int, width)
	for j := 0; j < width; j++ {
		for k, d := range vlines[j] {
			if k > 0 {
				colTracks = append(colTracks, "0.15em")
			}
			vDecls = append(vDecls, "grid.vline(x: "+strconv.Itoa(len(colTracks))+", stroke: "+ruleStroke(d)+")")
		}
		dataColPos[j] = len(colTracks)
		colTracks = append(colTracks, "auto")
	}
	for k, d := range vlines[width] {
		if k > 0 {
			colTracks = append(colTracks, "0.15em")
		}
		vDecls = append(vDecls, "grid.vline(x: "+strconv.Itoa(len(colTracks))+", stroke: "+ruleStroke(d)+")")
	}

	var rowTracks []string
	var hDecls []string
	var rowIsData []int // >=0 表示原始行号，-1 表示双线间隔行
	for i := 0; i < len(rows); i++ {
		for k, d := range hlines[i] {
			if k > 0 {
				rowTracks = append(rowTracks, "0.15em")
				rowIsData = append(rowIsData, -1)
			}
			hDecls = append(hDecls, "grid.hline(y: "+strconv.Itoa(len(rowTracks))+", stroke: "+ruleStroke(d)+")")
		}
		rowTracks = append(rowTracks, "auto")
		rowIsData = append(rowIsData, i)
	}
	for k, d := range hlines[len(rows)] {
		if k > 0 {
			rowTracks = append(rowTracks, "0.15em")
			rowIsData = append(rowIsData, -1)
		}
		hDecls = append(hDecls, "grid.hline(y: "+strconv.Itoa(len(rowTracks))+", stroke: "+ruleStroke(d)+")")
	}

	totalCols := len(colTracks)
	colDataIdx := make([]int, totalCols)
	for c := range colDataIdx {
		colDataIdx[c] = -1
	}
	for j, pos := range dataColPos {
		colDataIdx[pos] = j
	}

	colAligns := make([]string, totalCols)
	for c := 0; c < totalCols; c++ {
		j := colDataIdx[c]
		if j < 0 {
			colAligns[c] = "center + horizon"
			continue
		}
		switch envAlignOf(e, cols, align, j) {
		case "l":
			colAligns[c] = "left + horizon"
		case "r":
			colAligns[c] = "right + horizon"
		default:
			colAligns[c] = "center + horizon"
		}
	}

	var items []string
	items = append(items, vDecls...)
	items = append(items, hDecls...)
	for _, ri := range rowIsData {
		if ri < 0 {
			for c := 0; c < totalCols; c++ {
				items = append(items, "[]")
			}
			continue
		}
		r := rows[ri]
		extraBelow := 0.0
		if ri+1 < len(rows) && r.gap > 0 {
			extraBelow = r.gap
		}
		for c := 0; c < totalCols; c++ {
			j := colDataIdx[c]
			if j < 0 {
				items = append(items, "[]")
				continue
			}
			var cellVal texEnvCell
			if j < len(r.cells) {
				cellVal = r.cells[j]
			}
			code := cellVal.code
			if code == "" {
				code = "#h(0pt)"
			}
			leftPad, rightPad := 0.0, 0.0
			switch e.kind {
			case envMatrix, envArray:
				half := e.gap / 2
				if j > 0 || e.pad {
					leftPad = half
				}
				if j+1 < width || e.pad {
					rightPad = half
				}
			default:
				if j+1 < width {
					rightPad = envGapBefore(e, j+1)
				}
			}
			inner := "$ " + envStrut(e, extraBelow) + " " + e.style.wrap(code) + " $"
			if leftPad > 0 || rightPad > 0 {
				inner = "pad(left: " + emLength(leftPad) + ", right: " + emLength(rightPad) + ")[" + inner + "]"
			}
			items = append(items, inner)
		}
	}

	var rowGutters []string
	hasNegGutter := false
	if len(rowIsData) > 1 {
		rowGutters = make([]string, len(rowIsData)-1)
		for k := 0; k < len(rowIsData)-1; k++ {
			ri := rowIsData[k]
			if ri >= 0 && ri+1 < len(rows) && rows[ri].gap < 0 {
				rowGutters[k] = emLength(rows[ri].gap)
				hasNegGutter = true
			} else {
				rowGutters[k] = "0pt"
			}
		}
	}

	var b strings.Builder
	b.WriteString("#context { let _fs = text.size; show math.equation: set text(size: _fs); box(baseline: 50% - 0.25 * text.size, grid(")
	b.WriteString("columns: (" + strings.Join(colTracks, ", ") + ",), ")
	b.WriteString("rows: (" + strings.Join(rowTracks, ", ") + ",), ")
	if hasNegGutter {
		b.WriteString("row-gutter: (" + strings.Join(rowGutters, ", ") + ",), ")
	}
	b.WriteString("align: (" + strings.Join(colAligns, ", ") + ",), ")
	b.WriteString(strings.Join(items, ", "))
	b.WriteString(")) }")
	return b.String()
}

// emitSubstack 处理 \substack{…}：它就是一列居中的 subarray。
func (p *texParser) emitSubstack(t token) texVal {
	toks, bad := lexTeX(p.rawArg(t, "\\substack 的内容"))
	if bad != nil {
		p.stop(bad)
	}
	save := *p
	p.toks, p.i = toks, 0
	e := texEnvs["subarray"]
	rows, hlines := p.envRows(t, e, "subarray", false)
	p.toks, p.i = save.toks, save.i
	if len(rows) > 0 && len(rows[0].cells) > 1 {
		p.red(t.pos, "{subarray} 只能有一列")
	}
	return texVal{code: envCode(e, nil, "c", rows, hlines), atom: true, group: true, node: true}
}
