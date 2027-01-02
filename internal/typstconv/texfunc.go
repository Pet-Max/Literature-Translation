package typstconv

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// texKind 是命令的种类，决定怎样读参数、怎样发射。
type texKind uint8

const (
	kCtrlSym texKind = iota // \x（x 为单个字符）
	kFrac                   // 分式、二项式
	kGenfrac
	kSqrt
	kAccent      // 重音
	kTextAccent  // 叠在字母上的重音（\c、\H、\u、\v、\r，以及 \' 这类控制符号在文本模式里的排法）
	kLine        // \overline、\underline
	kBrace       // \overbrace、\underbrace
	kAttach      // \overset、\underset、\stackrel
	kArrow       // \xrightarrow 一类伸展箭头
	kDeco        // \overrightarrow、\underlinesegment、\utilde 等上下伸展装饰
	kLimitOp     // \varlimsup、\varliminf、\varinjlim、\varprojlim、\plim
	kBraket      // \bra、\ket、\braket、\Bra、\Ket、\Braket、\set、\Set 固定宏
	kFont        // \mathbf 一类
	kFontSwitch  // \bf、\rm 一类开关
	kStyle       // \displaystyle 一类开关
	kSize        // \tiny 一类开关
	kOpName      // \operatorname
	kMathOp      // \mathop
	kClass       // \mathbin 一类
	kText        // \text、\textbf 一类
	kBox         // 方框、幻影、横线、删除线
	kColor       // \textcolor 一类
	kColorSwitch // \color
	kBig         // \big 一类
	kLeft        // \left
	kMiddle      // \middle
	kBegin       // \begin
	kTag         // \tag
	kNoNumber    // \nonumber、\notag
	kSpace       // 固定宽度的间距
	kHSkip       // 带长度参数的间距
	kMod         // \bmod 一类
	kNot         // \not
	kChoice      // \mathchoice
	kTextOrMath  // \TextOrMath
	kSubstack    // \substack
	kRedName     // \href 一类：内嵌 KaTeX只显示红色的命令名
	kNoOut       // 排出来什么都没有的命令
	kZero        // 排出来只有一个不占地方的节点的命令（\allowbreak）
	kSym         // 手写补充的单个符号（如 \vdots、\AA）
	kRq          // \rq（等价于 '：数学模式为撇号/上标，文本模式参与右引号连字）
)

// texCmd 是手写表里的一条。payload 是这个种类附带的写法（重音名、字号、字体名、宽度……）；
// inText 为 true 表示文本模式里也有定义。
type texCmd struct {
	kind    texKind
	payload string
	inText  bool
}

func texCmdOf(kind texKind, payload string) texCmd { return texCmd{kind: kind, payload: payload} }

func inText(c texCmd) texCmd {
	c.inText = true
	return c
}

// texFontWrap：一种数学字体里，各类记号外面套的函数，由内到外。空表示这类记号不套。
// 内嵌 KaTeX的规则：\mathrm 只把斜体字母正过来，\mathbf 连数字一起加粗，其余记号不动，
// \boldsymbol 对字母加粗（斜体字母加粗后仍是斜体）。Typst 里字母默认斜体，所以要正体的地方先套 upright。
type texFontWrap struct{ italic, upright, digit, other []string }

var texMathFonts = map[string]texFontWrap{
	"mathbf":     {italic: list("upright", "bold"), upright: list("bold"), digit: list("bold"), other: list("bold")},
	"mathit":     {upright: list("italic"), digit: list("italic")},
	"mathnormal": {upright: list("italic")},
	"mathrm":     {italic: list("upright")},
	"boldsymbol": {italic: list("bold"), upright: list("bold"), digit: list("bold"), other: list("bold")},
	"mathsfit":   {italic: list("upright", "sans", "italic"), upright: list("sans", "italic"), digit: list("sans", "italic")},
	"mathbb":     {italic: list("bb"), upright: list("bb")},
	"mathcal":    {italic: list("upright", "cal"), upright: list("cal")},
	"mathscr":    {italic: list("upright", "scr"), upright: list("scr")},
	"mathfrak":   {italic: list("upright", "frak"), upright: list("frak")},
	"mathsf":     {italic: list("upright", "sans"), upright: list("sans"), digit: list("sans")},
	"mathtt":     {italic: list("upright", "mono"), upright: list("mono"), digit: list("mono")},
}

func list(names ...string) []string { return names }

// texSizes：字号命令相对基准字号的绝对倍数（与 KaTeX reset-size 语义一致，不叠乘）。
var texSizes = map[string]float64{
	"tiny": 0.5, "sixptsize": 0.6, "scriptsize": 0.7, "footnotesize": 0.8,
	"small": 0.9, "normalsize": 1.0, "large": 1.2, "Large": 1.44,
	"LARGE": 1.728, "huge": 2.074, "Huge": 2.488,
}

// 文本模式下使用的等宽与无衬线字体回退栈：优先尝试常见系统字体，末尾回退到 Typst 内嵌字体
// （DejaVu Sans Mono 为内嵌等宽字体；内嵌字体不含无衬线族，因此无衬线末尾回退到 Libertinus Serif）。
const (
	texMonoFonts = `("Consolas", "DejaVu Sans Mono")`
	texSansFonts = `("Arial", "Libertinus Serif")`
)

// texTextSwitch：文本模式下的老式字体开关（与 TeX / KaTeX 一致，每个开关均完整重置字重、斜体与字族）。
var texTextSwitch = map[string]texSwitch{
	"bf":  {open: `text(weight: "bold", style: "normal", font: "Libertinus Serif")[#(`, close: ")]"},
	"it":  {open: `text(weight: "regular", style: "italic", font: "Libertinus Serif")[#(`, close: ")]"},
	"rm":  {open: `text(weight: "regular", style: "normal", font: "Libertinus Serif")[#(`, close: ")]"},
	"sf":  {open: `text(weight: "regular", style: "normal", font: ` + texSansFonts + `)[#(`, close: ")]"},
	"tt":  {open: `text(weight: "regular", style: "normal", font: ` + texMonoFonts + `)[#(`, close: ")]"},
	"cal": {open: `context { let _fs = text.size; show math.equation: set text(size: _fs); text(weight: "regular", style: "normal", font: "Libertinus Serif")[#(`, close: ")] }"},
}

// texFontSwitches：老式字体开关在数学模式里对应的字体。
var texFontSwitches = map[string]string{
	"bf": "mathbf", "it": "mathit", "rm": "mathrm", "sf": "mathsf", "tt": "mathtt", "cal": "mathcal",
}

var texStyles = map[string]texStyle{
	"displaystyle": styleDisplay, "textstyle": styleText,
	"scriptstyle": styleScript, "scriptscriptstyle": styleScriptScript,
}

// texAccents：重音命令 → Typst 的重音名。宽的三个按普通重音排，这是已知的观感差异。
var texAccents = map[string]string{
	"hat": "hat", "widehat": "hat", "tilde": "tilde", "widetilde": "tilde", "bar": "macron",
	"vec": "arrow", "dot": "dot", "ddot": "dot.double", "dddot": "dot.triple", "ddddot": "dot.quad",
	"acute": "acute", "grave": "grave", "breve": "breve", "check": "caron", "widecheck": "caron",
	"mathring": "circle",
}

// texArrowSpec 描述带上下标注的伸展箭头：支持原生 math.stretch 单符号与双轨组合箭头。
type texArrowSpec struct {
	sym     string  // 原生 stretch 的 Typst 数学表达式（如 math.arrow.r / $=$）
	minEm   float64 // 无标签时的最小宽度（em，参照内嵌 KaTeX stretchy 表）
	dual    bool    // true 时按双轨组合绘制（用于不等长 equilibrium 与宽间距 rightleftarrows）
	topSym  string
	topFrac float64
	botSym  string
	botFrac float64
	gapEm   float64
}

// texArrows：22 个带上下标注的伸展箭头映射表。
var texArrows = map[string]texArrowSpec{
	"xleftarrow":         {sym: "math.arrow.l", minEm: 1.47},
	"xrightarrow":        {sym: "math.arrow.r", minEm: 1.47},
	"xleftrightarrow":    {sym: "math.arrow.l.r", minEm: 1.75},
	"xLeftarrow":         {sym: "math.arrow.l.double", minEm: 1.53},
	"xRightarrow":        {sym: "math.arrow.r.double", minEm: 1.53},
	"xLeftrightarrow":    {sym: "math.arrow.l.r.double", minEm: 1.75},
	"xhookleftarrow":     {sym: "math.arrow.l.hook", minEm: 1.08},
	"xhookrightarrow":    {sym: "math.arrow.r.hook", minEm: 1.08},
	"xmapsto":            {sym: "math.arrow.r.bar", minEm: 1.50},
	"xtwoheadleftarrow":  {sym: "math.arrow.l.twohead", minEm: 1.08},
	"xtwoheadrightarrow": {sym: "math.arrow.r.twohead", minEm: 1.08},
	"xleftharpoonup":     {sym: "math.harpoon.lt", minEm: 1.08},
	"xleftharpoondown":   {sym: "math.harpoon.lb", minEm: 1.08},
	"xrightharpoonup":    {sym: "math.harpoon.rt", minEm: 1.08},
	"xrightharpoondown":  {sym: "math.harpoon.rb", minEm: 1.08},
	"xrightleftharpoons": {sym: "math.harpoons.rtlb", minEm: 1.75},
	"xleftrightharpoons": {sym: "math.harpoons.ltrb", minEm: 1.75},
	"xlongequal":         {sym: "$=$", minEm: 1.08},
	"xtofrom":            {sym: "math.arrows.rl", minEm: 1.75},
	"xrightleftarrows": {
		dual: true, minEm: 1.75,
		topSym: "math.arrow.r", topFrac: 1.0,
		botSym: "math.arrow.l", botFrac: 1.0,
		gapEm: -0.10,
	},
	"xrightequilibrium": {
		dual: true, minEm: 1.75,
		topSym: "math.harpoon.rt", topFrac: 1.0,
		botSym: "math.harpoon.lb", botFrac: 0.60,
		gapEm: 0.12,
	},
	"xleftequilibrium": {
		dual: true, minEm: 1.75,
		topSym: "math.harpoon.rt", topFrac: 0.60,
		botSym: "math.harpoon.lb", botFrac: 1.0,
		gapEm: 0.12,
	},
}

