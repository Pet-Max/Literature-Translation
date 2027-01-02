// 词表与归一：连字/重音符/行尾连字符与 BuildVocab。
package repair

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// hyphenBreakRe 行尾连字符断行（"differ-\nent"、"differ\u2010\nent" 或悬挂式 "short-\nand"）。
var hyphenBreakRe = regexp.MustCompile("(?m)([A-Za-z]{2,})[-\\x{2010}]\\r?\\n([a-z]{2,})")

// softHyphenBreakRe PDF 文本层软连字符 U+00AD 跨行断词（如 "ap\u00AD\nplication"、
// "in\u00AD\ntroduced"、"inexpressibil\u00AD\nity"）。软连字符绝非真实复合词连字符，
// 一律无缝拼接，防止残词片段毒化词表与对齐序列。
var softHyphenBreakRe = regexp.MustCompile(`(?m)([A-Za-z])\x{00AD}[ \t]*\r?\n[ \t]*([a-z])`)

// functionWords 常见功能词，两处使用：
//   - 行尾连字符判定：连字符后跟功能词几乎总是悬挂连字符（"short-\nand"
//     即 "short- and"），应保持两词分离；跟其他内容则是断词
//     （"configura-\ntion"→configuration、"differ-\nent"→different），应接回。
//   - 上下文锚定功能词闸（context.go）：功能词不做真词替换——PDF 文本层
//     里的两字母符号（BN/Ni/Hf/ii）经词表放行，会把 and/of/for 类功能词
//     改成符号碎片。
var functionWords = map[string]struct{}{
	"and": {}, "or": {}, "the": {}, "of": {}, "to": {}, "in": {}, "a": {},
	"an": {}, "with": {}, "for": {}, "on": {}, "at": {}, "by": {}, "from": {},
	"is": {}, "are": {}, "was": {}, "were": {}, "not": {}, "but": {}, "as": {},
	"be":  {},
	"its": {}, "this": {}, "that": {}, "these": {}, "those": {},
}

// ligatureMap LaTeX CM 字体的连字与组合符：原抽取引擎文本层里 "effects" 常以
// ﬀ (U+FB00) 出现，按 [A-Za-z] 分词会把词切成 "e"+"ects" 毒化词表；
// "≠" 被映射为组合删除符+等号。先归一再建词表/做锚点。
var ligatureMap = strings.NewReplacer(
	"\uFB00", "ff", "\uFB01", "fi", "\uFB02", "fl",
	"\uFB03", "ffi", "\uFB04", "ffl", "\uFB05", "st", "\uFB06", "st",
	"\u0338=", "≠",
)

// accentMap 分离重音符 → 预组合字符（MinerU 把 LaTeX \'e 类重音输出成
// "´e" 形态，音符在字母前）。键为两字符 "音符+字母"，值为目标字符。
// 组合表覆盖欧洲语言常见重音；未收录组合保持原样。
var accentMap = buildAccentMap()

func buildAccentMap() map[string]rune {
	m := map[string]rune{}
	add := func(mark rune, pairs string) {
		// pairs 形如 "aäeë..."：偶数位原字母，奇数位（下一字符）目标
		r := []rune(pairs)
		for i := 0; i+1 < len(r); i += 2 {
			m[string(mark)+string(r[i])] = r[i+1]
		}
	}
	add('¨', "aäeëiïoöuüyÿAÄEËIÏOÖUÜYŸıï")
	add('´', "aáeéiíoóuúyýnńcćzźsśAÁEÉIÍOÓUÚYÝNŃCĆZŹSŚıí")
	add('`', "aàeèiìoòuùAÀEÈIÌOÒUÙıì")
	add('ˆ', "aâeêiîoôuûAÂEÊIÎOÔUÛıî")
	add('˜', "aãnñoõAÃNÑOÕ")
	add('ˇ', "cčeěrřsštťdďlľnňzžCČEĚRŘSŠTŤDĎLĽNŇZŽ")
	add('˘', "aăgğuŭAĂGĞUŬ")
	add('˝', "oőuűOŐUŰ")
	add('¯', "aāeēiīoōuūAĀEĒIĪOŌUŪıī")
	return m
}

// accentRe 分离重音符（前置形态：音符 + 单字母）。
var accentRe = regexp.MustCompile(`[¨´` + "`" + `ˆ˜ˇ˘˝¯][A-Za-zı]`)

