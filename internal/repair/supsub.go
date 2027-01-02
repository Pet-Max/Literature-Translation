// supsub.go — 散文级 HTML 上下标解包：上游解析偶发把整句话误包成
// 前面一个游离字符的下标（如 "Our results h<sub>demonstrate that ...</sub>"），
// 译文阶段也可能把整句保留在下标标签内。合法上下标通常较短——化学式（H<sub>2</sub>O）、
// 变量角标（ω<sub>r</sub>）、作者角标（<sup>1,</sup> <sup>∗</sup>）——内容超长或符合散文从句形态即判定为误包：
// 去标签保留内容，交回词级校准收尾。
package repair

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	proseSupRe = regexp.MustCompile(`<sup>(.*?)</sup>`)
	proseSubRe = regexp.MustCompile(`<sub>(.*?)</sub>`)
	// 数字后的度数符号（° / ∘ / ◦）紧跟 <sub>...</sub> 且内容含散文标点/空白/算符时属于 OCR 误包
	// （如 90◦<sub>, β = 90</sub>、66.5∘<sub>N latitude).</sub>），严格豁免热力学标准态 ΔG°<sub>f</sub>、E°<sub>cell</sub>。
	degreeSubRe = regexp.MustCompile(`(\d[°∘◦])<sub>(.*?)</sub>`)
)

// proseClauseWords 英文强句法从句/限定/助动/系动词词表：仅在多词（3..4 词且含 ≥2 个长度 ≥2 的纯字母英文词）
// 上下标片段中作为散文从句判据，不包含仅含介词/连词（of/to/in/at/on/for/by/as/with 等）的科学短语（如 center of mass）。
var proseClauseWords = map[string]struct{}{
	"the": {}, "that": {}, "this": {}, "these": {}, "those": {},
	"which": {}, "where": {}, "when": {}, "while": {}, "because": {},
	"are": {}, "was": {}, "were": {}, "been": {}, "being": {},
	"have": {}, "has": {}, "had": {}, "will": {}, "would": {},
	"shall": {}, "should": {}, "can": {}, "could": {}, "may": {}, "might": {}, "must": {},
	"is": {}, "be": {}, "we": {}, "it": {}, "not": {},
	"their": {}, "our": {}, "its": {}, "here": {}, "there": {},
}

const (
	// supsubMaxRunes 拉丁内容长度上限（rune 计）：合法角标是记号不是句子。
	supsubMaxRunes = 30
	// supsubMaxCJK 含 CJK 内容的字符数上限：中文正文没有词间空格（词数
	// 判据失效）且单字信息密度高，合法角标几乎不会超过数字或单字，超过
	// 即散文误包——判据放宽会重新放出「整句小号下标」。
	supsubMaxCJK = 4
)

// isPureASCIIWord 判断词（剥除首尾常规标点后）是否由纯 ASCII 字母组成且长度达到 minLen。
func isPureASCIIWord(w string, minLen int) (string, bool) {
	trimmed := strings.Trim(w, ",.;:!?()\"'")
	if len(trimmed) < minLen {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c == '-' && i > 0 && i+1 < len(trimmed))) {
			return "", false
		}
	}
	return trimmed, true
}