// texDecoSpec 描述 14 个上下伸展装饰（对照内嵌 KaTeX HTML SVG）。
type texDecoSpec struct {
	below bool
	kind  string // "stretch" / "segment" / "utilde"
	sym   string
}

var texDecos = map[string]texDecoSpec{
	"overrightarrow":      {kind: "stretch", sym: "math.arrow.r"},
	"overleftarrow":       {kind: "stretch", sym: "math.arrow.l"},
	"overleftrightarrow":  {kind: "stretch", sym: "math.arrow.l.r"},
	"Overrightarrow":      {kind: "stretch", sym: "math.arrow.r.double"},
	"underrightarrow":     {below: true, kind: "stretch", sym: "math.arrow.r"},
	"underleftarrow":      {below: true, kind: "stretch", sym: "math.arrow.l"},
	"underleftrightarrow": {below: true, kind: "stretch", sym: "math.arrow.l.r"},
	"overleftharpoon":     {kind: "stretch", sym: "math.harpoon.lt"},
	"overrightharpoon":    {kind: "stretch", sym: "math.harpoon.rt"},
	"overlinesegment":     {kind: "segment"},
	"underlinesegment":    {below: true, kind: "segment"},
	"overgroup":           {kind: "stretch", sym: `$\u{23e0}$`},
	"undergroup":          {below: true, kind: "stretch", sym: `$\u{23e1}$`},
	"utilde":              {below: true, kind: "utilde"},
}

// texClasses：\mathbin 一类命令 → Typst 的间距类别。
var texClasses = map[string]string{
	"mathbin": "binary", "mathrel": "relation", "mathord": "normal",
	"mathopen": "opening", "mathclose": "closing", "mathpunct": "punctuation", "mathinner": "normal",
}

// texClassOf 把 Typst 的间距类别换回内嵌 KaTeX的叫法。
func texClassOf(typst string) string {
	switch typst {
	case "relation":
		return "rel"
	case "binary":
		return "bin"
	case "opening":
		return "open"
	case "closing":
		return "close"
	case "punctuation":
		return "punct"
	}
	return "ord"
}

// texTextFaces：\text 一类命令 → 套在内容外面的写法（代码层的函数调用）。
var texTextFaces = map[string]string{
	"text":       "",
	"textrm":     `text(font: "Libertinus Serif")`,
	"textnormal": `text(weight: "regular", style: "normal", font: "Libertinus Serif")`,
	"textup":     `text(style: "normal")`,
	"textmd":     `text(weight: "regular")`,
	"textsf":     `text(font: ` + texSansFonts + `)`,
	"texttt":     `text(font: ` + texMonoFonts + `)`,
	"textbf":     `text(weight: "bold")`,
	"textit":     `text(style: "italic")`,
	"emph":       "emph",
}

// texTextMore：生成器没有收进去的文本模式符号（排成独立记号的省略号与符号）。
var texTextMore = map[string]string{
	"textellipsis": "…", "ldots": "…", "dots": "…", "dotsc": "…", "dotso": "…", "dotsx": "…",
	"vdots": "⋮", "AA": "Å", "aa": "å",
}

// texDelims：内嵌 KaTeX认的定界符记号 → Typst 的写法。记号是控制词的名字，或者控制符号、
// 普通字符本身。转义形式自己不变高，放进 lr() 里才跟着内容变高。「.」表示不显示。
var texDelims = map[string]string{
	"(": `\(`, ")": `\)`, "[": `\[`, "]": `\]`, "{": `\{`, "}": `\}`, "|": `\|`, "/": `\/`, ".": "",
	"lbrace": `\{`, "rbrace": `\}`, "lbrack": `\[`, "rbrack": `\]`, "lparen": `\(`, "rparen": `\)`,
	"langle": `\⟨`, "rangle": `\⟩`, "lang": `\⟨`, "rang": `\⟩`,
	"lfloor": `\⌊`, "rfloor": `\⌋`, "lceil": `\⌈`, "rceil": `\⌉`,
	"vert": `\|`, "lvert": `\|`, "rvert": `\|`, "Vert": `\‖`, "lVert": `\‖`, "rVert": `\‖`,
	"lgroup": `\⟮`, "rgroup": `\⟯`, "lmoustache": `\⎰`, "rmoustache": `\⎱`,
	"uparrow": `\↑`, "downarrow": `\↓`, "updownarrow": `\↕`,
	"Uparrow": `\⇑`, "Downarrow": `\⇓`, "Updownarrow": `\⇕`,
	"backslash": `\\`, "lt": `<`, "gt": `>`, "<": `<`, ">": `>`,
}

// \genfrac 只把「开口、闭口」两类的记号当定界符，竖线、箭头都不算。
var texOpenDelims = setOf([]string{"(", "[", "{", "lbrace", "lbrack", "lparen", "langle", "lang", "lfloor", "lceil", "lgroup", "lmoustache", "lvert", "lVert"})
var texCloseDelims = setOf([]string{")", "]", "}", "rbrace", "rbrack", "rparen", "rangle", "rang", "rfloor", "rceil", "rgroup", "rmoustache", "rvert", "rVert"})

// texInfixNames：{a \over b} 这类命令 → 是否带着线粗参数。
var texInfixNames = map[string]bool{"over": false, "atop": false, "choose": false, "brace": false, "brack": false, "above": true}

// texInternal：内嵌 KaTeX 排出来什么都没有、并且不给后面留位置的命令；上下标和参数会越过它们。
// 注意：\noexpand 与 \expandafter 属于展开控制命令，不能当作空操作跳过。
var texInternal = setOf([]string{"relax", "DOTSB", "DOTSI", "DOTSX"})

var texCommands = map[string]texCmd{}
var katexColorHex = map[string]string{}

