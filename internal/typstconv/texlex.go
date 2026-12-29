package typstconv

import (
	"strings"
	"unicode/utf8"

	"literature-translation/internal/repair"
)

// 记号的种类。词法规则与内嵌 KaTeX 的词法实现保持一致，公式三类的判定依赖它。
type tokKind uint8

const (
	tokEOF   tokKind = iota // 结束
	tokSpace                // 一段空白，折成一个空格
	tokCtrl                 // 控制序列；text 是反斜杠后面的名字，或那一个字符
	tokVerb                 // \verb 或 \verb*；text 是原样内容
	tokChar                 // 单个字符，可以带组合符号
)

type token struct {
	kind tokKind
	text string
	pos  int
	star bool // 仅 tokVerb：是否带星号
}

// texSpace 是 KaTeX 当作空白的四个字符。
const texSpace = " \r\n\t"

func isASCIIAlphaByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isTeXLetter(c byte) bool {
	return isASCIIAlphaByte(c) || c == '@'
}

// skipRun 返回 s 从 i 起第一个不在 set 里的字符的位置。
func skipRun(s string, i int, set string) int {
	for i < len(s) && strings.IndexByte(set, s[i]) >= 0 {
		i++
	}
	return i
}

// katexCharOK 报告 KaTeX 的词法是否接受这个字符。
// 内嵌 KaTeX 0.16.22 词法正则仅拒绝 U+2028/U+2029 行/段分隔符，U+2018..U+2027
// （弯引号、†、‡、•、… 等）均正常接受。
func katexCharOK(r rune) bool {
	return (r >= 0x21 && r <= 0x5B) || (r >= 0x5D && r <= 0x2027) ||
		(r >= 0x202A && r <= 0xD7FF) || (r >= 0xF900 && r <= 0xFFFF) || r >= 0x10000
}

// unexpectedChar 是内嵌 KaTeX 的词法会直接报错的字符，归类为 FormulaRed。
func unexpectedChar(src string, i int) *FormulaError {
	_, size := utf8.DecodeRuneInString(src[i:])
	return &FormulaError{Kind: FormulaRed, Pos: i, Reason: "现有引擎的词法不接受「" + src[i:i+size] + "」"}
}

// lexTeX 把 TeX 源串切成记号，末尾补一个结束记号。出错时返回的 FormulaError 说明归属。
func lexTeX(src string) ([]token, *FormulaError) {
	toks := make([]token, 0, len(src)/2+2)
	for i := 0; i < len(src); {
		pos := i
		switch c := src[i]; {
		case strings.IndexByte(texSpace, c) >= 0:
			i = skipRun(src, i, texSpace)
			toks = append(toks, token{kind: tokSpace, text: " ", pos: pos})
		case c == '%':
			// 注释到行尾，换行一起吃掉。
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				i += j + 1
			} else {
				i = len(src)
			}
		case c == '\\':
			var bad *FormulaError
			i, bad = lexCommand(src, i, &toks)
			if bad != nil {
				return toks, bad
			}
		default:
			r, size := utf8.DecodeRuneInString(src[i:])
			if !katexCharOK(r) {
				return toks, unexpectedChar(src, i)
			}
			i += size
			// 紧跟其后的组合符号属于同一个记号。
			for i < len(src) {
				r2, s2 := utf8.DecodeRuneInString(src[i:])
				if r2 < 0x300 || r2 > 0x36F {
					break
				}
				i += s2
			}
			toks = append(toks, token{kind: tokChar, text: src[pos:i], pos: pos})
		}
	}
	toks = append(toks, token{kind: tokEOF, pos: len(src)})
	return toks, nil
}