// postDotlessIRe 无歧义后置无点 i 重音（如后置重音字体编码中的 "ı´" → "í"）。
var postDotlessIRe = regexp.MustCompile(`ı[¨´` + "`" + `ˆ¯]`)

// postAccentRe 后置分离重音符（字母 + 非 ASCII 音符，仅在文档级证据确认为后置编码时启用）。
var postAccentRe = regexp.MustCompile(`[A-Za-zı][¨´ˆ˜ˇ˘˝¯]`)

// anyAccentMarkRe 快速判断文本是否包含任何分离重音符。
var anyAccentMarkRe = regexp.MustCompile(`[¨´` + "`" + `ˆ˜ˇ˘˝¯]`)

func isASCIIVowelOrDotlessI(r rune) bool {
	switch r {
	case 'a', 'e', 'i', 'o', 'u', 'A', 'E', 'I', 'O', 'U', 'ı':
		return true
	}
	return false
}

// composeMarkdownAccents 在冻结围栏代码块、行内反引号代码、URL 与公式后
// 合成 Markdown 正文中的分离重音符，防止把行内反引号代码（如 `env`）或三反引号代码块
// 等技术文档代码片段误改写成 è/à。
func composeMarkdownAccents(md string, st *Stats) string {
	if !anyAccentMarkRe.MatchString(md) {
		return md
	}
	text, prot := freeze(md, true)
	return unfreeze(composeAccents(text, st), prot)
}

// detectPostAccentDoc 通过文档级无歧义词中证据判断 PDF 字体编码是否为“字母+音符”后置形态
// （如部分 PDF 工具产出的 o´ / u¨ / o¨ / ı´ 后置编码），同时避免误伤
// 前置重音文档（含中欧/波兰字符）、英文撇号退化为 ´（如 we´ve / O´Brien）与词尾错位孤立重音。
func detectPostAccentDoc(s string) bool {
	preEv, strongPostEv, acutePostEv := 0, 0, 0
	// 1) 无点 ı 后接重音必为强后置重音证据
	strongPostEv += len(postDotlessIRe.FindAllStringIndex(s, -1))

	// 2) 扫描非 ASCII 重音符的前后字面环境
	for i := 0; i < len(s); {
		r, size := decodeRuneAt(s, i)
		if !isNonASCIIAccentMark(r) {
			i += size
			continue
		}
		var prevR, nextR rune
		hasPrev, hasNext := false, false
		if i > 0 {
			pr, _ := decodeLastRuneBefore(s, i)
			if isASCIILetterOrDotlessI(pr) {
				prevR, hasPrev = pr, true
			}
		}
		if i+size < len(s) {
			nr, _ := decodeRuneAt(s, i+size)
			if isASCIILetterOrDotlessI(nr) {
				nextR, hasNext = nr, true
			}
		}
		markStr := string(r)
		_, preOK := accentMap[markStr+string(nextR)]
		_, postOK := accentMap[markStr+string(prevR)]

		// 无歧义前置：后接可合成字母，且前字符不是可合成字母（如 ¨o→ö、´e→é、˜n→ñ）
		if hasNext && preOK && (!hasPrev || !postOK) {
			preEv++
		}
		// 无歧义后置：前接可合成元音/无点 i，且后接不可与该音符合成的小写词内字母（拦截 O´Brien 等大写姓氏撇号）
		if hasPrev && postOK && isASCIIVowelOrDotlessI(prevR) && hasNext && nextR >= 'a' && nextR <= 'z' && !preOK {
			if r == '´' {
				if !isAcuteApostropheContraction(s, i, size) {
					acutePostEv++
				}
			} else {
				strongPostEv++
			}
		}
		i += size
	}
	return preEv == 0 && (strongPostEv > 0 || acutePostEv >= 2)
}