func init() {
	add := func(c texCmd, names ...string) {
		for _, n := range names {
			texCommands[n] = c
		}
	}
	for _, c := range katexColors {
		css, _ := texColor(c.text)
		katexColorHex[c.name] = css
	}
	katexColorHex["kaBlue"] = "#314453"
	katexColorHex["kaGreen"] = "#71b307"

	add(texCmdOf(kFrac, "frac"), "frac")
	add(texCmdOf(kFrac, "display"), "dfrac", "cfrac")
	add(texCmdOf(kFrac, "inline"), "tfrac")
	add(texCmdOf(kFrac, "binom"), "binom")
	add(texCmdOf(kFrac, "dbinom"), "dbinom")
	add(texCmdOf(kFrac, "tbinom"), "tbinom")
	add(texCmdOf(kGenfrac, ""), "genfrac")
	add(texCmdOf(kSqrt, ""), "sqrt")
	for name, typst := range texAccents {
		add(texCmdOf(kAccent, typst), name)
	}
	for name, mark := range texMarkNames {
		add(inText(texCmdOf(kTextAccent, mark)), name)
	}
	add(texCmdOf(kLine, "overline"), "overline")
	add(inText(texCmdOf(kLine, "underline")), "underline")
	add(inText(texCmdOf(kLine, "underbar")), "underbar")
	add(texCmdOf(kBrace, "overbrace"), "overbrace")
	add(texCmdOf(kBrace, "underbrace"), "underbrace")
	add(texCmdOf(kAttach, "t"), "overset")
	add(texCmdOf(kAttach, "b"), "underset")
	add(texCmdOf(kAttach, "stackrel"), "stackrel")
	for name := range texArrows {
		add(texCmdOf(kArrow, name), name)
	}
	for name := range texDecos {
		add(texCmdOf(kDeco, name), name)
	}
	add(texCmdOf(kLimitOp, "varlimsup"), "varlimsup")
	add(texCmdOf(kLimitOp, "varliminf"), "varliminf")
	add(texCmdOf(kLimitOp, "varinjlim"), "varinjlim")
	add(texCmdOf(kLimitOp, "varprojlim"), "varprojlim")
	add(texCmdOf(kLimitOp, "plim"), "plim")
	add(texCmdOf(kBraket, ""), "bra", "ket", "braket", "Bra", "Ket", "Braket", "Set")
	add(inText(texCmdOf(kBraket, "")), "set")
	for _, name := range []string{"mathrm", "mathit", "mathbf", "mathnormal", "mathbb", "mathcal", "mathfrak", "mathscr", "mathsf", "mathtt", "mathsfit"} {
		add(texCmdOf(kFont, name), name)
	}
	add(texCmdOf(kFont, "mathbb"), "Bbb")
	add(texCmdOf(kFont, "mathbf"), "bold")
	add(texCmdOf(kFont, "mathfrak"), "frak")
	add(texCmdOf(kFont, "boldsymbol"), "boldsymbol", "bm", "pmb")
	for old, font := range texFontSwitches {
		cmd := texCmdOf(kFontSwitch, font)
		_, cmd.inText = texTextSwitch[old]
		add(cmd, old)
	}
	for name, style := range texStyles {
		add(inText(texCmdOf(kStyle, styleName(style))), name)
	}
	for name := range texSizes {
		add(inText(texCmdOf(kSize, name)), name)
	}
	add(texCmdOf(kOpName, ""), "operatorname", "operatorname@")
	add(texCmdOf(kOpName, "limits"), "operatornamewithlimits")
	add(texCmdOf(kMathOp, ""), "mathop")
	for name, class := range texClasses {
		add(texCmdOf(kClass, class), name)
	}
	for name, face := range texTextFaces {
		add(inText(texCmdOf(kText, face)), name)
	}
	add(inText(texCmdOf(kBox, "boxed")), "boxed")
	add(inText(texCmdOf(kBox, "fbox")), "fbox")
	add(inText(texCmdOf(kBox, "hbox")), "hbox")
	add(inText(texCmdOf(kBox, "phantom")), "phantom")
	add(inText(texCmdOf(kBox, "hphantom")), "hphantom")
	add(inText(texCmdOf(kBox, "vphantom")), "vphantom")
	add(inText(texCmdOf(kBox, "llap")), "llap")
	add(inText(texCmdOf(kBox, "rlap")), "rlap")
	add(inText(texCmdOf(kBox, "clap")), "clap")
	add(inText(texCmdOf(kBox, "mathllap")), "mathllap")
	add(inText(texCmdOf(kBox, "mathrlap")), "mathrlap")
	add(inText(texCmdOf(kBox, "mathclap")), "mathclap")
	add(inText(texCmdOf(kBox, "mathstrut")), "mathstrut")
	add(inText(texCmdOf(kBox, "smash")), "smash")
	add(inText(texCmdOf(kBox, "rule")), "rule")
	add(inText(texCmdOf(kBox, "raisebox")), "raisebox")
	add(inText(texCmdOf(kBox, "textcircled")), "textcircled")
	add(texCmdOf(kBox, "vcenter"), "vcenter")
	add(texCmdOf(kBox, "cancel"), "cancel")
	add(texCmdOf(kBox, "bcancel"), "bcancel")
	add(texCmdOf(kBox, "xcancel"), "xcancel")
	add(texCmdOf(kBox, "sout"), "sout")
	add(texCmdOf(kBox, "phase"), "phase")
	add(texCmdOf(kBox, "angl"), "angl")
	add(texCmdOf(kBox, "angln"), "angln")
	add(inText(texCmdOf(kColor, "text")), "textcolor")
	add(inText(texCmdOf(kColor, "box")), "colorbox")
	add(inText(texCmdOf(kColor, "fbox")), "fcolorbox")
	add(inText(texCmdOf(kColorSwitch, "")), "color")
	for _, k := range katexColors {
		add(inText(texCmdOf(kColor, "name")), k.name)
	}
	add(inText(texCmdOf(kColor, "name")), "kaBlue", "kaGreen")
	for name, size := range map[string]string{"big": "120", "Big": "180", "bigg": "240", "Bigg": "300"} {
		for _, suffix := range []string{"", "l", "r", "m"} {
			add(texCmdOf(kBig, size+suffix), name+suffix)
		}
	}
	add(texCmdOf(kLeft, ""), "left")
	add(texCmdOf(kMiddle, ""), "middle")
	add(texCmdOf(kBegin, ""), "begin")
	add(inText(texCmdOf(kTag, "")), "tag")
	add(inText(texCmdOf(kNoNumber, "")), "nonumber", "notag")
	add(inText(texCmdOf(kNoOut, "")), "relax", "DOTSB", "DOTSI", "DOTSX")
	add(inText(texCmdOf(kZero, "")), "allowbreak", "nobreak")
	space := func(em float64) texCmd { return inText(texCmdOf(kSpace, emLength(em))) }
	add(space(1), "quad")
	add(space(2), "qquad")
	add(space(0.5), "enspace", "enskip")
	add(space(3.0/18), "thinspace")
	add(space(4.0/18), "medspace")
	add(space(5.0/18), "thickspace")
	add(space(-3.0/18), "negthinspace")
	add(space(-4.0/18), "negmedspace")
	add(space(-5.0/18), "negthickspace")
	add(space(0.3333), "nobreakspace", "space")
	add(inText(texCmdOf(kHSkip, "primitive")), "kern", "mkern", "hskip", "mskip")
	add(inText(texCmdOf(kHSkip, "macro")), "hspace", "tmspace")
	add(texCmdOf(kMod, "bmod"), "bmod")
	add(texCmdOf(kMod, "pmod"), "pmod")
	add(texCmdOf(kMod, "pod"), "pod")
	add(texCmdOf(kMod, "mod"), "mod")
	add(texCmdOf(kNot, ""), "not")
	add(texCmdOf(kChoice, ""), "mathchoice")
	add(inText(texCmdOf(kTextOrMath, "")), "TextOrMath")
	add(texCmdOf(kSubstack, ""), "substack")
	add(inText(texCmdOf(kRedName, "href")), "href")
	add(inText(texCmdOf(kRedName, "url")), "url")
	add(inText(texCmdOf(kRedName, "attr")), "htmlId", "htmlClass", "htmlStyle")
	add(inText(texCmdOf(kRedName, "data")), "htmlData")
	add(texCmdOf(kRedName, "image"), "includegraphics")
	add(inText(texCmdOf(kSym, "⋮")), "vdots")
	add(inText(texCmdOf(kSym, "Å")), "AA")
	add(inText(texCmdOf(kSym, "å")), "aa")
	add(inText(texCmdOf(kRq, "")), "rq")
}

func styleName(s texStyle) string {
	switch s {
	case styleDisplay:
		return "display"
	case styleScript:
		return "script"
	case styleScriptScript:
		return "scriptscript"
	}
	return "inline"
}

// dollarPre、dollarSuf 把一段数学写法包成嵌在方括号内容里的行内公式，并保持样式 s。
func dollarPre(s texStyle) string {
	switch s {
	case styleDisplay:
		return "$display("
	case styleScript:
		return "$script("
	case styleScriptScript:
		return "$sscript("
	}
	return "$ "
}

func dollarSuf(s texStyle) string {
	switch s {
	case styleDisplay, styleScript, styleScriptScript:
		return ")$"
	}
	return " $"
}

// textFace 把一段文本模式的结果套上一层写法，给出代码层的表达式。
func textFace(face string, v texVal) string {
	if face == "" {
		return v.code
	}
	if !isString(v.code) {
		return face + textIn(v)
	}
	return face + "[#" + v.code + "]"
}

// textIn 把一段文本模式的结果放进方括号内容里。
func textIn(v texVal) string {
	if v.code == "" {
		return "[]"
	}
	return "[#(" + v.code + ")]"
}

// readOne 读一个参数，不需要知道是不是单符号。
func (p *texParser) readOne(cmd token, mode texMode, what string) texVal {
	v, _ := p.readArg(cmd, mode, what)
	return v
}