// lexCommand 处理 src[i] 处的反斜杠，返回新的位置。
func lexCommand(src string, i int, toks *[]token) (int, *FormulaError) {
	pos := i
	j := i + 1
	if j >= len(src) {
		return i, unexpectedChar(src, pos)
	}
	switch d := src[j]; {
	case d == '\n':
		// 控制空格：\<换行>
		j = skipRun(src, j+1, " \r\t")
		*toks = append(*toks, token{kind: tokCtrl, text: " ", pos: pos})
		return j, nil
	case d == ' ' || d == '\r' || d == '\t':
		// 控制空格：\ 后面是空白，可以带一个换行
		j = skipRun(src, j, " \r\t")
		if j < len(src) && src[j] == '\n' {
			j++
		}
		j = skipRun(src, j, " \r\t")
		*toks = append(*toks, token{kind: tokCtrl, text: " ", pos: pos})
		return j, nil
	case isTeXLetter(d):
		if strings.HasPrefix(src[j:], "verb") && (j+4 >= len(src) || !isASCIIAlphaByte(src[j+4])) {
			// 先按 KaTeX 词法匹配 \verb[*]<sep>...<sep>（允许 @ 等定界符，避免并入 \verb@foo 控制词）；
			// 若定界符不合法或跨行未闭合，则退回把 \verb 当作普通控制词，由解析期按未闭合 \verb 报 FormulaRed。
			if tok, next, ok := lexVerb(src, pos, j+4); ok {
				*toks = append(*toks, tok)
				return next, nil
			}
			*toks = append(*toks, token{kind: tokCtrl, text: "verb", pos: pos})
			return skipRun(src, j+4, texSpace), nil
		}
		k := j
		for k < len(src) && isTeXLetter(src[k]) {
			k++
		}
		name := src[j:k]
		*toks = append(*toks, token{kind: tokCtrl, text: name, pos: pos})
		// 控制词后面的空白一并吃掉。
		next := skipRun(src, k, texSpace)
		if spec := repair.TeXCmdSpec(name); len(spec) > 0 {
			for _, ak := range spec {
				if ak == repair.TeXArgURL {
					return lexURLCommandArgs(src, next, spec, toks)
				}
			}
		}
		return next, nil
	default:
		// 控制符号：反斜杠加一个非代理项的码元。
		r, size := utf8.DecodeRuneInString(src[j:])
		if r >= 0xD800 && r <= 0xDFFF {
			return i, unexpectedChar(src, pos)
		}
		*toks = append(*toks, token{kind: tokCtrl, text: src[j : j+size], pos: pos})
		return j + size, nil
	}
}

// lexVerb 处理 \verb 与 \verb*。k 指向名字之后。ok 为 false 表示这不是一个完整的 \verb 记号。
// 规则对齐 KaTeX 0.16.22：定界符须为 BMP 单 UTF-16 码元（非星号允许 @/] 等，禁止 * 与 ASCII 字母；
// 星号允许除行尾外含 ] 的任意 BMP 码元）；仅在遇到闭合定界符前碰到行终止符（\n/\r/\u2028/\u2029）才判定未闭合。
func lexVerb(src string, pos, k int) (token, int, bool) {
	star := false
	if k < len(src) && src[k] == '*' {
		star = true
		k++
	}
	if k >= len(src) {
		return token{}, 0, false
	}
	d, size := utf8.DecodeRuneInString(src[k:])
	if d > 0xFFFF || (d == utf8.RuneError && size == 1) || (d >= 0xD800 && d <= 0xDFFF) {
		return token{}, 0, false
	}
	if !star && (d == '*' || (d < 0x80 && isASCIIAlphaByte(byte(d)))) {
		return token{}, 0, false
	}
	for end := k + size; end < len(src); {
		r, s := utf8.DecodeRuneInString(src[end:])
		end += s
		if r == d {
			return token{kind: tokVerb, text: src[k+size : end-s], pos: pos, star: star}, end, true
		}
		if r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029' {
			return token{}, 0, false
		}
	}
	return token{}, 0, false
}