// IsProseSupSub 判断 sup/sub 内容是否散文误包（通用形态判据，与文献无关）：
// 拉丁按长度/词数与英文从句形态计，CJK 按字符数计。repair 的解包与 render 的白名单回填
// 共用本判据，保证校准层与排版层口径一致。
func IsProseSupSub(content string) bool {
	fields := strings.Fields(content)
	if utf8.RuneCountInString(content) > supsubMaxRunes || len(fields) > 4 {
		return true
	}
	cjk := 0
	for _, r := range content {
		if unicode.Is(unicode.Han, r) {
			cjk++
			if cjk > supsubMaxCJK {
				return true
			}
		}
	}
	trimmed := strings.TrimSpace(content)
	// 短散文从句判据 1：前导从句标点（, / ; / .）+ 空白 + ≥3 字母英文词（如 ", where"、". The"、"; the ..."）
	if len(trimmed) >= 5 && (trimmed[0] == ',' || trimmed[0] == ';' || trimmed[0] == '.') &&
		(trimmed[1] == ' ' || trimmed[1] == '\t') {
		restFields := strings.Fields(trimmed[1:])
		if len(restFields) >= 1 {
			if _, ok := isPureASCIIWord(restFields[0], 3); ok {
				return true
			}
		}
	}
	// 短散文从句判据 2：3..4 词英文片段含 ≥2 个 ≥2 字母纯英文词与英文功能词，或 2..4 词英文片段以句末标点收尾
	// （严格豁免两词科学角标如 c<sub>in vivo</sub>、k<sub>in vitro</sub>、E<sub>in situ</sub>、F<sub>at rest</sub>）。
	if len(fields) >= 2 {
		multiWordCount := 0
		hasFuncWord := false
		for _, f := range fields {
			if w, ok := isPureASCIIWord(f, 2); ok {
				multiWordCount++
				if _, isFunc := proseClauseWords[strings.ToLower(w)]; isFunc {
					hasFuncWord = true
				}
			}
		}
		if multiWordCount >= 2 {
			if hasFuncWord && len(fields) >= 3 {
				return true
			}
			last := fields[len(fields)-1]
			if len(last) >= 4 && (last[len(last)-1] == '.' || last[len(last)-1] == ';' || last[len(last)-1] == ':') {
				if _, ok := isPureASCIIWord(last[:len(last)-1], 3); ok {
					hasEarlierAbbrev := false
					if last[len(last)-1] == '.' {
						for _, f := range fields[:len(fields)-1] {
							if strings.HasSuffix(f, ".") {
								hasEarlierAbbrev = true
								break
							}
						}
					}
					if !hasEarlierAbbrev {
						return true
					}
				}
			}
		}
	}
	return false
}

// unwrapProseSupSub 解包散文级上下标（含度数符号下标、逐词上下标链、空格前导独立词下标、
// 及交替小型大写 <sub> 碎裂还原），st.SupSub 计数。
// 在 Calibrate 的结构性还原阶段调用（与表格转换同类：无损、先于词级修复）。
func unwrapProseSupSub(text string, st *Stats) string {
	unwrap := func(openTag, closeTag string) func(string) string {
		return func(m string) string {
			content := strings.TrimSuffix(strings.TrimPrefix(m, openTag), closeTag)
			if !IsProseSupSub(content) {
				return m // 短内容：合法上下标，原样保留
			}
			if st != nil {
				st.SupSub++
				st.detail(m + " → " + content)
			}
			return content
		}
	}
	for pass := 0; pass < 4; pass++ {
		prev := text
		text = unwrapDegreeSub(text, st)
		text = proseSupRe.ReplaceAllStringFunc(text, unwrap("<sup>", "</sup>"))
		text = proseSubRe.ReplaceAllStringFunc(text, unwrap("<sub>", "</sub>"))
		text = unwrapWordChainSupSub(text, st)
		text = unwrapSpaceStandaloneWordSub(text, st)
		text = unwrapSmallCapsSub(text, st)
		if text == prev {
			break
		}
	}
	return text
}

// unwrapDegreeSub 解包紧跟数值度数符号（如 90°、66.5∘）之后且含散文标点/空白/算符的误包下标，
// 严格保留化学/热力学标准态角标（如 ΔG°<sub>f</sub>、E°<sub>cell</sub>、K°<sub>eq</sub>）。
func unwrapDegreeSub(text string, st *Stats) string {
	if !strings.Contains(text, "<sub>") {
		return text
	}
	return degreeSubRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := degreeSubRe.FindStringSubmatch(m)
		if len(sub) != 3 {
			return m
		}
		if !strings.ContainsAny(sub[2], " \t,.;:=()[]–—-") && !IsProseSupSub(sub[2]) {
			return m
		}
		if st != nil {
			st.SupSub++
			st.detail(m + " → " + sub[1] + sub[2])
		}
		return sub[1] + sub[2]
	})
}

// isChainWordContent 判断单个 <sup>/<sub> 片段是否为逐词散文链中的纯英文词
// （≥2 个 ASCII 字母，允许词内连字符/撇号及尾标点，不含数字、括号或数学符号）。
func isChainWordContent(s string) (int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, ",.;:!?")
	runes := []rune(s)
	if len(runes) < 2 {
		return 0, false
	}
	letters := 0
	for i, r := range runes {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letters++
		case (r == '-' || r == '\'' || r == '’') && i > 0 && i+1 < len(runes):
		default:
			return 0, false
		}
	}
	return letters, letters >= 2
}

