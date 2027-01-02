package typstconv

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/colornames"
)

// 生成表的查找结构，在包初始化时建一次。
var (
	katexMathSet            = setOf(katexMathNames)
	katexTextSet            = setOf(katexTextNames)
	katexNoBareSet          = setOf(katexNoBareNames)
	katexArgRejectSet       = setOf(katexArgRejected)
	katexEnvArgs            = map[string]string{}
	katexSymbolMap          = map[string]katexSymbol{}
	katexCharMap            = map[string]katexChar{}
	katexTextSymbolMap      = map[string]string{}
	katexNotMap             = map[string]string{}
	katexRawAccentMap       = map[string]katexRawAccent{}
	katexRawMathRejectedSet = setOf(katexRawMathRejected)
	katexRawTextRejectedSet = setOf(katexRawTextRejected)
	katexRawTextCharMap     = map[string]katexRawTextChar{}
	katexScriptCharMap      = map[string]katexScriptChar{}
)

func init() {
	for _, e := range katexEnvironments {
		katexEnvArgs[e.name] = e.args
	}
	for _, s := range katexSymbols {
		katexSymbolMap[s.name] = s
	}
	for _, c := range katexChars {
		katexCharMap[c.char] = c
	}
	for _, s := range katexTextSymbols {
		katexTextSymbolMap[s.name] = s.text
	}
	for _, n := range katexNotForms {
		katexNotMap[n.base] = n.text
	}
	for _, a := range katexRawAccents {
		katexRawAccentMap[a.char] = a
	}
	for _, c := range katexRawTextChars {
		katexRawTextCharMap[c.char] = c
	}
	for _, c := range katexScriptChars {
		katexScriptCharMap[c.char] = c
	}
}