// lexURLCommandArgs 复现 KaTeX parseUrl 词法规则：仅对 TeXCmdSpec 标注了 TeXArgURL 的命令
// （\url、\href、\includegraphics 主参）在读取 URL 主参时关闭 % 注释特性（无花括号 \url % 与 {...} 内 % 均为字面字符）；
// 前置可选 `[...]` 参数（如 \includegraphics[width=50%]）仍按标准 TeX 把 `%` 视作注释。
func lexURLCommandArgs(src string, i int, spec []repair.TeXArgKind, toks *[]token) (int, *FormulaError) {
	skipWSComment := func(p int) int {
		for p < len(src) {
			if strings.IndexByte(texSpace, src[p]) >= 0 {
				p = skipRun(src, p, texSpace)
			} else if src[p] == '%' {
				if nl := strings.IndexByte(src[p:], '\n'); nl >= 0 {
					p += nl + 1
				} else {
					p = len(src)
				}
			} else {
				break
			}
		}
		return p
	}
	readCharWithCombining := func(p int) (string, int, *FormulaError) {
		r, sz := utf8.DecodeRuneInString(src[p:])
		if !katexCharOK(r) {
			return "", p, unexpectedChar(src, p)
		}
		q := p + sz
		for q < len(src) {
			r2, s2 := utf8.DecodeRuneInString(src[q:])
			if r2 < 0x300 || r2 > 0x36F {
				break
			}
			q += s2
		}
		return src[p:q], q, nil
	}
	for _, ak := range spec {
		switch ak {
		case repair.TeXArgOptRaw:
			i = skipWSComment(i)
			if i >= len(src) || src[i] != '[' {
				continue
			}
			*toks = append(*toks, token{kind: tokChar, text: "[", pos: i})
			i++
			depth := 0
			for i < len(src) {
				p := i
				c := src[i]
				if strings.IndexByte(texSpace, c) >= 0 {
					i = skipRun(src, i, texSpace)
					*toks = append(*toks, token{kind: tokSpace, text: " ", pos: p})
					continue
				}
				if c == '%' {
					if nl := strings.IndexByte(src[i:], '\n'); nl >= 0 {
						i += nl + 1
					} else {
						i = len(src)
					}
					continue
				}
				if c == '\\' {
					var bad *FormulaError
					i, bad = lexCommand(src, i, toks)
					if bad != nil {
						return i, bad
					}
					continue
				}
				chText, nextPos, bad := readCharWithCombining(i)
				if bad != nil {
					return nextPos, bad
				}
				i = nextPos
				*toks = append(*toks, token{kind: tokChar, text: chText, pos: p})
				if c == '{' {
					depth++
				} else if c == '}' && depth > 0 {
					depth--
				} else if c == ']' && depth == 0 {
					break
				}
			}
		case repair.TeXArgURL:
			i = skipRun(src, i, texSpace)
			if i < len(src) && src[i] == '%' {
				*toks = append(*toks, token{kind: tokChar, text: "%", pos: i})
				return i + 1, nil
			}
			if i >= len(src) || src[i] != '{' {
				return i, nil
			}
			*toks = append(*toks, token{kind: tokChar, text: "{", pos: i})
			i++
			depth := 1
			for i < len(src) && depth > 0 {
				p := i
				c := src[i]
				if strings.IndexByte(texSpace, c) >= 0 {
					i = skipRun(src, i, texSpace)
					*toks = append(*toks, token{kind: tokSpace, text: " ", pos: p})
					continue
				}
				if c == '\\' {
					if i+1 >= len(src) {
						return i, unexpectedChar(src, i)
					}
					r, sz := utf8.DecodeRuneInString(src[i+1:])
					if r >= 0xD800 && r <= 0xDFFF {
						return i, unexpectedChar(src, i)
					}
					*toks = append(*toks, token{kind: tokCtrl, text: src[i+1 : i+1+sz], pos: p})
					i += 1 + sz
					continue
				}
				chText, nextPos, bad := readCharWithCombining(i)
				if bad != nil {
					return nextPos, bad
				}
				i = nextPos
				*toks = append(*toks, token{kind: tokChar, text: chText, pos: p})
				if c == '{' {
					depth++
				} else if c == '}' {
					depth--
				}
			}
			return i, nil
		}
	}
	return i, nil
}