// unwrapWordChainSupSub 还原同一行中连续 ≥3 个仅以空白分隔的同标签逐词散文链
// （如 "T<sup>he</sup> <sup>faster</sup> <sup>warming</sup> ... <sup>globe</sup>"、
// "M<sup>ODERN</sup> <sup>Power</sup> ..."）。
// 严格豁免数字脚注链（<sup>1,</sup> <sup>2,</sup> <sup>∗</sup>）与含括号化学角标（β<sub>X(H</sub> <sub>and</sub> <sub>D)</sub>）。
func unwrapWordChainSupSub(text string, st *Stats) string {
	for _, tag := range []struct {
		open string
		re   *regexp.Regexp
	}{
		{"<sup>", proseSupRe},
		{"<sub>", proseSubRe},
	} {
		if strings.Count(text, tag.open) < 3 {
			continue
		}
		lines := strings.Split(text, "\n")
		changed := false
		for li, line := range lines {
			if strings.Count(line, tag.open) < 3 {
				continue
			}
			locs := tag.re.FindAllStringSubmatchIndex(line, -1)
			if len(locs) < 3 {
				continue
			}
			unwrapMask := make([]bool, len(locs))
			i := 0
			for i < len(locs) {
				j := i + 1
				for j < len(locs) {
					gap := line[locs[j-1][1]:locs[j][0]]
					if len(gap) == 0 || strings.Trim(gap, " \t") != "" {
						break
					}
					j++
				}
				if j-i >= 3 {
					wordTags, totalLetters := 0, 0
					isWord := make([]bool, j-i)
					for k := i; k < j; k++ {
						if n, ok := isChainWordContent(line[locs[k][2]:locs[k][3]]); ok {
							wordTags++
							totalLetters += n
							isWord[k-i] = true
						}
					}
					if wordTags >= 3 && totalLetters >= 8 {
						for k := i; k < j; k++ {
							if isWord[k-i] {
								unwrapMask[k] = true
								continue
							}
							// 仅放行夹在词链内部的单字母冠词/代词（如 <sup>a</sup>），尾部数字/符号脚注（<sup>1</sup>、<sup>*</sup>）不解包
							if k > i && k < j-1 {
								t := strings.TrimSpace(line[locs[k][2]:locs[k][3]])
								if len(t) == 1 && ((t[0] >= 'a' && t[0] <= 'z') || (t[0] >= 'A' && t[0] <= 'Z')) {
									unwrapMask[k] = true
								}
							}
						}
					}
				}
				i = j
			}
			var b strings.Builder
			last := 0
			unwrapped := 0
			for idx, l := range locs {
				if !unwrapMask[idx] {
					continue
				}
				b.WriteString(line[last:l[0]])
				b.WriteString(line[l[2]:l[3]])
				last = l[1]
				unwrapped++
			}
			if unwrapped > 0 {
				b.WriteString(line[last:])
				lines[li] = b.String()
				if st != nil {
					st.SupSub += unwrapped
					st.detail("逐词散文链 " + tag.open + " 解包")
				}
				changed = true
			}
		}
		if changed {
			text = strings.Join(lines, "\n")
		}
	}
	return text
}

// isStandaloneWordSubContent 判断空格前导 <sub>...</sub> 内容是否为独立英文/软件词（1..2 词，
// 首词为 ≥4 字符字母开头纯字母数字词，次词若有也须为 ≥4 字符字母开头纯字母数字词）。
func isStandaloneWordSubContent(content string) bool {
	fields := strings.Fields(content)
	if len(fields) < 1 || len(fields) > 2 {
		return false
	}
	for _, f := range fields {
		if len(f) < 4 {
			return false
		}
		if !((f[0] >= 'a' && f[0] <= 'z') || (f[0] >= 'A' && f[0] <= 'Z')) {
			return false
		}
		for i := 1; i < len(f); i++ {
			c := f[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				return false
			}
		}
	}
	return true
}

