// supsub.go — 散文级 HTML 上下标解包：MinerU 的 VLM 偶发把整句话包成
// 前面一个游离字符的下标（实证：摘要末句
// "Our results h<sub>demonstrate that thermal machines …</sub>"，PDF 文本层
// 证实原句并无 h）；LLM 翻译也可能把整句译文保留在下标标签内。合法上下
// 标都很短——化学式（H<sub>2</sub>O）、变量角标（ω<sub>r</sub>）、作者角
// 标（<sup>1,</sup> <sup>∗</sup>）——内容超长即判定为误包：去标签保留内
// 容，交回词级校准收尾（解包后可能粘连出的 "hdemonstrate" 与
// "demonstrate" 恰为编辑距离 1，唯一候选时由拼写规则自动修正）。
package repair

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	proseSupRe = regexp.MustCompile(`<sup>(.*?)</sup>`)
	proseSubRe = regexp.MustCompile(`<sub>(.*?)</sub>`)
)

const (
	// supsubMaxRunes 拉丁内容长度上限（rune 计）：合法角标是记号不是句子。
	supsubMaxRunes = 30
	// supsubMaxCJK 含 CJK 内容的字符数上限：中文正文没有词间空格（词数
	// 判据失效）且单字信息密度高，合法角标几乎不会超过数字或单字，超过
	// 即散文误包——判据放宽会重新放出「整句小号下标」。
	supsubMaxCJK = 4
)

// IsProseSupSub 判断 sup/sub 内容是否散文误包（通用形态判据，与文献无关）：
// 拉丁按长度/词数计，CJK 按字符数计。repair 的解包与 render 的白名单回填
// 共用本判据，保证校准层与排版层口径一致。
func IsProseSupSub(content string) bool {
	if utf8.RuneCountInString(content) > supsubMaxRunes || len(strings.Fields(content)) > 4 {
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
	return false
}

// unwrapProseSupSub 解包散文级上下标（含交替小型大写 <sub> 碎裂还原），st.SupSub 计数。
// 在 Calibrate 的结构性还原阶段调用（与表格转换同类：无损、先于词级修复）。
func unwrapProseSupSub(text string, st *Stats) string {
	unwrap := func(openTag, closeTag string) func(string) string {
		return func(m string) string {
			content := strings.TrimSuffix(strings.TrimPrefix(m, openTag), closeTag)
			if !IsProseSupSub(content) {
				return m // 短内容：合法上下标，原样保留
			}
			st.SupSub++
			st.detail(m + " → " + content)
			return content
		}
	}
	text = proseSupRe.ReplaceAllStringFunc(text, unwrap("<sup>", "</sup>"))
	text = proseSubRe.ReplaceAllStringFunc(text, unwrap("<sub>", "</sub>"))
	text = unwrapSmallCapsSub(text, st)
	return text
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

// unwrapSmallCapsSub 还原被 MinerU 拆成交替 <sub> 片段的小型大写（\textsc{}）片段
// （如 "N<sub>o</sub>t<sub>es :</sub> Si<sub>mu</sub>l<sub>a</sub>ti<sub>on resu</sub>lt<sub>s</sub>"）。
// 按局部簇统计：同一簇内至少存在 3 处纯小写 ASCII <sub> 片段，且至少 2 处存在真实词内碎裂证据
// （后接小写字母、与前一个 <sub> 同词交替、或片段内部含空格）时才解包该簇；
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
				content := line[l[2]:l[3]]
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
				if nextLower || sameWordPrev || strings.ContainsRune(content, ' ') {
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
			st.SupSub += unwrapped
			st.detail("small-caps <sub> 还原")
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