// emit 按手写表读参数并发射一条命令。
func (p *texParser) emit(c texCmd, t token) texVal {
	what := tokenShown(t)
	switch c.kind {
	case kCtrlSym:
		return p.ctrlSym(t, c.payload)
	case kFrac:
		return p.emitFrac(c, t)
	case kGenfrac:
		return p.emitGenfrac(t)
	case kSqrt:
		index := ""
		if raw, ok := p.optionalRaw(t); ok && strings.TrimSpace(raw) != "" {
			index = p.subParse(raw, modeMath, styleScriptScript).code
		}
		x := p.readItem(t, what+" 的被开方式", true)
		if index == "" {
			return atomv("sqrt(" + argOf(x) + ")")
		}
		return atomv("root(" + argOf(texVal{code: index}) + ", " + argOf(x) + ")")
	case kAccent:
		x := p.readOne(t, modeMath, what+" 的底")
		return atomv("accent(" + argOf(x) + ", " + c.payload + ")")
	case kTextAccent:
		return p.emitTextAccent(c, t)
	case kLine:
		if c.payload == "underbar" {
			x := p.readOne(t, modeText, what+" 的内容")
			if p.mode == modeText {
				return p.textPiece("underline" + textIn(x))
			}
			return atomv("#underline" + textIn(x))
		}
		x := p.readOne(t, p.mode, what+" 的内容")
		if p.mode == modeText {
			return p.textPiece(textFace("underline", x))
		}
		return atomv(c.payload + "(" + argOf(x) + ")")
	case kBrace:
		x := p.readOne(t, modeMath, what+" 的内容")
		// \overbrace / \underbrace 在 TeX 中总是把上下标居中叠在花括号正上方/正下方；
		// ctrl: false 保持与 KaTeX 一致（KaTeX 拒绝 \overbrace{x}\limits / \nolimits）。
		op := texOp{code: c.payload + "(" + argOf(x) + ")", limits: true, always: true}
		return texVal{code: op.code, atom: true, op: &op}
	case kAttach:
		mark := p.readOne(t, modeMath, what+" 放在上面的内容")
		base := p.readOne(t, modeMath, what+" 的底")
		// Typst 数学模式里方括号会作为字面量印出，不能用 [...] 包附注；空内容用 #h(0pt)（argOf）占位。
		// Typst 对非 limits 基座会把 attach(..., t:/b:) 排到右上/右下，必须先包 limits(...) 强制上下堆叠。
		arg := "t"
		if c.payload == "b" {
			arg = "b"
		}
		code := "attach(limits(" + argOf(base) + "), " + arg + ": " + argOf(mark) + ")"
		if c.payload == "stackrel" {
			return texVal{code: `#math.class("relation", $ ` + code + ` $)`, atom: true, cls: "rel"}
		}
		return atomv(code)
	case kArrow:
		return p.emitArrow(c.payload, t)
	case kDeco:
		return p.emitDeco(c.payload, t)
	case kLimitOp:
		return emitLimitOp(c.payload, p.style)
	case kBraket:
		return p.emitBraket(t)
	case kFont:
		save := p.font
		p.font = c.payload
		v := p.readOne(t, modeMath, what+" 的内容")
		p.font = save
		v.group = true
		return v
	case kFontSwitch:
		if p.mode == modeMath {
			p.font = c.payload
			return texVal{skip: 2}
		}
		p.tcal = t.text == "cal"
		sw := texTextSwitch[t.text]
		return texVal{skip: 2, sw: &sw}
	case kStyle:
		if p.mode == modeText {
			return texVal{skip: 1}
		}
		if st := texStyles[t.text]; st != p.style {
			p.style = st
			if st == styleScriptScript {
				return texVal{skip: 2, sw: &texSwitch{open: "sscript(", close: ")"}}
			}
			return texVal{skip: 2, sw: &texSwitch{open: styleName(st) + "(", close: ")"}}
		}
		return texVal{skip: 1}
	case kSize:
		target := texSizes[t.text]
		ratio := target / p.curSizeScale()
		p.sizeScale = target
		if ratio > 0.999999 && ratio < 1.000001 {
			return texVal{skip: 1}
		}
		r := fmtRatio(ratio)
		if p.mode == modeText {
			return texVal{skip: 2, sw: &texSwitch{open: "text(size: " + r + "em)[#(", close: ")]"}}
		}
		return texVal{skip: 2, sw: &texSwitch{
			open:  "#context { let _fs = " + r + " * text.size; show math.equation: set text(size: _fs); text(size: _fs)[" + dollarPre(p.style),
			close: dollarSuf(p.style) + "] }",
		}}
	case kOpName:
		return p.emitOperatorname(c, t)
	case kMathOp:
		x := p.readOne(t, modeMath, what+" 的内容")
		if x.code == "" {
			return atomv("#h(0pt)")
		}
		op := texOp{code: "op(" + argOf(x) + ")", ctrl: true}
		return texVal{code: op.code, atom: true, op: &op}
	case kClass:
		x := p.readOne(t, modeMath, what+" 的内容")
		body := "[]"
		if x.code != "" {
			body = p.mathIn(x.code)
		}
		return texVal{code: `#math.class("` + c.payload + `", ` + body + `)`, atom: true, sym: x.sym, cls: texClassOf(c.payload)}
	case kText:
		return p.emitText(c, t)
	case kBox:
		return p.emitBox(c, t)
	case kColor:
		return p.emitColor(c, t)
	case kColorSwitch:
		css := p.readColor(t)
		if p.mode == modeText {
			return texVal{skip: 2, sw: &texSwitch{open: `text(fill: rgb("` + css + `"))[#(`, close: ")]"}}
		}
		return texVal{skip: 2, sw: &texSwitch{open: `#text(fill: rgb("` + css + `"))[` + dollarPre(p.style), close: dollarSuf(p.style) + "]"}}
	case kBig:
		d := p.readDelim(t, what)
		if d == "" {
			return texVal{group: true}
		}
		// \big 当普通记号排，\bigl、\bigr、\bigm 分别当开口、闭口、关系符排
		class := "normal"
		switch c.payload[3:] {
		case "l":
			class = "opening"
		case "r":
			class = "closing"
		case "m":
			class = "relation"
		}
		h, base := "1.2em", "0.35em"
		switch c.payload[:3] {
		case "180":
			h, base = "1.8em", "0.65em"
		case "240":
			h, base = "2.4em", "0.95em"
		case "300":
			h, base = "3.0em", "1.25em"
		}
		return atomv(`#math.class("` + class + `", $ lr(` + d + ` #box(width: 0pt, height: ` + h + `, baseline: ` + base + `)) $)`)
	case kLeft:
		return p.emitLeft(t)
	case kMiddle:
		if p.left == 0 {
			p.red(t.pos, what+" 前面没有配对的 \\left")
		}
		d := p.readDelim(t, what)
		if d == "" {
			return texVal{group: true}
		}
		return atomv(`#math.class("relation", $mid(` + d + `)$)`)
	case kBegin:
		return p.environment(t)
	case kTag:
		return p.emitTag(t)
	case kNoNumber:
		p.rowNo = true
		return texVal{skip: 1}
	case kSpace, kHSkip:
		var em float64
		if c.kind == kHSkip {
			if c.payload == "macro" {
				// \hspace 与 \tmspace 按 KaTeX 宏定义展开后再由原语扫描长度，保持未括起与尾随记号语义一致。
				cmdStart := p.i - 1
				var expanded []token
				if t.text == "tmspace" {
					sign := p.consumeMacroArg(t)
					mathSz := p.consumeMacroArg(t)
					textSz := p.consumeMacroArg(t)
					opName, chosen := "mskip", mathSz
					if p.mode == modeText {
						opName, chosen = "kern", textSz
					}
					expanded = make([]token, 0, len(sign)+len(chosen)+2)
					expanded = append(expanded, token{kind: tokCtrl, text: opName, pos: t.pos})
					expanded = append(expanded, sign...)
					expanded = append(expanded, chosen...)
					expanded = append(expanded, token{kind: tokCtrl, text: "relax", pos: t.pos})
				} else {
					if p.peekIs("*") {
						p.next()
					}
					sz := p.consumeMacroArg(t)
					expanded = make([]token, 0, len(sz)+2)
					expanded = append(expanded, token{kind: tokCtrl, text: "hskip", pos: t.pos})
					expanded = append(expanded, sz...)
					expanded = append(expanded, token{kind: tokCtrl, text: "relax", pos: t.pos})
				}
				p.spliceBraketTokens(t, cmdStart, expanded)
				return p.command(p.next())
			}
			em, _ = p.readSize(t, true, what+" 的长度")
		} else {
			em, _, _ = texSize(c.payload)
		}
		if p.mode == modeText {
			return p.textPiece("h(" + emLength(em) + ")")
		}
		return texVal{code: "#h(" + emLength(em) + ")", blank: true}
	case kZero:
		if p.mode == modeText {
			return p.textPiece("h(0pt)")
		}
		return texVal{code: "#h(0pt)", blank: true}
	case kMod:
		return p.emitMod(c, t)
	case kNot:
		return p.emitNot(t)
	case kChoice:
		save := p.style
		var bodies [4]texVal
		for i := range bodies {
			bodies[i] = p.readItem(t, what+" 的第 "+strconv.Itoa(i+1)+" 个参数", false)
		}
		p.style = save
		return bodies[p.style]
	case kTextOrMath:
		a := p.rawArg(t, what+" 的第一个参数")
		b := p.rawArg(t, what+" 的第二个参数")
		if p.mode == modeText {
			v := p.subParse(a, modeText, p.style)
			v.hold, v.group = false, true
			return v
		}
		return p.subParse(b, modeMath, p.style)
	case kSubstack:
		return p.emitSubstack(t)
	case kRedName:
		return p.emitRedName(c, t)
	case kNoOut:
		return texVal{skip: 1}
	case kSym:
		if p.mode == modeText {
			return texVal{text: p.textFlush().text + c.payload, hold: true}
		}
		return p.namedLeaf(c.payload, "normal", "ord", t.text)
	case kRq:
		if p.mode == modeText {
			return p.textChar(token{kind: tokChar, text: "'", pos: t.pos})
		}
		return atomv("attach(#h(0pt), t: prime)")
	}
	return texVal{skip: 1}
}

// emitFrac 处理分式与二项式：\dfrac、\tfrac 把里面的样式换成行间、行内。
func (p *texParser) emitFrac(c texCmd, t token) texVal {
	what := tokenShown(t)
	save := p.style
	switch c.payload {
	case "display", "dbinom":
		p.style = styleDisplay.frac()
	case "inline", "tbinom":
		p.style = styleText.frac()
	default:
		p.style = p.style.frac()
	}
	a := p.readOne(t, modeMath, what+" 的分子")
	b := p.readOne(t, modeMath, what+" 的分母")
	p.style = save
	fn := "frac"
	if c.payload == "binom" || c.payload == "dbinom" || c.payload == "tbinom" {
		fn = "binom"
	}
	inner := fn + "(" + argOf(a) + ", " + argOf(b) + ")"
	switch c.payload {
	case "display", "dbinom":
		return atomv("display(" + inner + ")")
	case "inline", "tbinom":
		return atomv("inline(" + inner + ")")
	}
	return atomv(inner)
}

// emitGenfrac 处理 \genfrac{左定界符}{右定界符}{线粗}{样式}{分子}{分母}。
func (p *texParser) emitGenfrac(t token) texVal {
	what := tokenShown(t)
	left := p.genfracDelim(t, what+" 的左定界符", texOpenDelims)
	right := p.genfracDelim(t, what+" 的右定界符", texCloseDelims)
	em, blank := p.readSize(t, true, what+" 的线粗")
	style := p.genfracStyle(t, what+" 的样式")
	save := p.style
	switch style {
	case 0:
		p.style = styleDisplay.frac()
	case 1:
		p.style = styleText.frac()
	case 2:
		p.style = styleScript.frac()
	case 3:
		p.style = styleScriptScript.frac()
	default:
		p.style = p.style.frac()
	}
	a := p.readOne(t, modeMath, what+" 的分子")
	b := p.readOne(t, modeMath, what+" 的分母")
	p.style = save
	if !blank && em != 0 {
		// 参数读完再判：内嵌 KaTeX读参数时发现的错要照样发现
		p.fail(t.pos, "Typst 不能指定分数线的粗细，自研暂不支持指定线粗的 "+what)
	}
	var inner string
	if em == 0 && !blank {
		inner = atopCode(a, b, save)
	} else {
		inner = "frac(" + argOf(a) + ", " + argOf(b) + ")"
	}
	switch style {
	case 0:
		inner = "display(" + inner + ")"
	case 1:
		inner = "inline(" + inner + ")"
	case 2:
		inner = "script(" + inner + ")"
	case 3:
		inner = "sscript(" + inner + ")"
	}
	if left != "" || right != "" {
		inner = "lr(" + left + " " + inner + " " + right + ")"
	}
	return atomv(inner)
}

// genfracDelim 读 \genfrac 的一个定界符参数：内容是单独一个定界符记号时才算定界符，其余都不显示。
func (p *texParser) genfracDelim(t token, what string, kind map[string]bool) string {
	v, single := p.readArg(t, modeMath, what)
	if single && kind[v.tok] {
		return texDelims[v.tok]
	}
	return ""
}