// unwrapSpaceStandaloneWordSub 解包行首或完整英文散文词之后出现的独立英文词误包下标
// （如 "using <sub>Software</sub>’s"、"for <sub>Solver</sub>®"、"deformation <sub>case Solver</sub>®"）。
// 若空格前紧邻短变量/冻结公式/标签，保守跳过。
func unwrapSpaceStandaloneWordSub(text string, st *Stats) string {
	if !strings.Contains(text, "<sub>") {
		return text
	}
	lines := strings.Split(text, "\n")
	changed := false
	for li, line := range lines {
		if !strings.Contains(line, "<sub>") {
			continue
		}
		locs := proseSubRe.FindAllStringSubmatchIndex(line, -1)
		if len(locs) == 0 {
			continue
		}
		var b strings.Builder
		last := 0
		unwrapped := 0
		for _, l := range locs {
			content := line[l[2]:l[3]]
			if !isStandaloneWordSubContent(content) {
				continue
			}
			// 必须位于行首或空白之后
			if l[0] > 0 && line[l[0]-1] != ' ' && line[l[0]-1] != '\t' {
				continue
			}
			// 检查空白之前的紧邻词：仅允许位于行首或真实 ≥3 字母英文散文词之后，
			// 紧跟冻结占位符（\x00...\x00）、公式定界符（$T$）、短符号（Re、Fe、C）或另一闭合标签的下标不解包。
			prefix := strings.TrimRight(line[:l[0]], " \t")
			if prefix != "" {
				if strings.HasSuffix(prefix, "</sub>") || strings.HasSuffix(prefix, "</sup>") {
					continue
				}
				// 取最后一个空白分隔 token
				tok := prefix
				if sp := strings.LastIndexAny(prefix, " \t"); sp >= 0 {
					tok = prefix[sp+1:]
				}
				if strings.ContainsAny(tok, "\x00$\\<>") || isProtectedIdentifier(tok) {
					continue
				}
				if _, ok := isPureASCIIWord(tok, 3); !ok {
					continue
				}
			}
			b.WriteString(line[last:l[0]])
			b.WriteString(content)
			last = l[1]
			unwrapped++
			if st != nil {
				st.SupSub++
				st.detail(line[l[0]:l[1]] + " → " + content)
			}
		}
		if unwrapped > 0 {
			b.WriteString(line[last:])
			lines[li] = b.String()
			changed = true
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

// isSmallCapsSubContent 判断 <sub>...</sub> 内容是否符合 LaTeX \textsc{} 小型大写
// 被 OCR 误拆为下标的纯小写拉丁片段形态：至少含一个小写 ASCII 字母，不含数字
// （保护 Fe<sub>2</sub>O<sub>3</sub> 等化学式）、不含大写字母
// （保护 <sub>ID</sub> 等缩写）、不含非拉丁/数学算符。
func isSmallCapsSubContent(content string) bool {
	hasLower := false
	for _, r := range content {
		switch {
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r == ' ' || r == '\t' || r == ':' || r == '.' || r == ',' || r == ';' ||
			r == '(' || r == ')' || r == '\'' || r == '-' || r == '/':
			// 合法标点或空白
		default:
			return false
		}
	}
	return hasLower
}

// isSmallCapsPunctOnly 判断 <sub>...</sub> 内容是否仅由空白与基本标点组成
// （如小型大写标题中的 "Table 4 <sub>:</sub>"），仅在同行已被确认为小型大写碎裂行时一并解包。
func isSmallCapsPunctOnly(content string) bool {
	if content == "" {
		return false
	}
	for _, r := range content {
		switch r {
		case ' ', '\t', ':', '.', ',', ';', '(', ')', '\'', '-', '/':
		default:
			return false
		}
	}
	return true
}

// unwrapSmallCapsSub 还原被上游解析拆成交替 <sub> 片段的小型大写（\textsc{}）片段
// （如 "N<sub>o</sub>t<sub>es :</sub> Si<sub>mu</sub>l<sub>a</sub>ti<sub>on resu</sub>lt<sub>s</sub>"）。
// 按局部簇统计：同一簇内至少存在 3 处纯小写 ASCII <sub> 片段，且至少 2 处存在真实词内碎裂证据
// （后接小写字母、或与前一个 <sub> 同词交替）时才解包该簇；
// 严格豁免数学变量角标序列（X<sub>i</sub>, Y<sub>j</sub>, Z<sub>k</sub>）、表格多列角标及尾部正常角标。
func unwrapSmallCapsSub(text string, st *Stats) string {
	if strings.Count(text, "<sub>") < 3 {
		return text
	}
	lines := strings.Split(text, "\n")
	changed := false
	for li, line := range lines {
		if strings.Count(line, "<sub>") < 3 {
			continue
		}
		locs := proseSubRe.FindAllStringSubmatchIndex(line, -1)
		if len(locs) < 3 {
			continue
		}
		isSC := make([]bool, len(locs))
		isPunct := make([]bool, len(locs))
		for idx, l := range locs {
			content := line[l[2]:l[3]]
			if isSmallCapsPunctOnly(content) {
				isPunct[idx] = true
				continue
			}
			if isSmallCapsSubContent(content) {
				isSC[idx] = true
			}
		}

		// 将同行候选 <sub> 切分为局部簇：若两个相邻 <sub> 之间包含表格分隔符 '|' 或普通完整小写散文词，
		// 则认为已离开小型大写连续区，避免把小型大写标题后面的正文/公式角标一起误拆。
		unwrapMask := make([]bool, len(locs))
		clusterStart := 0
		flushCluster := func(start, end int) {
			if end-start < 3 {
				return
			}
			scCount, stitchCount := 0, 0
			for idx := start; idx < end; idx++ {
				if !isSC[idx] {
					continue
				}
				scCount++
				l := locs[idx]
				nextLower := l[1] < len(line) && line[l[1]] >= 'a' && line[l[1]] <= 'z'
				sameWordPrev := false
				if idx > start && isSC[idx-1] {
					gap := line[locs[idx-1][1]:l[0]]
					if len(gap) >= 1 && len(gap) <= 3 {
						allLetters := true
						for k := 0; k < len(gap); k++ {
							c := gap[k]
							if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
								allLetters = false
								break
							}
						}
						sameWordPrev = allLetters
					}
				}
				if nextLower || sameWordPrev {
					stitchCount++
				}
			}
			if scCount < 3 || stitchCount < 2 {
				return
			}
			for idx := start; idx < end; idx++ {
				if isSC[idx] || isPunct[idx] {
					unwrapMask[idx] = true
				}
			}
		}
		for idx := 0; idx < len(locs); idx++ {
			if idx > clusterStart {
				gap := line[locs[idx-1][1]:locs[idx][0]]
				if smallCapsGapBreaksCluster(gap) {
					flushCluster(clusterStart, idx)
					clusterStart = idx
				}
			}
		}
		flushCluster(clusterStart, len(locs))

		var b strings.Builder
		last := 0
		unwrapped := 0
		for idx, l := range locs {
			if !unwrapMask[idx] {
				continue
			}
			b.WriteString(line[last:l[0]])
			b.WriteString(line[l[2]:l[3]])
			last = l[1]
			unwrapped++
		}
		if unwrapped > 0 {
			b.WriteString(line[last:])
			lines[li] = b.String()
			if st != nil {
				st.SupSub += unwrapped
				st.detail("small-caps <sub> 还原")
			}
			changed = true
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

// smallCapsGapBreaksCluster 判断两个相邻 <sub> 之间的文本是否表明已离开小型大写连续区：
// 出现表格列分隔符 '|'，或出现独立完整小写散文词（长度 >= 2 且前后非字母，即夹在空白/标点间的普通小写词）。
func smallCapsGapBreaksCluster(gap string) bool {
	if strings.ContainsRune(gap, '|') {
		return true
	}
	// 扫描 gap 内的独立词（前面必须是空白或标点，后面也必须是空白或标点）
	i := 0
	for i < len(gap) {
		if (gap[i] >= 'a' && gap[i] <= 'z') || (gap[i] >= 'A' && gap[i] <= 'Z') {
			j := i
			allLower := true
			for j < len(gap) && ((gap[j] >= 'a' && gap[j] <= 'z') || (gap[j] >= 'A' && gap[j] <= 'Z')) {
				if gap[j] < 'a' || gap[j] > 'z' {
					allLower = false
				}
				j++
			}
			// 若该词严格位于 gap 内部（非紧贴左端前一个 <sub> 或右端下一个 <sub>），且全小写长度 >= 2，则说明进入普通散文
			if allLower && j-i >= 2 && i > 0 && j < len(gap) {
				return true
			}
			i = j
			continue
		}
		i++
	}
	return false
}

var (
	jitterWordRunRe  = regexp.MustCompile(`[A-Za-z]*(?:<(?:sup|sub)>[a-z]+</(?:sup|sub)>[A-Za-z]*)+`)
	jitterMidWordRe  = regexp.MustCompile(`[A-Za-z]+<(?:sup|sub)>[a-z]+</(?:sup|sub)>[A-Za-z]+`)
	jitterStripTagRe = regexp.MustCompile(`</?(?:sup|sub)>`)
)

// jitterProtectedMathOps 在基线抖动文档中也保留尾部角标的常见数学算符，
// 防止 max<sub>i</sub>、min<sub>t</sub>、log<sub>n</sub> 等被误判为词尾抖动。
var jitterProtectedMathOps = map[string]struct{}{
	"max": {}, "min": {}, "sup": {}, "inf": {}, "lim": {}, "log": {}, "exp": {},
	"sin": {}, "cos": {}, "tan": {}, "det": {}, "dim": {}, "ker": {}, "var": {},
	"cov": {}, "map": {}, "arg": {}, "deg": {}, "hom": {}, "mod": {}, "sgn": {},
}

// jitterCommonTwoLetterWords 允许由单小写字母词干 + 尾部角标解包而成的常见英文二字母词
// （如 o<sub>f</sub>→of、i<sub>n</sub>→in），同时阻止 x<sub>i</sub>、a<sub>n</sub> 等变量角标。
var jitterCommonTwoLetterWords = map[string]struct{}{
	"of": {}, "in": {}, "to": {}, "by": {}, "on": {}, "as": {}, "at": {},
	"is": {}, "it": {}, "an": {}, "or": {}, "if": {}, "be": {}, "we": {},
	"no": {}, "so": {}, "do": {}, "up": {}, "us": {}, "he": {}, "my": {}, "me": {},
}

// unwrapBaselineJitterInProse 先冻结代码、URL、公式与链接目标（不冻结 HTML 标签），
// 再执行词表与局部原文锚定的基线抖动 <sup>/<sub> 还原，最后恢复占位符。
func unwrapBaselineJitterInProse(md, orig string, vocab map[string]struct{}, st *Stats, evidence *bool) string {
	protect := map[string]string{}
	n := 0
	keep := func(s string) string {
		if strings.ContainsRune(s, 0) {
			return s
		}
		n++
		key := fmt.Sprintf("\x00J%d\x00", n)
		protect[key] = s
		return key
	}
	urlKeys := map[string]bool{}
	keepURL := func(s string) string {
		k := keep(s)
		if k != s {
			urlKeys[k] = true
		}
		return k
	}
	keepMath := func(s string) string {
		if !strings.ContainsRune(s, 0) {
			return keep(s)
		}
		if !containsOnlyKeys(s, urlKeys) {
			return s
		}
		n++
		key := fmt.Sprintf("\x00J%d\x00", n)
		protect[key] = s
		return key
	}
	text := protectCode(md, keep)
	text = freezeLinksAndURLsBeforeMath(text, keepURL)
	text = mapMarkdownSpans(text, func(raw string, k SpanKind) string {
		if k == DisplayMath || k == InlineMath {
			return keepMath(raw)
		}
		return raw
	})
	text = freezeLinkTargetsAfterMath(text, keep)
	beforeJitter := text
	text = unwrapBaselineJitterSupSub(text, orig, vocab, st, evidence)
	if text != beforeJitter {
		text = unwrapProseSupSub(text, st)
	}
	return unfreeze(text, protect)
}

// unwrapBaselineJitterSupSub 还原扫描/Type3 字体 PDF 基线抖动导致上游解析误拆为
// <sup>/<sub> 的散文单词（如 "f<sup>r</sup>om"、"eff<sup>i</sup>cient"、"Di<sup>f</sup>erent"、"o<sub>f</sub>"）。
//
// 门控条件（保留驼峰专名后缀、max<sub>i</sub>、<sup>a</sup>Department 等正常文献角标）：
//  1. 文档级门槛：整篇至少出现 5 个不同单词的「词中碎裂」且去标签后命中原 PDF 词表
//     （[A-Za-z]+<(?:sup|sub)>[a-z]+</(?:sup|sub)>[A-Za-z]+，长度 ≥3）；
//  2. 前缀守卫：纯前导标签（<sup>a</sup>Rest）要求 Rest 首字母为小写，保护作者单位脚注；
//  3. 后缀守卫：纯尾部单标签（Stem<sub>x</sub>）豁免全大写/驼峰专名、常见数学算符、
//     单大写变量（C<sup>op</sup>）及非英语常见二字母词的单小写变量（x<sub>i</sub>、m<sub>ax</sub>）；
//  4. 没有词中碎裂且原文也支持分词读法的前缀或后缀须具有局部合词证据。
//  5. 词表校验：去标签后命中原 PDF 词表，或在 ≥4 字母时具有唯一 edit1 词表候选（让双重损伤词继续交由 repairProse 收尾）。
func unwrapBaselineJitterSupSub(text, orig string, vocab map[string]struct{}, st *Stats, evidence *bool) string {
	if len(vocab) == 0 {
		return text
	}
	locs := jitterWordRunRe.FindAllStringIndex(text, -1)
	if evidence == nil || !*evidence {
		if len(locs) < 5 {
			return text
		}
		distinctMid := map[string]struct{}{}
		for _, l := range locs {
			m := text[l[0]:l[1]]
			if !jitterMidWordRe.MatchString(m) {
				continue
			}
			stripped := jitterStripTagRe.ReplaceAllString(m, "")
			if len(stripped) < 3 {
				continue
			}
			low := strings.ToLower(stripped)
			if _, ok := vocab[low]; ok {
				distinctMid[low] = struct{}{}
				if len(distinctMid) >= 5 {
					break
				}
			}
		}
		if len(distinctMid) < 5 {
			return text
		}
		if evidence != nil {
			*evidence = true
		}
	}

	// 仅靠原文别处出现过同一个完整词，不足以作为剥除上下标标签的依据。
	// 预先为原文建立短语倒排计数，并为去标签后的文本保留字节等长的位置映射以便取邻词上下文。
	sourcePhrases := map[string]int{}
	sourceWords := alignTokens(orig)
	for _, size := range []int{2, 3, 4, 5, 6} {
		for i := 0; i+size <= len(sourceWords); i++ {
			sourcePhrases[strings.Join(sourceWords[i:i+size], " ")]++
		}
	}
	var plain strings.Builder
	plainRanges := make([][2]int, len(locs))
	end := 0
	for i, l := range locs {
		plain.WriteString(text[end:l[0]])
		plainRanges[i][0] = plain.Len()
		word := jitterStripTagRe.ReplaceAllString(text[l[0]:l[1]], "")
		if _, known := vocab[strings.ToLower(word)]; !known && jitterMidWordRe.MatchString(text[l[0]:l[1]]) {
			if candidates := edit1Candidates(strings.ToLower(word), vocab); len(candidates) == 1 {
				word = candidates[0]
			}
		}
		plain.WriteString(word)
		plainRanges[i][1] = plain.Len()
		end = l[1]
	}
	plain.WriteString(text[end:])
	context := maskReplacementContextSameLen(plain.String())
	// 未消解的邻接上下标不能充当另一个候选词连读拼接的上下文依据，在歧义跨度处截断上下文采集。
	for i, l := range locs {
		m := text[l[0]:l[1]]
		if jitterMidWordRe.MatchString(m) {
			continue
		}
		split := alignTokens(jitterStripTagRe.ReplaceAllString(m, " "))
		if sourcePhrases[strings.Join(split, " ")] == 0 {
			continue
		}
		for p := plainRanges[i][0]; p < plainRanges[i][1]; p++ {
			context[p] = 0x01
		}
	}
	hasLocalSourcePhrase := func(i int, word string, split []string) bool {
		r := plainRanges[i]
		before := adjacentMaskedWords(context[:r[0]], false, 3)
		after := adjacentMaskedWords(context[r[1]:], true, 3)
		type neighbours struct{ left, right []string }
		var candidates []neighbours
		switch {
		case len(before) > 0 && len(after) > 0:
			candidates = append(candidates, neighbours{before[len(before)-1:], after[:1]})
		case len(before) == 3:
			candidates = append(candidates, neighbours{left: before})
		case len(after) == 3:
			candidates = append(candidates, neighbours{right: after})
		}
		// 邻近公式常导致候选词单侧仅剩 1 个正文邻词；此类短上下文证据仅在
		// 原文同位置并不同时支持「分离写法」的科学表达时才可采信。
		for n := 3; n >= 1; n-- {
			if len(before) >= n {
				candidates = append(candidates, neighbours{left: before[len(before)-n:]})
			}
			if len(after) >= n {
				candidates = append(candidates, neighbours{right: after[:n]})
			}
		}
		for _, c := range candidates {
			joined := strings.Join(c.left, " ") + " " + word + " " + strings.Join(c.right, " ")
			if sourcePhrases[strings.ToLower(strings.TrimSpace(joined))] > 0 {
				separated := strings.Join(c.left, " ") + " " + strings.Join(split, " ") + " " + strings.Join(c.right, " ")
				return sourcePhrases[strings.ToLower(strings.TrimSpace(separated))] == 0
			}
		}
		return false
	}
	var b strings.Builder
	last := 0
	unwrapped := 0
	for i, l := range locs {
		m := text[l[0]:l[1]]
		stripped := jitterStripTagRe.ReplaceAllString(m, "")
		if stripped == m || len(stripped) < 2 {
			continue
		}
		hasLead := m[0] != '<'
		hasTrail := m[len(m)-1] != '>'
		isMidWord := jitterMidWordRe.MatchString(m)
		// 纯标签无相邻字母（如孤立 <sup>a</sup> 或连续 <sup>a</sup><sub>b</sub>）跳过
		if !hasLead && !hasTrail && !isMidWord {
			continue
		}
		// 纯前缀标签（如 <sup>a</sup>Department、<sup>a</sup><sub>b</sub>Department）：仅当后续首字母为小写时允许解包
		if !hasLead && !isMidWord {
			lastGt := strings.LastIndexByte(m, '>')
			rest := m[lastGt+1:]
			if len(rest) == 0 || rest[0] < 'a' || rest[0] > 'z' {
				continue
			}
		}
		// 纯后缀标签（如 ProtA<sup>mut</sup>、max<sub>i</sub>、C<sup>op</sup>、C<sup>a</sup><sub>n</sub>、mod<sup>e</sup><sub>l</sub>、x<sub>i</sub>）
		if hasLead && !hasTrail && !isMidWord {
			openIdx := strings.IndexByte(m, '<')
			stem := m[:openIdx]
			if len(stem) == 1 {
				if stem[0] >= 'A' && stem[0] <= 'Z' {
					continue
				}
				low := strings.ToLower(stripped)
				if len(low) != 2 {
					continue
				}
				if _, ok := jitterCommonTwoLetterWords[low]; !ok {
					continue
				}
			} else {
				if isProtectedIdentifier(stem) {
					continue
				}
				if _, isOp := jitterProtectedMathOps[strings.ToLower(stem)]; isOp {
					continue
				}
			}
		}
		low := strings.ToLower(stripped)
		_, inVocab := vocab[low]
		if !inVocab {
			// 仅真正词中碎裂或双标签（hasLead && hasTrail）允许 edit1 容错；
			// 纯后缀（time<sub>t</sub>）与纯前缀（<sup>a</sup>for）必须精确命中词表。
			if !(hasLead && hasTrail) || len(low) < 4 || len(edit1Candidates(low, vocab)) != 1 {
				continue
			}
		}
		if !isMidWord {
			// 原文中的独立分词也可能是合法科学上下标；仅当确有该歧义时，才要求局部上下文证据支持连读。
			split := alignTokens(jitterStripTagRe.ReplaceAllString(m, " "))
			if sourcePhrases[strings.Join(split, " ")] > 0 && !hasLocalSourcePhrase(i, low, split) {
				continue
			}
		}
		b.WriteString(text[last:l[0]])
		b.WriteString(stripped)
		last = l[1]
		unwrapped++
		if st != nil {
			st.SupSub++
			st.detail(m + " → " + stripped)
		}
	}
	if unwrapped == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}