func setOf(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// typstString 生成一个 Typst 字符串字面量，内容按文字原样显示。
func typstString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			if unicode.IsControl(r) {
				b.WriteByte(' ')
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// unescapeTypstString 把 typstString 生成的字面量还原回原文，供邻接字符串拼接与文本重音叠加复用。
func unescapeTypstString(code string) (string, bool) {
	if !isString(code) {
		return "", false
	}
	inner := code[1 : len(code)-1]
	if !strings.ContainsRune(inner, '\\') {
		return inner, true
	}
	var b strings.Builder
	for i := 0; i < len(inner); {
		if inner[i] != '\\' || i+1 >= len(inner) {
			r, sz := utf8.DecodeRuneInString(inner[i:])
			b.WriteRune(r)
			i += sz
			continue
		}
		esc := inner[i+1]
		switch esc {
		case '"', '\\':
			b.WriteByte(esc)
			i += 2
		case 'n':
			b.WriteByte('\n')
			i += 2
		case 'r':
			b.WriteByte('\r')
			i += 2
		case 't':
			b.WriteByte('\t')
			i += 2
		case 'u':
			if i+3 < len(inner) && inner[i+2] == '{' {
				if end := strings.IndexByte(inner[i+3:], '}'); end > 0 {
					if cp, err := strconv.ParseInt(inner[i+3:i+3+end], 16, 32); err == nil {
						b.WriteRune(rune(cp))
						i += 4 + end
						continue
					}
				}
			}
			b.WriteByte('\\')
			i++
		default:
			b.WriteByte(esc)
			i += 2
		}
	}
	return b.String(), true
}

// typstAtom 把一个字符写成 Typst 数学里的单个记号。会参与数学语法的字符加反斜杠转义；
// 成对时会自动变高的定界符也转义（要变高的由 lr() 负责）；逗号与分号用不会充当参数分隔符的写法；
// 根号是函数、撇号会自动并进上标，这两个按文字显示。
func typstAtom(ch string) string {
	switch ch {
	case "_", "#", "$", "&", "/", "@", "^", "{", "}", "%", "\\":
		return "\\" + ch
	case "(", ")", "[", "]", "|":
		return "\\" + ch
	case `"`:
		return `\"`
	case ",":
		return "comma"
	case ";":
		return `\;`
	case "‖", "⟨", "⟩", "⌈", "⌉", "⌊", "⌋", "⟮", "⟯", "⎰", "⎱", "⟦", "⟧", "〈", "〉":
		return "\\" + ch
	case "√", "′", "″", "‴", "‵", "‶", "‷":
		return typstString(ch)
	default:
		return ch
	}
}

// typstClass 是内嵌 KaTeX的间距类别在 Typst 里的名字。函数名交给 op()，普通记号留给 Typst 自己判断。
func typstClass(cls string) string {
	switch cls {
	case "rel":
		return "relation"
	case "bin":
		return "binary"
	case "open":
		return "opening"
	case "close":
		return "closing"
	case "punct":
		return "punctuation"
	case "inner":
		// inner 的间距是「自己两侧不留空，但后面的关系符、二元运算符前留空」，Typst 没有这一类
		return "normal"
	}
	return ""
}

// withClass 给一个记号套上它在内嵌 KaTeX里的间距类别。字母、数字与 Typst 的默认规则一致，不必套；
// 由单个字符构成的定界符也不必套。竖线 | / ‖ 在 Typst 里默认是 fence 类（会带定界符间距），
// 当 KaTeX 判为 ord（如 |x|、\|x\|）时必须显式套 normal 类别以还原紧凑间距。
func withClass(code, text, cls string, class int) string {
	c := typstClass(cls)
	if c == "" && cls == "ord" && (text == "|" || text == "‖") {
		c = "normal"
	}
	if c == "" || (cls == "ord" && class != leafOther) || (len(text) == 1 && strings.ContainsAny(text, "()[]{}")) {
		return code
	}
	return `#math.class("` + c + `", $ ` + code + ` $)`
}

// mathVariantFont 是 MathML 的 mathvariant 与 Typst 数学字体函数的对应，由内到外。
// 只有用在本身就是正体的记号上时才直接套；用在默认斜体的字母上要先正过来，见 texFontWrap。
var mathVariantFont = map[string][]string{
	"bold":                   {"upright", "bold"},
	"bold-italic":            {"bold"},
	"double-struck":          {"bb"},
	"fraktur":                {"upright", "frak"},
	"monospace":              {"upright", "mono"},
	"sans-serif":             {"upright", "sans"},
	"sans-serif-italic":      {"upright", "sans", "italic"},
	"sans-serif-bold-italic": {"upright", "sans", "italic", "bold"},
	"script":                 {"upright", "scr"},
	"bold-script":            {"upright", "scr", "bold"},
	"bold-fraktur":           {"upright", "frak", "bold"},
	"sans-serif-bold":        {"upright", "sans", "bold"},
}

func wrapAll(code string, font []string) string {
	for i := len(font) - 1; i >= 0; i-- {
		code = font[i] + "(" + code + ")"
	}
	return code
}

// allLetters 报告 text 是否全由字母组成。
func allLetters(text string) bool {
	for _, r := range text {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return text != ""
}

// symbolCode 是一个 KaTeX 符号在 Typst 里的写法，不含间距类别。variant 是 MathML 的 mathvariant：
// normal 的字母要正体；几个字母并排的记号（如 \KaTeX）也是正体；由几个字符拼成的记号逐个写出，
// 并且都不参与数学间距，否则 Typst 会在中间加空。
func symbolCode(text, variant string) string {
	single := utf8.RuneCountInString(text) == 1
	switch {
	case variant == "normal" && allLetters(text):
		return uprightCode(text)
	case variant == "normal":
		if single {
			return typstAtom(text)
		}
		return tightAtoms(text)
	case variant == "" && allLetters(text) && !single:
		return uprightCode(text)
	case variant != "" && allLetters(text):
		return wrapAll(uprightCode(text), mathVariantFont[variant])
	}
	if single {
		return typstAtom(text)
	}
	return tightAtoms(text)
}

func uprightCode(text string) string {
	return "upright(" + strings.Join(typstAtoms(text), " ") + ")"
}

func typstAtoms(text string) []string {
	parts := make([]string, 0, utf8.RuneCountInString(text))
	for _, ch := range text {
		parts = append(parts, typstAtom(string(ch)))
	}
	return parts
}

func tightAtoms(text string) string {
	var b strings.Builder
	for _, a := range typstAtoms(text) {
		b.WriteString(`#math.class("normal", $`)
		b.WriteString(a)
		b.WriteString(`$)`)
	}
	return b.String()
}

// texColorPattern 与内嵌 KaTeX接受的颜色写法一致：带井号的三位、可带可不带井号的六位十六进制，或者一串字母（不区分大小写）。
var texColorPattern = regexp.MustCompile(`^(?i)(#[a-f0-9]{3}|#?[a-f0-9]{6}|[a-z]+)$`)

// 颜色写法的三种结果。
const (
	texColorInvalid = iota // 写法无效，内嵌 KaTeX会报错
	texColorOK             // 可用
	texColorUnknown        // 写法有效，但色名自研无法确定显示成什么
)

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return s != ""
}

// texColor 把颜色写法折成 #rrggbb。内嵌 KaTeX只检查写法，色名交给浏览器解释；
// 所以不在 CSS 色名表里的名字，自研无法确定显示成什么。
func texColor(raw string) (string, int) {
	if !texColorPattern.MatchString(raw) {
		return "", texColorInvalid
	}
	hex := strings.TrimPrefix(raw, "#")
	if strings.HasPrefix(raw, "#") || (len(hex) == 6 && isHex(hex)) {
		// 不带井号的六位十六进制，内嵌 KaTeX按十六进制处理；三位十六进制按位重复展开
		if len(hex) == 3 {
			hex = hex[:1] + hex[:1] + hex[1:2] + hex[1:2] + hex[2:] + hex[2:]
		}
		return "#" + strings.ToLower(hex), texColorOK
	}
	c, ok := colornames.Map[strings.ToLower(raw)]
	if !ok {
		return "", texColorUnknown
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B), texColorOK
}

// texUnitEm 是内嵌 KaTeX认可的长度单位与折成的 em 数（与内嵌 KaTeX 长度换算表一致）。
var texUnitEm = map[string]float64{
	"em": 1, "ex": 0.431, "mu": 1.0 / 18,
	"pt": 0.1, "bp": 803.0 / 8000, "px": 803.0 / 8000, "pc": 1.2,
	"dd": 1238.0 / 11570, "cc": 14856.0 / 11570, "nd": 685.0 / 6420, "nc": 1370.0 / 1070,
	"sp": 1.0 / 655360,
	"mm": 7227.0 / 25400, "cm": 7227.0 / 2540, "in": 7.227,
}

// texSizePattern 是内嵌 KaTeX检查长度用的式子。它不带起止锚点，所以「1em 其余」按 1em 算。
var texSizePattern = regexp.MustCompile(`([-+]?) *(\d+(?:\.\d*)?|\.\d+) *([a-z]{2})`)

// texBareSizePattern 是 \kern、\hskip 这类不加花括号时，内嵌 KaTeX逐个记号收集的式子。
var texBareSizePattern = regexp.MustCompile(`^[-+]? *(?:$|\d+|\d+\.\d*|\.\d*) *[a-z]{0,2} *$`)

// texImageBareSizePattern 匹配 \includegraphics 可选尺寸里不带单位（按 bp 解释）的裸数值。
var texImageBareSizePattern = regexp.MustCompile(`^[-+]? *(?:\d+(?:\.\d*)?|\.\d+)$`)

func validImageSize(val string) bool {
	if val == "" {
		return false
	}
	if texImageBareSizePattern.MatchString(val) {
		return true
	}
	_, _, ok := texSize(val)
	return ok
}

// texSize 把长度原文折成 em。blank 为 true 表示空长度（按 0 处理）。
func texSize(text string) (em float64, blank, ok bool) {
	if text == "" {
		return 0, true, true
	}
	m := texSizePattern.FindStringSubmatch(text)
	if m == nil {
		return 0, false, false
	}
	unit, known := texUnitEm[m[3]]
	if !known {
		return 0, false, false
	}
	v, err := strconv.ParseFloat(m[1]+m[2], 64)
	if err != nil {
		return 0, false, false
	}
	return v * unit, false, true
}

// emLength 把以 em 为单位的数写成 Typst 的长度，保留四位小数（与内嵌 KaTeX写进样式的精度一致）。
func emLength(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "" || s == "-0" {
		s = "0"
	}
	return s + "em"
}