// genfracStyle 读 \genfrac 的样式参数：原文只能由字母、数字、正负号和小数点组成，其间的 \relax 不算。
// 数字 0 到 3 是样式，其余自动。
func (p *texParser) genfracStyle(t token, what string) int {
	text := strings.TrimSpace(strings.ReplaceAll(p.rawArg(t, what), `\relax`, ""))
	if text == "" {
		return -1
	}
	for _, r := range text {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '+' || r == '-' || r == '.') {
			p.red(t.pos, "现有引擎不接受 "+what+" 里的「"+string(r)+"」")
		}
	}
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || n < 0 || n > 3 || n != float64(int(n)) {
		return -1
	}
	return int(n)
}

// atopCode 是没有分数线的上下排法。分子、分母按分式的规则缩小一级。
func atopCode(a, b texVal, style texStyle) string {
	return "#math.mat((" + atopCell(a, style) + ",), (" + atopCell(b, style) + ",), delim: none, row-gap: 0em)"
}

func atopCell(v texVal, style texStyle) string {
	return "$ " + style.frac().wrap(argOf(v)) + " $"
}

// emitOperatorname 处理 \operatorname 一类：内容是一个函数名，正体排出，可以带上下标。
func (p *texParser) emitOperatorname(c texCmd, t token) texVal {
	p.skipSpaces()
	star := c.payload != "limits" && p.peekIs("*")
	if star {
		p.next()
	}
	raw := p.rawArg(t, tokenShown(t)+" 的内容")
	if operatornameHasMathStyle(raw) {
		v := p.subParse(raw, modeMath, p.style)
		code := strings.TrimSpace(v.code)
		if code == "" {
			return atomv("#h(0pt)")
		}
		op := texOp{code: `op(upright(` + code + `))`, ctrl: true, sticky: true, always: star || c.payload == "limits"}
		return texVal{code: op.code, atom: true, op: &op}
	}
	var name strings.Builder
	for i := 0; i < len(raw); {
		if raw[i] == '\\' {
			j := i + 1
			if j < len(raw) && isTeXLetter(raw[j]) {
				for j < len(raw) && isTeXLetter(raw[j]) {
					j++
				}
			} else if j < len(raw) {
				_, sz := utf8.DecodeRuneInString(raw[j:])
				j += sz
			}
			cmd := raw[i+1 : j]
			switch raw[i:j] {
			case `\ `, `\,`, `\;`, `\:`, `\!`, `\quad`, `\qquad`, `\enspace`:
				name.WriteString(" ")
			case `\relax`, `\mathrm`, `\textrm`, `\text`:
			default:
				if s, ok := katexSymbolMap[cmd]; ok && utf8.RuneCountInString(s.text) == 1 && !s.op {
					name.WriteString(s.text)
				} else if !katexMathSet[cmd] && len(cmd) > 0 && isTeXLetter(cmd[0]) {
					p.red(t.pos, "现有引擎没有定义 \\"+cmd)
				} else {
					p.fail(t.pos, "自研暂不支持 "+tokenShown(t)+" 里的 "+raw[i:j])
				}
			}
			i = j
			if i < len(raw) && raw[i] == ' ' && isTeXLetter(cmd[0]) {
				i++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(raw[i:])
		if r == '{' || r == '}' {
			i += size
			continue
		}
		if (r >= 0x80 && !unicode.IsLetter(r)) || strings.ContainsRune("$#&^_~%", r) {
			p.fail(t.pos, "自研暂不支持 "+tokenShown(t)+" 里的「"+string(r)+"」")
		}
		if r != ' ' && r != '\t' && r != '\n' {
			name.WriteRune(r)
		}
		i += size
	}
	if name.Len() == 0 {
		return atomv("#h(0pt)")
	}
	op := texOp{code: `op(` + typstString(name.String()) + `)`, ctrl: true, sticky: true, always: star || c.payload == "limits"}
	return texVal{code: op.code, atom: true, op: &op}
}

// operatornameHasMathStyle 检查 \operatorname 参数是否超出纯文本快速路径的能力范围
// （包含上下标 ^/_、非字母的非 ASCII 符号、快速路径未涵盖的 KaTeX 控制符号，或非常规文本/符号的合法命令）。
// 若超出，则转交数学解析器输出 op(upright(...))；普通纯文本算子继续走 op("...") 快速路径。
func operatornameHasMathStyle(raw string) bool {
	for i := 0; i < len(raw); {
		if raw[i] == '^' || raw[i] == '_' {
			return true
		}
		if raw[i] == '\\' {
			if i+1 >= len(raw) {
				i++
				continue
			}
			if !isTeXLetter(raw[i+1]) {
				_, sz := utf8.DecodeRuneInString(raw[i+1:])
				if sz == 1 {
					switch raw[i+1] {
					case '#', '%', '&', '$':
						return true
					}
				}
				i += 1 + sz
				continue
			}
			j := i + 1
			for j < len(raw) && isTeXLetter(raw[j]) {
				j++
			}
			cmd := raw[i+1 : j]
			switch cmd {
			case "quad", "qquad", "enspace", "relax", "mathrm", "textrm", "text":
				// 快速路径直接支持
			default:
				if s, ok := katexSymbolMap[cmd]; ok && utf8.RuneCountInString(s.text) == 1 && !s.op {
					// 快速路径可直接拼入字符串
				} else if katexMathSet[cmd] || katexTextSet[cmd] {
					return true
				}
			}
			i = j
			continue
		}
		r, sz := utf8.DecodeRuneInString(raw[i:])
		if r >= 0x80 && !unicode.IsLetter(r) {
			return true
		}
		i += sz
	}
	return false
}

// emitText 处理 \text 一类：内容按文本模式解析，可以套一层字体。
func (p *texParser) emitText(c texCmd, t token) texVal {
	face := c.payload
	if t.text == "emph" {
		p.titalic = !p.titalic
		if !p.titalic {
			face = ""
		}
	}
	saveCal := p.tcal
	switch t.text {
	case "textrm", "textnormal", "textsf", "texttt":
		p.tcal = false
	}
	v, _ := p.readArg(t, modeText, tokenShown(t)+" 的内容")
	p.tcal = saveCal
	if t.text == "emph" {
		p.titalic = !p.titalic
	}
	if v.code == "" {
		return texVal{group: true}
	}
	body := textFace(face, v)
	if p.mode == modeText {
		return p.textPiece(body)
	}
	if face == "" && !isString(body) {
		return texVal{code: "#(" + body + ")", atom: true, group: true}
	}
	return texVal{code: "#" + body, atom: face == "", group: true}
}

// textPiece 是文本模式下一个带格式的片段（代码层的表达式）。
func (p *texParser) textPiece(code string) texVal {
	return texVal{code: code, group: true}
}

// emitTextAccent 处理叠在字母上的重音。底是一个字符时把重音符号直接接在它后面，由字体合成；
// 底是几个字符时把重音加在整个底上（只有加在上面的重音能这样做）；底带格式时不支持。
func (p *texParser) emitTextAccent(c texCmd, t token) texVal {
	base, single := p.readArg(t, p.mode, tokenShown(t)+" 的底")
	cp, err := strconv.ParseInt(c.payload, 16, 32)
	if err != nil {
		p.fail(t.pos, "自研暂不支持 "+tokenShown(t))
	}
	markRune := string(rune(cp))
	markLit := `"\u{` + c.payload + `}"`
	// 底的文字：字符串字面量还原原文，单个记号取它显示出来的字符
	text := ""
	emptyBase := base.code == ""
	switch {
	case isString(base.code):
		single = false
		if s, ok := unescapeTypstString(base.code); ok {
			text = s
			if s == "" {
				emptyBase = true
			}
		}
	case single && base.sym != "":
		text = base.sym
	}
	below := c.payload == "0327"
	if p.mode == modeMath {
		switch {
		case emptyBase:
			return atomv("accent(#h(0pt), " + markLit + ")")
		case !below && single:
			return atomv("accent(" + base.code + ", " + markLit + ")")
		case utf8.RuneCountInString(text) == 1:
			return atomv(typstString(text + markRune))
		case !below && text != "":
			return atomv("accent(" + typstString(text) + ", " + markLit + ")")
		case !below:
			return atomv("accent(" + base.code + ", " + markLit + ")")
		}
	} else {
		switch {
		case emptyBase:
			return p.textPiece("$accent(#h(0pt), " + markLit + ")$")
		case utf8.RuneCountInString(text) == 1:
			return p.textPiece(typstString(text + markRune))
		case text != "" && !below:
			return p.textPiece("$ accent(" + typstString(text) + ", " + markLit + ") $")
		}
	}
	p.fail(t.pos, "自研暂不支持给这样的内容加 "+tokenShown(t))
	return texVal{}
}

// emitBox 处理方框、幻影、横线、删除线。
func (p *texParser) emitBox(c texCmd, t token) texVal {
	what := tokenShown(t)
	frame := func(x texVal, call string) texVal {
		if p.mode == modeText {
			return p.textPiece(call + textIn(x))
		}
		return atomv("#" + call + "[" + p.mathIn(x.code) + "]")
	}
	wrapCode := func(code string) texVal {
		if p.mode == modeText {
			return p.textPiece(code)
		}
		return atomv("#" + code)
	}
	contentOf := func(x texVal, readMode texMode) string {
		if readMode == modeText {
			return textIn(x)
		}
		return "[" + p.mathIn(x.code) + "]"
	}
	emitLap := func(align string, readMode texMode) texVal {
		x := p.readOne(t, readMode, what+" 的内容")
		if x.code == "" {
			return wrapCode("box(width: 0pt)[]")
		}
		inner := contentOf(x, readMode)
		var shift string
		switch align {
		case "l":
			shift = "move(dx: -w, box(width: w, b))"
		case "c":
			shift = "move(dx: -w / 2, box(width: w, b))"
		default:
			shift = "box(width: w, b)"
		}
		return wrapCode("context { let _fs = text.size; show math.equation: set text(size: _fs); let b = " + inner + "; let w = measure(b).width; box(width: 0pt, " + shift + ") }")
	}
	switch c.payload {
	case "boxed":
		save := p.style
		p.style = styleDisplay
		x := p.readOne(t, modeMath, what+" 的内容")
		p.style = save
		return wrapCode(`box(stroke: 0.06em, inset: 0.3em)[$ display(` + argOf(x) + `) $]`)
	case "fbox":
		x := p.readOne(t, modeText, what+" 的内容")
		return wrapCode(`box(stroke: 0.06em, inset: 0.3em)` + textIn(x))
	case "hbox":
		x := p.readOne(t, modeText, what+" 的内容")
		return wrapCode("box" + textIn(x))
	case "phantom":
		return frame(p.readOne(t, p.mode, what+" 的内容"), "hide")
	case "hphantom":
		x := p.readOne(t, p.mode, what+" 的内容")
		if x.code == "" {
			return wrapCode("box(width: 0pt, height: 0pt)[]")
		}
		return wrapCode("context { let _fs = text.size; show math.equation: set text(size: _fs); box(width: measure(" + contentOf(x, p.mode) + ").width, height: 0pt)[] }")
	case "vphantom":
		x := p.readOne(t, p.mode, what+" 的内容")
		return wrapCode("box(width: 0pt)[#hide" + contentOf(x, p.mode) + "]")
	case "llap":
		return emitLap("l", modeText)
	case "rlap":
		return emitLap("r", modeText)
	case "clap":
		return emitLap("c", modeText)
	case "mathllap":
		return emitLap("l", p.mode)
	case "mathrlap":
		return emitLap("r", p.mode)
	case "mathclap":
		return emitLap("c", p.mode)
	case "mathstrut":
		return wrapCode(`box(width: 0pt)[#hide[$\($]]`)
	case "smash":
		return p.emitSmash(t, what)
	case "textcircled":
		x := p.readOne(t, p.mode, what+" 的内容")
		if x.code == "" {
			return wrapCode(`box(baseline: 0.14em, circle(stroke: 0.045em, radius: 0.35em)[])`)
		}
		return wrapCode(`box(baseline: 0.14em, circle(stroke: 0.045em, inset: 0.08em)` + contentOf(x, p.mode) + `)`)
	case "vcenter":
		x := p.readOne(t, modeMath, what+" 的内容")
		return atomv(`#context { let _fs = text.size; show math.equation: set text(size: _fs); let b = ` + p.mathIn(x.code) + `; let sz = measure(b); box(baseline: 0.5 * sz.height - 0.25 * text.size, b) }`)
	case "rule":
		raise := 0.0
		if raw, ok := p.optionalRaw(t); ok {
			var okSize bool
			raise, _, okSize = texSize(raw)
			if !okSize {
				p.red(t.pos, "现有引擎不接受 "+what+" 的抬高量")
			}
		}
		w, _ := p.readSize(t, true, what+" 的宽度")
		h, _ := p.readSize(t, true, what+" 的高度")
		return wrapCode("box(width: " + emLength(w) + ", height: " + emLength(h) + ", fill: black, baseline: " + emLength(-raise) + ")[]")
	case "raisebox":
		em, _ := p.readSize(t, true, what+" 的位移")
		x := p.readOne(t, modeText, what+" 的内容")
		return wrapCode("box(baseline: " + emLength(-em) + ")" + textIn(x))
	case "cancel":
		x := p.readOne(t, modeMath, what+" 的内容")
		return atomv("cancel(" + argOf(x) + ")")
	case "bcancel":
		x := p.readOne(t, modeMath, what+" 的内容")
		return atomv("cancel(" + argOf(x) + ", inverted: #true)")
	case "xcancel":
		x := p.readOne(t, modeMath, what+" 的内容")
		return atomv("cancel(" + argOf(x) + ", cross: #true)")
	case "sout":
		x := p.readOne(t, modeMath, what+" 的内容")
		return atomv("cancel(" + argOf(x) + ", angle: #90deg)")
	case "phase":
		x := p.readOne(t, modeMath, what+" 的内容")
		return atomv(`#context { let _fs = text.size; show math.equation: set text(size: _fs); let inner = box(inset: (left: 0.08em, right: 0.06em, bottom: 0.08em, top: 0.04em))[` + p.mathIn(x.code) + `]; let sz = measure(inner); let dx = 0.42 * sz.height; let st = 0.055 * text.size + text.fill; box(baseline: 0.08em, width: dx + sz.width, height: sz.height, { place(left + bottom, line(start: (0pt, 0pt), end: (dx, -sz.height), stroke: st)); place(left + bottom, line(start: (0pt, 0pt), end: (dx + sz.width, 0pt), stroke: st)); place(left + bottom, dx: dx, inner) }) }`)
	case "angl":
		x := p.readOne(t, modeText, what+" 的内容")
		return atomv(`#box(stroke: (top: 0.05em, right: 0.05em), inset: (top: 0.14em, right: 0.18em, left: 0.04em, bottom: 0.04em))` + textIn(x))
	case "angln":
		return atomv(`#box(stroke: (top: 0.05em, right: 0.05em), inset: (top: 0.14em, right: 0.18em, left: 0.04em, bottom: 0.04em))[#("n")]`)
	}
	p.fail(t.pos, "自研暂不支持 "+what)
	return texVal{}
}

// emitColor 处理 \textcolor、色名命令、\colorbox、\fcolorbox。
func (p *texParser) emitColor(c texCmd, t token) texVal {
	what := tokenShown(t)
	css, border := katexColorHex[t.text], ""
	switch c.payload {
	case "fbox":
		border = p.readColor(t)
		css = p.readColor(t)
	case "text", "box":
		css = p.readColor(t)
	}
	argMode := p.mode
	if c.payload == "box" || c.payload == "fbox" {
		argMode = modeText
	}
	body := p.readOne(t, argMode, what+" 的内容")
	if c.payload == "box" || c.payload == "fbox" {
		call := `box(fill: rgb("` + css + `")`
		if c.payload == "fbox" {
			call += `, stroke: 0.06em + rgb("` + border + `")`
		}
		code := call + `, inset: 0.3em)` + textIn(body)
		if p.mode == modeText {
			return p.textPiece(code)
		}
		return atomv("#" + code)
	}
	if p.mode == modeText {
		return p.textPiece(`text(fill: rgb("` + css + `"))` + textIn(body))
	}
	return atomv(`#text(fill: rgb("` + css + `"))[` + p.mathIn(body.code) + `]`)
}

// readColor 读一个颜色参数并折成 #rrggbb。
func (p *texParser) readColor(t token) string {
	raw := p.rawArg(t, tokenShown(t)+" 的颜色")
	css, state := texColor(raw)
	switch state {
	case texColorInvalid:
		p.red(t.pos, "现有引擎不接受颜色「"+raw+"」")
	case texColorUnknown:
		p.fail(t.pos, "自研无法确定色名「"+raw+"」显示成什么")
	}
	return css
}

// readSize 读一个长度参数，折成 em。
// 加花括号时读取原样文本；未加花括号时逐个记号收集（空未加花括号参数一律报错）。
// blankOK 为 false 时空长度报错。
func (p *texParser) readSize(t token, blankOK bool, what string) (float64, bool) {
	p.skipSpaces()
	text := ""
	braced := p.peekIs("{")
	if braced {
		p.next()
		text = p.rawBody("}")
	} else {
		for {
			tk := p.peek()
			if tk.kind == tokEOF {
				break
			}
			piece := tk.text
			if tk.kind == tokCtrl {
				piece = "\\" + tk.text
			}
			if !texBareSizePattern.MatchString(text + piece) {
				break
			}
			text += piece
			p.next()
		}
	}
	em, blank, ok := texSize(text)
	if !ok || (blank && (!blankOK || !braced)) {
		p.red(t.pos, "现有引擎不接受 "+what+" 的长度「"+text+"」")
	}
	return em, blank
}

// readDelim 读 \left、\big 一类后面的定界符：只能是一个定界符记号。
func (p *texParser) readDelim(t token, what string) string {
	p.skipSpaces()
	for p.expandIfBraket() {
		p.skipSpaces()
	}
	tk := p.peek()
	if tk.kind == tokEOF || isChar(tk, "{") || isChar(tk, "}") {
		p.red(t.pos, what+" 后面缺少定界符")
	}
	if tk.kind == tokCtrl && (texInternal[tk.text] || isBareRejected(tk.text)) {
		p.red(tk.pos, "现有引擎不接受把 "+tokenShown(tk)+" 当 "+what+" 的定界符")
	}
	code, ok := texDelims[tk.text]
	if !ok {
		p.red(tk.pos, "现有引擎不接受把 "+tokenShown(tk)+" 当 "+what+" 的定界符")
	}
	p.next()
	return code
}

// emitLeft 处理 \left … \right。
func (p *texParser) emitLeft(t token) texVal {
	left := p.readDelim(t, "\\left")
	p.left++
	body := p.parseExpr(false)
	p.left--
	p.skipSpaces()
	if !isCtrl(p.peek(), "right") {
		p.red(t.pos, "\\left 没有配对的 \\right")
	}
	p.next()
	right := p.readDelim(t, "\\right")
	if body.code == "" {
		body = texVal{code: "#h(0pt)"}
	}
	return atomv("lr(" + left + " " + body.code + " " + right + ")")
}

// emitTag 处理 \tag 与 \tag*：内容按文本模式解析。
func (p *texParser) emitTag(t token) texVal {
	if !p.display {
		p.red(t.pos, "\\tag 只能用在行间公式里")
	}
	p.skipSpaces()
	star := p.peekIs("*")
	if star {
		p.next()
	}
	raw := p.rawArg(t, "\\tag 的内容")
	body := p.subParse(raw, modeText, p.style)
	if p.tag.set {
		p.red(t.pos, "一条公式（或者一行）里写了两个 \\tag")
	}
	p.tag = texTagState{set: true, starred: star, code: body.code, inEnv: p.env > 0}
	return texVal{skip: 1}
}

// emitMod 处理 \bmod、\pmod、\pod、\mod。
func (p *texParser) emitMod(c texCmd, t token) texVal {
	if c.payload == "bmod" {
		return atomv(`#h(0.1667em) #math.class("binary", $upright(m o d)$) #h(0.1667em)`)
	}
	x := p.readOne(t, modeMath, tokenShown(t)+" 的内容")
	lead := "1em"
	if p.style != styleDisplay {
		lead = "0.4444em"
		if c.payload == "mod" {
			lead = "0.6667em"
		}
	}
	switch c.payload {
	case "pod":
		return atomv(`#h(` + lead + `) \( ` + argOf(x) + ` \)`)
	case "pmod":
		return atomv(`#h(` + lead + `) \( upright(m o d) #h(0.3333em) ` + argOf(x) + ` \)`)
	default:
		return atomv(`#h(` + lead + `) upright(m o d) #h(0.1667em) ` + argOf(x))
	}
}

// emitNot 处理 \not：内嵌 KaTeX在下一个对象上叠一个斜线。
func (p *texParser) emitNot(t token) texVal {
	for {
		p.skipSpaces()
		if p.expandIfBraket() {
			continue
		}
		tk := p.peek()
		if tk.kind == tokEOF || atEndToken(tk) || isRowBreak(tk) {
			// 末尾单独一个 \not：内嵌 KaTeX排成一个斜线
			return atomv(`#"\u{338}"`)
		}
		if tk.kind == tokCtrl && texInternal[tk.text] {
			p.next()
			continue
		}
		v := p.parseGroup()
		if v.skip == 1 {
			continue
		}
		if v.skip != 0 {
			p.fail(tk.pos, "自研不支持把 "+tokenShown(tk)+" 接在 \\not 后面")
		}
		switch {
		case v.sym == "":
			if v.code == "" {
				return texVal{skip: 1}
			}
			return atomv(`#("\u{338}" + ` + p.mathIn(v.code) + `)`)
		case katexNotMap[v.sym] != "":
			return p.leaf(katexNotMap[v.sym], "normal", v.cls)
		}
		return atomv("cancel(" + v.code + ")")
	}
}

// emitRedName 处理 \href 一类：内嵌 KaTeX不信任这些写法，只把命令名用红色排出来，参数丢掉。
func (p *texParser) emitRedName(c texCmd, t token) texVal {
	what := tokenShown(t)
	switch c.payload {
	case "href", "attr":
		p.rawArg(t, what+" 的第一个参数")
		p.readOne(t, p.mode, what+" 的内容")
	case "url":
		p.rawArg(t, what+" 的地址")
	case "data":
		for _, kv := range strings.Split(p.rawArg(t, what+" 的属性"), ",") {
			if strings.Count(kv, "=") != 1 {
				p.red(t.pos, "现有引擎不接受 "+what+" 的属性「"+kv+"」")
			}
		}
		p.readOne(t, p.mode, what+" 的内容")
	case "image":
		if raw, ok := p.optionalRaw(t); ok {
			for _, entry := range strings.Split(raw, ",") {
				parts := strings.Split(entry, "=")
				if len(parts) != 2 {
					continue
				}
				key := strings.TrimSpace(parts[0])
				val := strings.TrimSpace(parts[1])
				switch key {
				case "alt":
				case "width", "height", "totalheight":
					if !validImageSize(val) {
						p.red(t.pos, "现有引擎不接受 "+what+" 的尺寸「"+val+"」")
					}
				default:
					p.red(t.pos, "现有引擎不接受 "+what+" 的属性「"+parts[0]+"」")
				}
			}
		}
		p.rawArg(t, what+" 的文件")
	}
	code := `text(fill: rgb("#cc0000"))[#` + typstString("\\"+t.text) + `]`
	if p.mode == modeText {
		return p.textPiece(code)
	}
	return atomv("#" + code)
}

// texCtrlSpace：控制符号形式的间距 → em 数。
var texCtrlSpace = map[string]float64{
	",": 3.0 / 18, ":": 4.0 / 18, ">": 4.0 / 18, ";": 5.0 / 18, "!": -3.0 / 18, " ": 0.3333,
}

// texMarkNames：文字排法里的重音命令 → 重音的组合符号（十六进制码位）。
var texMarkNames = map[string]string{"c": "0327", "H": "030b", "u": "0306", "v": "030c", "r": "030a"}

// texCtrlAccent：控制符号形式的重音命令 → 重音的组合符号（十六进制码位）。
var texCtrlAccent = map[string]string{"'": "0301", "`": "0300", "^": "0302", `"`: "0308", "~": "0303", "=": "0304", ".": "0307"}

// ctrlSym 处理单个字符的控制序列。
func (p *texParser) ctrlSym(t token, ch string) texVal {
	if em, ok := texCtrlSpace[ch]; ok {
		if p.mode == modeText {
			return p.textPiece("h(" + emLength(em) + ")")
		}
		return texVal{code: "#h(" + emLength(em) + ")", blank: true}
	}
	if mark, ok := texCtrlAccent[ch]; ok {
		if p.mode == modeMath {
			x := p.readOne(t, modeMath, tokenShown(t)+" 的底")
			return atomv("accent(" + argOf(x) + ", \\u{" + mark + "})")
		}
		return p.emitTextAccent(texCmd{kind: kTextAccent, payload: mark}, t)
	}
	switch ch {
	case "(":
		if p.mode == modeText {
			return p.nestedMath(t, ")")
		}
		p.red(t.pos, "现有引擎不允许在数学公式里用 \\"+ch)
	case ")", "]":
		if p.mode == modeText {
			p.red(t.pos, "现有引擎要求 \\( 与 \\) 成对出现")
		}
		p.red(t.pos, "现有引擎不允许在数学公式里用 \\"+ch)
	case "|":
		if p.mode == modeText {
			p.red(t.pos, "现有引擎没有定义 "+tokenShown(t))
		}
		return p.namedLeaf("∥", "", "ord", ch)
	}
	if p.mode == modeText {
		return texVal{text: p.textFlush().text + ch, hold: true}
	}
	return p.namedLeaf(ch, "normal", texCharClass[ch], ch)
}

// fmtFloat 将浮点数格式化为紧凑十进制字符串（无尾随零）。
func fmtFloat(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

func fmtRatio(v float64) string {
	s := strconv.FormatFloat(v, 'f', 6, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

// readOptionalTokens 读取可选参数 [...] 内的原始记号切片（保持花括号平衡），不压平为字符串。
func (p *texParser) readOptionalTokens() ([]token, bool) {
	p.skipSpaces()
	if !p.peekIs("[") {
		return nil, false
	}
	p.next()
	var toks []token
	depth := 0
	for {
		t := p.peek()
		if t.kind == tokEOF {
			p.red(t.pos, "参数没有用 ] 结束")
		}
		p.next()
		if isChar(t, "{") {
			depth++
		} else if isChar(t, "}") {
			if depth == 0 {
				p.red(t.pos, "多出的「}」")
			}
			depth--
		} else if isChar(t, "]") && depth == 0 {
			return toks, true
		}
		toks = append(toks, t)
	}
}

// parseSmashOpt 按 KaTeX 0.16.22 的 smash handler 精确解析 [...]：
// 在当前 p.mode 下真正解析所有节点（未定义命令走 Red，未审计宏原语走 Unsupported），
// 仅当全部顶层有效节点都是裸字符 't' 或 'b' 时置位；遇到任意其它节点（如 \text{t}、a、文本空格、t^2）
// 立即将双边标志清零，但继续解析剩余记号以完成错误与宏审计。
func (p *texParser) parseSmashOpt(cmd token, optToks []token) (smashTop, smashBot bool) {
	if len(optToks) >= 2 && isChar(optToks[0], "{") && isChar(optToks[len(optToks)-1], "}") {
		optToks = optToks[1 : len(optToks)-1]
	}
	buf := make([]token, len(optToks)+1)
	copy(buf, optToks)
	buf[len(optToks)] = token{kind: tokEOF, pos: cmd.pos}

	save := *p
	p.toks, p.i = buf, 0
	p.groups++
	p.noCr = 0
	p.run = texTextRun{}

	badOpt := false
	for {
		if p.mode == modeText {
			if p.peek().kind == tokSpace {
				for p.peek().kind == tokSpace {
					p.next()
				}
				_ = p.textFlush()
				smashTop, smashBot, badOpt = false, false, true
				continue
			}
		} else {
			p.skipSpaces()
		}
		if p.expandIfBraket() {
			continue
		}
		cur := p.peek()
		if cur.kind == tokEOF {
			break
		}
		if atEndToken(cur) {
			p.red(cur.pos, "多出的「"+tokenShown(cur)+"」")
		}
		hadRun := p.run.kind != 0
		tokStart := p.i
		v := p.parseAtom()
		tokEnd := p.i
		if v.skip == 1 {
			continue
		}
		if !badOpt {
			var ch string
			if p.mode == modeMath {
				if cur.kind == tokChar && (cur.text == "t" || cur.text == "b") &&
					!v.group && v.skip == 0 && v.tok == cur.text && !cdHasScriptToken(p.toks[tokStart+1:tokEnd]) {
					ch = cur.text
				}
			} else {
				if !hadRun && p.run.kind == 0 && cur.kind == tokChar && (cur.text == "t" || cur.text == "b") &&
					!v.group && v.skip == 0 && v.code == "" && v.text == cur.text {
					ch = cur.text
				}
			}
			switch ch {
			case "t":
				smashTop = true
			case "b":
				smashBot = true
			default:
				smashTop, smashBot, badOpt = false, false, true
			}
		}
	}
	tag, rowNo := p.tag, p.rowNo
	*p = save
	p.tag, p.rowNo = tag, rowNo
	return smashTop, smashBot
}

func smashBoxExpr(smashTop, smashBot bool) string {
	switch {
	case smashTop && smashBot:
		return "box(width: sz.width, height: 0pt, baseline: 0pt, place(bottom + left, dy: desc - calc.max(0pt, asc - sz.height), b))"
	case smashTop:
		return "box(width: sz.width, height: desc, baseline: desc, place(bottom + left, dy: -calc.max(0pt, asc - sz.height), b))"
	default:
		return "box(width: sz.width, height: asc, baseline: 0pt, place(bottom + left, dy: desc - calc.max(0pt, asc - sz.height), b))"
	}
}

func (p *texParser) emitSmash(t token, what string) texVal {
	smashTop, smashBot := true, true
	if optToks, ok := p.readOptionalTokens(); ok {
		smashTop, smashBot = p.parseSmashOpt(t, optToks)
	}
	x := p.readOne(t, p.mode, what+" 的内容")
	if !smashTop && !smashBot {
		if p.mode == modeText {
			if x.code == "" {
				return texVal{group: true}
			}
			return p.textPiece(x.code)
		}
		return atomv(argOf(x))
	}
	if x.code == "" {
		empty := "box(width: 0pt, height: 0pt, baseline: 0pt)[]"
		if p.mode == modeText {
			return p.textPiece(empty)
		}
		return atomv("#" + empty)
	}
	boxExpr := smashBoxExpr(smashTop, smashBot)
	if p.mode == modeText {
		code := `context { let _fs = text.size; show math.equation: set text(size: _fs); ` +
			`let b = text(top-edge: "bounds", bottom-edge: "bounds")` + textIn(x) + `; ` +
			`let sz = measure($ #b $); let p = sz.height + 100pt; ` +
			`let asc = calc.max(0pt, measure($ #b #box(height: p, baseline: p)[] $).height - p); ` +
			`let desc = calc.max(0pt, measure($ #b #box(height: p, baseline: 0pt)[] $).height - p); ` +
			boxExpr + ` }`
		return p.textPiece(code)
	}
	wrapped := p.style.wrap(argOf(x))
	code := `#context { let _fs = text.size; show math.equation: set text(size: _fs); ` +
		`let b = $ ` + wrapped + ` $; let sz = measure(b); let p = sz.height + 100pt; ` +
		`let asc = calc.max(0pt, measure($ ` + wrapped + ` #box(height: p, baseline: p)[] $).height - p); ` +
		`let desc = calc.max(0pt, measure($ ` + wrapped + ` #box(height: p, baseline: 0pt)[] $).height - p); ` +
		boxExpr + ` }`
	return atomv(code)
}

// arrowCode 生成自包含的 Typst 伸展箭头代码：同时测量上、下标签宽度并按当前数学样式缩放最小宽度与箭杆。
func arrowCode(spec texArrowSpec, above, below string, style texStyle) string {
	labelStyle := style.script()
	var b strings.Builder
	b.WriteString("#context { let _fs = text.size; show math.equation: set text(size: _fs); let _u = " + fmtFloat(style.scale()) + " * text.size; ")
	if above != "" {
		b.WriteString("let ta = $ " + labelStyle.wrap(above) + " $; ")
	}
	if below != "" {
		b.WriteString("let tb = $ " + labelStyle.wrap(below) + " $; ")
	}
	widthExpr := fmtFloat(spec.minEm) + " * _u"
	switch {
	case above != "" && below != "":
		widthExpr = "calc.max(" + widthExpr + ", calc.max(measure(ta).width, measure(tb).width) + 0.9 * _u)"
	case above != "":
		widthExpr = "calc.max(" + widthExpr + ", measure(ta).width + 0.9 * _u)"
	case below != "":
		widthExpr = "calc.max(" + widthExpr + ", measure(tb).width + 0.9 * _u)"
	}
	b.WriteString("let w = " + widthExpr + "; ")
	if spec.dual {
		topExpr := style.wrap("#math.stretch(" + spec.topSym + ", size: w * " + fmtFloat(spec.topFrac) + ")")
		botExpr := style.wrap("#math.stretch(" + spec.botSym + ", size: w * " + fmtFloat(spec.botFrac) + ")")
		b.WriteString("let body = box(baseline: 50% - 0.25 * _u, stack(dir: ttb, spacing: " + fmtFloat(spec.gapEm) + " * _u, ")
		b.WriteString("box(width: w, align(center, $ " + topExpr + " $)), ")
		b.WriteString("box(width: w, align(center, $ " + botExpr + " $)))); ")
	} else {
		b.WriteString("let body = $ " + style.wrap("#math.stretch("+spec.sym+", size: w)") + " $; ")
	}
	var att []string
	if above != "" {
		att = append(att, "t: ta")
	}
	if below != "" {
		att = append(att, "b: tb")
	}
	if len(att) == 0 {
		b.WriteString(`math.class("relation", body) }`)
	} else {
		b.WriteString(`math.class("relation", math.attach(math.limits(body), ` + strings.Join(att, ", ") + `)) }`)
	}
	return b.String()
}

func (p *texParser) emitArrow(name string, t token) texVal {
	spec := texArrows[name]
	what := tokenShown(t)
	labelStyle := p.style.script()
	below := ""
	if raw, ok := p.optionalRaw(t); ok {
		below = p.subParse(raw, modeMath, labelStyle).code
	}
	save := p.style
	p.style = labelStyle
	above := p.readOne(t, modeMath, what+" 的内容").code
	p.style = save
	return atomv(arrowCode(spec, above, below, p.style))
}

func stretchDecoCode(spec texDecoSpec, baseExpr string, style texStyle) string {
	slot := "t"
	if spec.below {
		slot = "b"
	}
	var b strings.Builder
	b.WriteString("#context { let _fs = text.size; show math.equation: set text(size: _fs); let _u = " + fmtFloat(style.scale()) + " * text.size; let base = " + baseExpr + "; ")
	switch spec.kind {
	case "segment":
		b.WriteString("let w = calc.max(0.888 * _u, measure(base).width); ")
		b.WriteString("let h = 0.24 * _u; let st = 0.05 * _u + text.fill; ")
		b.WriteString("let mark = box(width: w, height: h, { ")
		b.WriteString("place(horizon, line(length: w, stroke: st)); ")
		b.WriteString("place(left + top, line(angle: 90deg, length: h, stroke: st)); ")
		b.WriteString("place(right + top, line(angle: 90deg, length: h, stroke: st)); }); ")
	case "utilde":
		b.WriteString("let w = calc.max(0.8 * _u, measure(base).width); ")
		b.WriteString("let h = 0.22 * _u; let st = 0.055 * _u + text.fill; ")
		b.WriteString("let mark = box(width: w, height: h, curve(stroke: st, ")
		b.WriteString("curve.move((0pt, h * 0.7)), ")
		b.WriteString("curve.cubic((w * 0.30, -h * 0.25), (w * 0.70, h * 1.65), (w, h * 0.3)))); ")
	default:
		b.WriteString("let w = calc.max(0.888 * _u, measure(base).width); ")
		stretched := style.wrap("#math.stretch(" + spec.sym + ", size: w)")
		if spec.below {
			b.WriteString("let mark = box(inset: (top: -0.06 * _u), $ " + stretched + " $); ")
		} else {
			b.WriteString("let mark = box(inset: (bottom: -0.06 * _u), $ " + stretched + " $); ")
		}
	}
	b.WriteString("math.attach(math.limits(base), " + slot + ": mark) }")
	return b.String()
}

func (p *texParser) emitDeco(name string, t token) texVal {
	spec := texDecos[name]
	x := p.readOne(t, modeMath, tokenShown(t)+" 的内容")
	baseExpr := "$ " + p.style.wrap(argOf(x)) + " $"
	return atomv(stretchDecoCode(spec, baseExpr, p.style))
}

// emitLimitOp 处理 \varlimsup、\varliminf、\varinjlim、\varprojlim、\plim。
// 前四个按 KaTeX 展开为 \operatorname*{...}（sticky=true, always=true），
// \plim 展开为 \mathop{\operatorname{plim}}\limits（limits=true, always=true, sticky=false）。
func emitLimitOp(name string, style texStyle) texVal {
	switch name {
	case "varlimsup":
		op := texOp{code: "op(overline(upright(l i m)))", ctrl: true, sticky: true, always: true}
		return texVal{code: op.code, atom: true, op: &op}
	case "varliminf":
		op := texOp{code: "op(underline(upright(l i m)))", ctrl: true, sticky: true, always: true}
		return texVal{code: op.code, atom: true, op: &op}
	case "varinjlim":
		inner := stretchDecoCode(texDecos["underrightarrow"], "$ "+style.wrap("upright(l i m)")+" $", style)
		op := texOp{code: "op(" + inner + ")", ctrl: true, sticky: true, always: true}
		return texVal{code: op.code, atom: true, op: &op}
	case "varprojlim":
		inner := stretchDecoCode(texDecos["underleftarrow"], "$ "+style.wrap("upright(l i m)")+" $", style)
		op := texOp{code: "op(" + inner + ")", ctrl: true, sticky: true, always: true}
		return texVal{code: op.code, atom: true, op: &op}
	default: // plim
		op := texOp{code: `op("plim")`, ctrl: true, limits: true, always: true}
		return texVal{code: op.code, atom: true, op: &op}
	}
}

// texCharClass 是几个有结构含义的原始字符在内嵌 KaTeX里的间距类别。
var texCharClass = map[string]string{"{": "open", "}": "close"}