// isAcuteApostropheContraction 拦截 PDF 将英文撇号退化为 ´ 时的常见缩略词（we´ve、you´ll、I´m 等）。
func isAcuteApostropheContraction(s string, markStart, markSize int) bool {
	ls := markStart
	for ls > 0 && ((s[ls-1] >= 'a' && s[ls-1] <= 'z') || (s[ls-1] >= 'A' && s[ls-1] <= 'Z')) {
		ls--
	}
	re := markStart + markSize
	for re < len(s) && ((s[re] >= 'a' && s[re] <= 'z') || (s[re] >= 'A' && s[re] <= 'Z')) {
		re++
	}
	left := strings.ToLower(s[ls:markStart])
	right := strings.ToLower(s[markStart+markSize : re])
	switch right {
	case "s", "t", "m", "d", "ll", "ve", "re":
		switch left {
		case "i", "we", "you", "they", "he", "she", "it", "that", "there", "here", "who", "what", "where", "let", "don", "doesn", "didn", "can", "won", "isn", "aren", "wasn", "weren", "hasn", "haven", "hadn", "wouldn", "couldn", "shouldn":
			return true
		}
	}
	return false
}

func isNonASCIIAccentMark(r rune) bool {
	switch r {
	case '¨', '´', 'ˆ', '˜', 'ˇ', '˘', '˝', '¯':
		return true
	}
	return false
}

func isASCIILetterOrDotlessI(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == 'ı'
}

func decodeRuneAt(s string, i int) (rune, int) {
	if s[i] < 0x80 {
		return rune(s[i]), 1
	}
	return utf8.DecodeRuneInString(s[i:])
}

func decodeLastRuneBefore(s string, end int) (rune, int) {
	if end <= 0 {
		return 0, 0
	}
	if s[end-1] < 0x80 {
		return rune(s[end-1]), 1
	}
	return utf8.DecodeLastRuneInString(s[:end])
}

// composeAccents 把文本中的分离重音符合成预组合字符。"H¨anggi" 是
// LaTeX \'a 类重音的退化输出，部分 PDF 生成工具也会产出后置形态（字母后接音符）。
// 连续或转义的 ASCII 反引号（如三反引号代码围栏、双反引号或转义反引号）一律跳过，防破坏代码围栏。
func composeAccents(md string, st *Stats) string {
	if !anyAccentMarkRe.MatchString(md) {
		return md
	}
	postMode := detectPostAccentDoc(md)

	// 1) 无歧义后置无点 ı（ı + 分离重音符 → 预组合字符）在任意文档中均直接合成
	if strings.ContainsRune(md, 'ı') {
		locs := postDotlessIRe.FindAllStringIndex(md, -1)
		if len(locs) > 0 {
			var b strings.Builder
			last, composed := 0, 0
			for _, l := range locs {
				s := md[l[0]:l[1]]
				// s = "ı" (2 bytes) + mark
				mark := s[len("ı"):]
				r, ok := accentMap[mark+"ı"]
				if !ok {
					continue
				}
				b.WriteString(md[last:l[0]])
				b.WriteRune(r)
				last = l[1]
				composed++
			}
			if composed > 0 {
				b.WriteString(md[last:])
				md = b.String()
				st.Accents += composed
			}
		}
	}

	// 2) 文档级确认为后置重音编码时，优先按“字母+音符”合成
	applyPostAccents := func(s string) string {
		locs := postAccentRe.FindAllStringIndex(s, -1)
		if len(locs) == 0 {
			return s
		}
		var b strings.Builder
		last, composed := 0, 0
		for _, l := range locs {
			seg := s[l[0]:l[1]]
			letter, lsz := decodeRuneAt(seg, 0)
			mark := seg[lsz:]
			r, ok := accentMap[mark+string(letter)]
			if !ok {
				continue
			}
			b.WriteString(s[last:l[0]])
			b.WriteRune(r)
			last = l[1]
			composed++
		}
		if composed == 0 {
			return s
		}
		b.WriteString(s[last:])
		st.Accents += composed
		return b.String()
	}
	if postMode {
		return applyPostAccents(md)
	}

	// 3) 默认前置重音模式（音符 + 字母）
	locs := accentRe.FindAllStringIndex(md, -1)
	if len(locs) == 0 {
		return md
	}
	var b strings.Builder
	last := 0
	composed := 0
	for _, l := range locs {
		s := md[l[0]:l[1]]
		if s[0] == '`' && l[0] > 0 && (md[l[0]-1] == '`' || md[l[0]-1] == '\\') {
			continue
		}
		r, ok := accentMap[s]
		if !ok {
			continue
		}
		b.WriteString(md[last:l[0]])
		b.WriteRune(r)
		last = l[1]
		composed++
	}
	if composed == 0 {
		return md
	}
	b.WriteString(md[last:])
	st.Accents += composed
	out := b.String()
	// 混合重音文档收敛：若前置重音全部合成后，文档中剩余的分离重音符满足后置编码判据，
	// 立即在同一趟完成剩余后置合成，保证单趟调用即满足严格幂等性（Calibrate(Calibrate(x)) == Calibrate(x)）。
	if detectPostAccentDoc(out) {
		out = applyPostAccents(out)
	}
	return out
}

