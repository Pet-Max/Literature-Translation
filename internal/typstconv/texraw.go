package typstconv

import (
	"strconv"
	"unicode"
	"unicode/utf8"
)

// rawMath 处理数学模式下直接写进公式的字符 ch（连写的数字已经并成一个数）。
func (p *texParser) rawMath(t token, ch string) texVal {
	switch ch {
	case "#", "&", "$", "^", "_":
		p.red(t.pos, "现有引擎不接受直接写在公式里的「"+ch+"」")
	case "~":
		// 不断开的空格
		return texVal{code: "#h(0.3333em)", blank: true}
	}
	if a, ok := katexRawAccentMap[ch]; ok {
		return p.rawAccent(a)
	}
	if katexRawMathRejectedSet[ch] {
		p.red(t.pos, "现有引擎不接受在公式里直接写「"+ch+"」")
	}
	if c, ok := katexCharMap[ch]; ok {
		return p.namedLeaf(c.text, c.variant, c.class, ch)
	}
	r, _ := utf8.DecodeRuneInString(ch)
	if hasCombining(ch) || (r >= 0x7f && r < 0xa0) || (r >= 0x1d400 && r <= 0x1d7ff && !isAssignedMathAlnum(r)) {
		p.fail(t.pos, "自研暂不支持直接写在公式里的字符「"+ch+"」")
	}
	if unicode.Is(unicode.Cf, r) {
		// 零宽字符：按文字放进字符串，免得被当成数学记号
		return atomv(typstString(ch))
	}
	return p.namedLeaf(ch, "", "ord", ch)
}

// isAssignedMathAlnum 放行 U+1D400..U+1D7FF 中全部已分配的 995 个数学字母/数字/符号
// （U+1D6A4 已由 katexRawMathRejectedSet 优先判红），拦截该区块内 28 个 Unicode Cn 未分配保留空洞，
// 避免 Typst 在零 stderr 下静默画出空心 .notdef 方框。
func isAssignedMathAlnum(r rune) bool {
	if mathAlnumUnassigned[r] {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsSymbol(r)
}

var mathAlnumUnassigned = map[rune]bool{
	0x1D455: true, 0x1D49D: true, 0x1D4A0: true, 0x1D4A1: true,
	0x1D4A3: true, 0x1D4A4: true, 0x1D4A7: true, 0x1D4A8: true,
	0x1D4AD: true, 0x1D4BA: true, 0x1D4BC: true, 0x1D4C4: true,
	0x1D506: true, 0x1D50B: true, 0x1D50C: true, 0x1D515: true,
	0x1D51D: true, 0x1D53A: true, 0x1D53F: true, 0x1D545: true,
	0x1D547: true, 0x1D548: true, 0x1D549: true, 0x1D551: true,
	0x1D6A6: true, 0x1D6A7: true, 0x1D7CC: true, 0x1D7CD: true,
}

// rawAccent 处理直接写进公式的带重音字母：内嵌 KaTeX把它排成「去掉重音的字母 + 重音符号」。
func (p *texParser) rawAccent(a katexRawAccent) texVal {
	class := leafClass(a.base, a.variant)
	code := p.fontCode(class, symbolCode(a.base, a.variant))
	for _, mark := range a.marks {
		code = "accent(" + code + `, \u{` + strconv.FormatInt(int64(mark), 16) + "})"
	}
	return atomv(code)
}

// emitInfix 处理 {a \over b} 这类中缀命令：中缀之前的是分子、之后的是分母，两边都按分式的规则
// 缩小一级。整组已经按外层的样式解析过一遍（其中的错误已经发现），这里按分式的样式重新解析两半。
func (p *texParser) emitInfix(at token, num, den []token, thick float64, thickBlank bool) texVal {
	style := p.style.frac()
	a := p.reparse(num, style)
	b := p.reparse(den, style)
	switch at.text {
	case "over":
		return atomv("frac(" + argOf(a) + ", " + argOf(b) + ")")
	case "choose":
		return atomv("binom(" + argOf(a) + ", " + argOf(b) + ")")
	case "atop":
		return atomv(atopCode(a, b, p.style))
	case "brace":
		return atomv(`lr(\{ ` + atopCode(a, b, p.style) + ` \})`)
	case "brack":
		return atomv(`lr(\[ ` + atopCode(a, b, p.style) + ` \])`)
	}
	// \above 带线粗：空长度按默认粗细，0 没有分数线，其余 Typst 写不出来
	switch {
	case thickBlank:
		return atomv("frac(" + argOf(a) + ", " + argOf(b) + ")")
	case thick == 0:
		return atomv(atopCode(a, b, p.style))
	}
	p.fail(at.pos, "Typst 不能指定分数线的粗细，自研暂不支持带线粗的 \\above")
	return texVal{}
}

// reparse 把一段已经解析过的记号按给定的样式再解析一遍。段内的样式、模式改变不影响外面。
func (p *texParser) reparse(toks []token, style texStyle) texVal {
	save := *p
	p.toks, p.i, p.groups = append(append([]token{}, toks...), token{kind: tokEOF}), 0, p.groups+1
	p.style = style
	v := p.parseExpr(false)
	*p = save
	return v
}