// normalizeOrig 归一原文文本层（连字/软连字符/组合符/分离重音符），词表、上下文
// 锚定与符号锚点共用。幂等。
func normalizeOrig(s string) string {
	s = ligatureMap.Replace(s)
	if strings.ContainsRune(s, '\u00AD') {
		s = softHyphenBreakRe.ReplaceAllString(s, "${1}${2}")
		s = strings.ReplaceAll(s, "\u00AD", "")
	}
	// 原文层与 MD 一样带分离重音符，词表需要合成后的词
	var st Stats
	s = composeAccents(s, &st)
	return s
}

// dehyphenate 行尾连字符三分法（见 BuildVocab 注释）。
// 功能词悬挂连字符（"short-\nand"）只有当后段在别处独立成词时才保持
// 分离；后段是碎片的（"of-\nfers"、"in-\nterference"、"the-\norem"——
// 断行恰好切在 offers/interference/theorem 的功能词前缀后）必须接回，
// 否则碎片进词表/对齐序列，轻则校准失效，重则把正确的词改错。
func dehyphenate(origText string) string {
	// 先按"全部拼接"口径统计独立词：后段是否在别处独立出现
	joined := hyphenBreakRe.ReplaceAllStringFunc(origText, func(m string) string {
		p := hyphenBreakRe.FindStringSubmatch(m)
		return p[1] + p[2]
	})
	standalone := map[string]struct{}{}
	for _, w := range tokenSplit.Split(strings.ToLower(joined), -1) {
		standalone[w] = struct{}{}
	}
	locs := hyphenBreakRe.FindAllStringSubmatchIndex(origText, -1)
	if len(locs) == 0 {
		return origText
	}
	var b strings.Builder
	last := 0
	for _, l := range locs {
		b.WriteString(origText[last:l[0]])
		p1 := origText[l[2]:l[3]]
		p2 := origText[l[4]:l[5]]
		_, aFunc := functionWords[strings.ToLower(p1)]
		_, bFunc := functionWords[strings.ToLower(p2)]
		// 仅在后段是功能词（"short-\nand"）或前段是功能词且紧接连字符构成链式复合词（"one-to-\none"）时
		// 才按悬挂连字符保持分离；避免误拆普通复合词末段断行（如 "self-in-\nduced"）或普通断行词（"in-\nadequate"）。
		precededByHyphen := l[0] > 0 && (origText[l[0]-1] == '-' ||
			(l[0] >= 3 && origText[l[0]-3:l[0]] == "\u2010"))
		if bFunc || (aFunc && precededByHyphen) {
			if _, ok := standalone[strings.ToLower(p2)]; ok && len(p2) >= 2 {
				b.WriteString(p1 + "- " + p2)
				last = l[1]
				continue
			}
			b.WriteString(p1 + p2)
			last = l[1]
			continue
		}
		if strings.Contains(origText, p1+"-"+p2) || strings.Contains(origText, p1+"\u2010"+p2) {
			b.WriteString(p1 + "- " + p2)
		} else {
			b.WriteString(p1 + p2)
		}
		last = l[1]
	}
	b.WriteString(origText[last:])
	return b.String()
}

// BuildVocab 从原文文本构建词表（小写，长度 ≥2）。
//
// 行尾连字符三分法：
//   - B 是功能词（"short-\nand"）或链式复合词中 A 是功能词（"one-to-\none"）且后段独立成词 → 保持两词；
//   - 原文存在固体连字符形式 "A-B" 或 "A‐B"（如 "time-domain"）→ 保持两词（可拆分修复）；
//   - 其余 → 断词拼接进词表（"multi-\ntude"→multitude，供合并修复）。
func BuildVocab(origText string) map[string]struct{} {
	processed := dehyphenate(normalizeOrig(origText))
	vocab := make(map[string]struct{})
	for _, w := range tokenSplit.Split(strings.ToLower(processed), -1) {
		if len(w) >= 2 {
			vocab[w] = struct{}{}
		}
	}
	return vocab
}
