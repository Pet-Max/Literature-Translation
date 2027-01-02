// 上下文锚定：全局 token 对齐替换（真词损伤）与局部夹缝兜底。
package repair

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------- 局部锚定

// localContextRepair 全局对齐漂移区的兜底：仅处理 anchorRepair 标记为
// suspect 的词（对齐失锁/跳步时略过的 MD 词）。W 的前词+后词若在原文中
// 夹出唯一中间词 C（C∈词表、编辑距离≤2、C≠W），替换 W。
// 红线：仅处理 suspect 词且 W 不在原文词表中，绝不做无差别全文扫描——
// 夹缝 bigram 在健康区太弱（"the X of" 类搭配遍布全文），放开会误伤合法词
// （如 the→this、coherent→incoherent 或长文中的反义词对替换）。
func localContextRepair(text, orig string, vocab map[string]struct{}, protect map[string]string, st *Stats, suspect map[int]bool) string {
	locs := alignWordRe.FindAllStringIndex(text, -1)
	if len(locs) < 3 {
		return text
	}
	orgTok := alignTokens(orig)
	// 原文 "prev * next" 夹缝索引
	gap := map[string][]string{}
	for k := 1; k+1 < len(orgTok); k++ {
		key := orgTok[k-1] + "\x00" + orgTok[k+1]
		gap[key] = append(gap[key], orgTok[k])
	}
	tok := make([]string, len(locs))
	for k, l := range locs {
		tok[k] = strings.ToLower(text[l[0]:l[1]])
	}
	rep := map[int]string{}
	for i := 1; i+1 < len(tok); i++ {
		if !suspect[i] {
			continue
		}
		w := tok[i]
		origWord := text[locs[i][0]:locs[i][1]]
		if len(w) < 2 || isProtectedIdentifier(origWord) ||
			isAdjacentNonASCIILetter(text, locs[i][0], locs[i][1]) ||
			isAdjacentSupSubFragment(text, locs[i][0], locs[i][1], protect, vocab) {
			continue
		}
		// 红线：仅替换不在词表中的损伤词；原文词表已收录的合法词一律放行，
		// 防止长文档跨页漂移区出现反义词误改与多趟互改震荡。
		if _, inVocab := vocab[w]; inVocab {
			continue
		}
		cands := gap[tok[i-1]+"\x00"+tok[i+1]]
		verbatim := false
		for _, c := range cands {
			if c == w {
				verbatim = true
				break
			}
		}
		if verbatim {
			continue
		}
		cand, amb := "", false
		for _, c := range cands {
			if _, ok := vocab[c]; !ok || !distLE2(w, c) || blockedTarget(c) {
				continue
			}
			// 短词（≤3 字母）禁用 edit2（避免短符号/缩略记号被误改）；
			// 纯辅音 2 字母记号（如 ps/qr）必为数学符号而非截断词，一律放行。
			if len(w) <= 3 && !editDistanceLE1(w, c) {
				continue
			}
			if len(w) <= 2 && !hasASCIIVowel(w) {
				continue
			}
			// 功能词闸与最短闸：拦截 "the→this"、"and→qd" 类误配；
			// 功能词源词与 <3 字符词一律不替换，防止短符号碎片污染正文。
			if _, cFunc := functionWords[c]; cFunc || len(c) < 3 || (len(c) < len(w) && !hasASCIIVowel(c)) {
				continue
			}
			if _, wFunc := functionWords[w]; wFunc {
				continue
			}
			if isORCIDContamination(origWord, w, c) || isTwoCharPureTruncation(w, c) ||
				isMathOrAffixGlue(text, locs[i], protect, w, c, false) {
				continue
			}
			if cand == "" {
				cand = c
			} else if cand != c {
				amb = true
				break
			}
		}
		if cand != "" && !amb {
			rep[i] = cand
		}
	}
	if len(rep) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for k, l := range locs {
		r, ok := rep[k]
		if !ok {
			continue
		}
		word := text[l[0]:l[1]]
		out.WriteString(text[last:l[0]])
		out.WriteString(applyCase(word, r))
		last = l[1]
		st.Ctx++
		st.detail(word + " → " + r + "（局部锚定）")
	}
	out.WriteString(text[last:])
	return out.String()
}

// ---------------------------------------------------------------- 上下文锚定

// alignWordRe 上下文对齐用分词：与原文分词粒度一致（含单字母词），
// 保证两侧 token 流平行（单字母词丢失会造成持续错位）。
var alignWordRe = regexp.MustCompile(`[A-Za-z]+`)

// anchorRepair 真词损伤的上下文锚定替换。MD 与原文 token 序列逐词对齐，
// 分歧块为"MD 单词 ↔ 原文块"时，取块内唯一的词表候选 C（C≠W、编辑距离
// ≤2）替换；多个候选或无候选一律不动。公式占位符是纯数字键，不会进入
// MD token 流；原文中公式位置的字母碎片（如 χ=i(β…) 留下的 i/B/A）会在
// 分歧块内因非词表或非唯一而不参与替换。
// 同时返回 suspect 集：对齐失锁/跳步区间里被略过的 MD 词下标——这些词
// 未获得全局锚定的保护，交给 localContextRepair 兜底。
func anchorRepair(text, orig string, vocab map[string]struct{}, protect map[string]string, st *Stats) (string, map[int]bool) {
	locs := alignWordRe.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return text, nil
	}
	mdTok := make([]string, len(locs))
	for k, l := range locs {
		mdTok[k] = strings.ToLower(text[l[0]:l[1]])
	}
	orgTok := alignTokens(orig)
	// 改写真词前同时比对顺序对齐位置与字面共现位置；图题与表格常相对原文流发生位移。
	sourcePositions := make(map[string][]int)
	for k, word := range orgTok {
		sourcePositions[word] = append(sourcePositions[word], k)
	}

	type anchorEdit struct {
		text    string
		isSplit bool
	}
	rep := map[int]anchorEdit{} // MD 词下标 → 替换/拆分结果
	suspect := map[int]bool{}
	markSuspect := func(from, to int) { // [from, to) MD 词下标
		for k := from; k < to && k < len(mdTok); k++ {
			suspect[k] = true
		}
	}
	i, j := 0, 0
	for i < len(mdTok) && j < len(orgTok) {
		if mdTok[i] == orgTok[j] {
			i++
			j++
			continue
		}
		a, b := resync(mdTok, orgTok, i, j)
		if a < 0 {
			// 大幅错位（MinerU 重排/删段/图片移位）：大窗口向前找下一个
			// 对齐点。单侧跳步（a=0 或 b=0）不产生替换，安全。
			ni, nj, ok := wideSync(mdTok, orgTok, i, j)
			if !ok {
				markSuspect(i, i+1) // 真无法重同步：双侧各让一步防卡死
				i++
				j++
				continue
			}
			markSuspect(i, ni) // 跳步略过的 MD 词未获全局锚定保护
			i, j = ni, nj
			continue
		}
		if a > 1 {
			markSuspect(i+1, i+a) // 分歧块内未被候选替换逻辑覆盖的 MD 词
		}
		if a == 1 && len(mdTok[i]) >= 2 {
			w := mdTok[i]
			origWord := text[locs[i][0]:locs[i][1]]
			if isAdjacentNonASCIILetter(text, locs[i][0], locs[i][1]) ||
				isAdjacentSupSubFragment(text, locs[i][0], locs[i][1], protect, vocab) {
				i += a
				j += b
				continue
			}
			_, wInVocab := vocab[w]
			// 顺序红线：concatSplitWord 必须在 isProtectedIdentifier 之前执行；
			// 末尾单大写字母粘连词（如 nodesK、InM）形态上同样满足驼峰判定，调换顺序会导致有锚点拆分失效。
			if !wInVocab {
				if splitText, ok := concatSplitWord(origWord, w, orgTok[j:j+b]); ok {
					rep[i] = anchorEdit{text: splitText, isSplit: true}
					i += a
					j += b
					continue
				}
			}
			if isProtectedIdentifier(origWord) {
				i += a
				j += b
				continue
			}
			// 1) 让路给合并（defer-to-merge）：若当前词与下一词拼接即成词表词（且至少一侧不在词表），
			//    跳过锚定替换，交由后续 repairProse 完成整词合并（如 signal ing→signaling、refine ment→refinement）。
			if i+1 < len(mdTok) && isMergeableSep(text[locs[i][1]:locs[i+1][0]]) {
				_, nextInVocab := vocab[mdTok[i+1]]
				if !wInVocab || !nextInVocab {
					join := w + mdTok[i+1]
					if _, ok := vocab[join]; ok {
						i += a
						j += b
						continue
					}
				}
			}
			// 2) 词表内合法词仅允许在严格 1:1 对齐（b == 1）下做真词损伤替换（如 over→offer、yields→fields）；
			//    b > 1 时原文分歧块属多词漂移/公式碎片区，禁止改写已在词表中的合法词（如 reports→report、insight→insights）。
			if wInVocab && b != 1 {
				i += a
				j += b
				continue
			}
			// 原文分歧块中已逐词包含当前词 w 时直接放行，防止 drift 区反复互改震荡
			verbatimInBlock := false
			for _, c := range orgTok[j : j+b] {
				if c == w {
					verbatimInBlock = true
					break
				}
			}
			if verbatimInBlock {
				i += a
				j += b
				continue
			}
			cand, ambiguous := "", false
			for _, c := range orgTok[j : j+b] {
				if c == w || len(c) < 3 || (len(c) < len(w) && !hasASCIIVowel(c)) || blockedTarget(c) {
					continue
				}
				// 功能词闸对齐 localContextRepair：PDF 文本层里的两字母
				// 物理符号（BN/Ni/Hf/ii 等）可能进入词表，没有该闸门会把
				// and/of/for 类功能词替换为符号碎片；功能词源词亦一律放行。
				if _, cFunc := functionWords[c]; cFunc {
					continue
				}
				if _, wFunc := functionWords[w]; wFunc {
					continue
				}
				if _, ok := vocab[c]; !ok || !distLE2(w, c) {
					continue
				}
				// 短词（≤3 字母）禁用 edit2，纯辅音 2 字母记号（如 ps/qr）一律放行。
				if len(w) <= 3 && !editDistanceLE1(w, c) {
					continue
				}
				if len(w) <= 2 && !hasASCIIVowel(w) {
					continue
				}
				if isORCIDContamination(origWord, w, c) || isTwoCharPureTruncation(w, c) ||
					isMathOrAffixGlue(text, locs[i], protect, w, c, wInVocab) {
					continue
				}
				if cand == "" {
					cand = c
				} else if cand != c {
					ambiguous = true
					break
				}
			}
			if cand != "" && !ambiguous {
				if !wInVocab || !preferVerbatimSourceContext(mdTok, orgTok, i, j, sourcePositions[w]) {
					rep[i] = anchorEdit{text: cand}
				}
			}
		}
		i += a
		j += b
	}
	if len(rep) == 0 {
		return text, suspect
	}
	var out strings.Builder
	last := 0
	for k, l := range locs {
		r, ok := rep[k]
		if !ok {
			continue
		}
		word := text[l[0]:l[1]]
		out.WriteString(text[last:l[0]])
		if r.isSplit {
			out.WriteString(r.text)
			st.Split++
			st.detail(word + " → " + r.text)
		} else {
			fixed := applyCase(word, r.text)
			out.WriteString(fixed)
			st.Ctx++
			st.detail(word + " → " + fixed)
		}
		last = l[1]
	}
	out.WriteString(text[last:])
	return out.String(), suspect
}

// preferVerbatimSourceContext 比较保留原词与采用对齐替换词两侧的局部上下文证据。
// 替换方向必须在两侧均不少于字面匹配且至少一侧更强，方可覆盖字面共现词；
// 证据冲突或持平时保守保留原词。
func preferVerbatimSourceContext(md, source []string, at, aligned int, positions []int) bool {
	left, right := matchingWordContext(md, source, at, aligned)
	for _, position := range positions {
		l, r := matchingWordContext(md, source, at, position)
		alignedStronger := left >= l && right >= r && (left > l || right > r)
		if l >= 2 && r >= 2 && !alignedStronger {
			return true
		}
	}
	return false
}

// matchingWordContext 统计 md[at] 与 source[position] 两侧连续相同的词数（向左、向右，不含中心），
// 用于衡量候选替换在原文中可得到的局部上下文支持。
func matchingWordContext(md, source []string, at, position int) (left, right int) {
	for at-left-1 >= 0 && position-left-1 >= 0 && md[at-left-1] == source[position-left-1] {
		left++
	}
	for at+right+1 < len(md) && position+right+1 < len(source) && md[at+right+1] == source[position+right+1] {
		right++
	}
	return left, right
}

// isORCIDContamination 拦截 PDF 文本层中 ORCID 绿标 "iD" 粘连到作者姓氏末尾的污染
// （如 Li → Liid、Wu → Wuid、Alder → Alderid、Bram → Bramid）。
// 仅对首字母大写、其余全小写的专名/姓氏生效，不误伤普通小写英文词（如 flu → fluid）。
func isORCIDContamination(origWord, wLower, candLower string) bool {
	if len(origWord) < 2 || candLower != wLower+"id" {
		return false
	}
	if origWord[0] < 'A' || origWord[0] > 'Z' {
		return false
	}
	for k := 1; k < len(origWord); k++ {
		if origWord[k] < 'a' || origWord[k] > 'z' {
			return false
		}
	}
	return true
}

// isTwoCharPureTruncation 拦截把较长词首尾纯截断 2 字符的锚定误改
// （如 efficiently→ficiently、mmwave→wave、below→low、another→other）；
// 保留 1 字符去噪真修（如 emay→may、esuch→such、hdemonstrate→demonstrate）。
func isTwoCharPureTruncation(wLower, candLower string) bool {
	return len(wLower)-len(candLower) == 2 &&
		(strings.HasPrefix(wLower, candLower) || strings.HasSuffix(wLower, candLower))
}

// isMathOrAffixGlue 拦截 PDF 文本层把紧邻公式角标/前缀粘到正文词上的污染：
//   - 若源词已在词表中，纯加 1–2 字符非屈折前后缀一律拦截（如 true→trueo、lim→limn/limt、Item→Itemj、div→krdiv）；
//   - 若源词紧邻冻结公式占位符且所加 1–2 字符在对应侧公式中出现，即使源词不在词表亦拦截（如 li $m_r$→limr）。
func isMathOrAffixGlue(text string, loc []int, protect map[string]string, wLower, candLower string, wInVocab bool) bool {
	diff := len(candLower) - len(wLower)
	if diff != 1 && diff != 2 {
		return false
	}
	isPrefix := strings.HasSuffix(candLower, wLower)
	isSuffix := strings.HasPrefix(candLower, wLower)
	if !isPrefix && !isSuffix {
		return false
	}
	added := ""
	if isSuffix {
		added = candLower[len(wLower):]
	} else {
		added = candLower[:diff]
	}
	// 豁免双写辅音连字修复（如 if→iff、of→off、ful→full、staf→staff），
	// 这类情形属于连字识别吞掉 ff/ll 之一，而非紧邻公式角标粘连。
	if isSuffix && len(added) == 1 && len(wLower) >= 2 &&
		wLower[len(wLower)-1] == added[0] && (added == "f" || added == "l") {
		return false
	}
	if wInVocab {
		if isSuffix && (added == "s" || added == "es" || added == "ed" || added == "d") {
			return false
		}
		return true
	}
	if len(protect) == 0 {
		return false
	}
	if isSuffix && (adjacentFormulaHasLetters(text, loc[1], +1, protect, added) ||
		adjacentTagAffixHasLetters(text, loc[1], +1, protect, added) ||
		(len(added) == 2 && !isCommonTwoCharSuffix(added) && adjacentFormulaHasLetters(text, loc[1], +1, protect, added[:1]))) {
		return true
	}
	if isPrefix && (adjacentFormulaHasLetters(text, loc[0], -1, protect, added) ||
		adjacentTagAffixHasLetters(text, loc[0], -1, protect, added)) {
		return true
	}
	return false
}

// isCommonTwoCharSuffix 报告 s 是否为常见英文双字母后缀（ed、er、es、ly 等），
// 供 isMathOrAffixGlue 避免将带常见词尾的连续词误判为词缀粘连。
func isCommonTwoCharSuffix(s string) bool {
	switch s {
	case "ed", "er", "es", "ly", "al", "en", "ic", "ty", "ry", "or":
		return true
	}
	return false
}

// isAdjacentNonASCIILetter 检查 ASCII 词段 [start, end) 是否紧邻非 ASCII Unicode 字母
// （如带重音拉丁词 résumé、théorie、naïve）。
// 仅按 [A-Za-z] 切词会拆开非 ASCII 重音词，此处按整词跳过。
func isAdjacentNonASCIILetter(text string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(text[:start])
		if r >= 0x80 && unicode.IsLetter(r) {
			return true
		}
	}
	if end < len(text) {
		r, _ := utf8.DecodeRuneInString(text[end:])
		if r >= 0x80 && unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// isSupSubTag 报告 raw（不区分大小写）是否为 <sup>/<sub> 的开闭标签之一。
func isSupSubTag(raw string) bool {
	switch strings.ToLower(raw) {
	case "<sup>", "</sup>", "<sub>", "</sub>":
		return true
	}
	return false
}

// readSlotAt 若 text[pos:] 以冻结槽位 \x00...\x00 开头且存在于 protect，返回 (raw, endPos, true)。
func readSlotAt(text string, pos int, protect map[string]string) (string, int, bool) {
	if pos < 0 || pos >= len(text) || text[pos] != 0 {
		return "", pos, false
	}
	rel := strings.IndexByte(text[pos+1:], 0)
	if rel <= 0 {
		return "", pos, false
	}
	end := pos + 1 + rel + 1
	raw, ok := protect[text[pos:end]]
	if !ok {
		return "", pos, false
	}
	return raw, end, true
}

// readSlotBefore 若 text[:pos] 以冻结槽位 \x00...\x00 结尾且存在于 protect，返回 (raw, startPos, true)。
func readSlotBefore(text string, pos int, protect map[string]string) (string, int, bool) {
	if pos <= 2 || pos > len(text) || text[pos-1] != 0 {
		return "", pos, false
	}
	start := strings.LastIndexByte(text[:pos-1], 0)
	if start < 0 {
		return "", pos, false
	}
	raw, ok := protect[text[start:pos]]
	if !ok {
		return "", pos, false
	}
	return raw, start, true
}

// isAdjacentSupSubFragment 判断词段 [start, end) 是否处于零空白 <sup>/<sub> 拆分的合法词内
// （如 com<sub>p</sub>lexit<sub>y</sub>、<sub>p</sub>roofs、surroundin<sub>g</sub>、meas<sub>u</sub>red）。
// 仅在零空白连续段内确有 sup/sub 标签且剥离标签后拼接成词表合法词时返回 true。
func isAdjacentSupSubFragment(text string, start, end int, protect map[string]string, vocab map[string]struct{}) bool {
	if len(protect) == 0 || len(vocab) == 0 {
		return false
	}
	l, r := start, end
	hasTag := false
	for l > 0 {
		if isASCIILetter(text[l-1]) {
			l--
			continue
		}
		if raw, prev, ok := readSlotBefore(text, l, protect); ok && isSupSubTag(raw) {
			hasTag = true
			l = prev
			continue
		}
		break
	}
	for r < len(text) {
		if isASCIILetter(text[r]) {
			r++
			continue
		}
		if raw, next, ok := readSlotAt(text, r, protect); ok && isSupSubTag(raw) {
			hasTag = true
			r = next
			continue
		}
		break
	}
	if !hasTag {
		return false
	}
	var joined strings.Builder
	for p := l; p < r; {
		if isASCIILetter(text[p]) {
			c := text[p]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			joined.WriteByte(c)
			p++
			continue
		}
		if _, next, ok := readSlotAt(text, p, protect); ok {
			p = next
			continue
		}
		p++
	}
	_, ok := vocab[joined.String()]
	return ok
}

// adjacentTagAffixHasLetters 检查紧贴（零空白）词段一侧的 <sup>...</sup> / <sub>...</sub>
// 内字母是否恰好等于被粘连的前/后缀 letters（如 <sup>a</sup>Institute、map<sub>D</sub>）。
func adjacentTagAffixHasLetters(text string, pos, dir int, protect map[string]string, letters string) bool {
	if len(protect) == 0 || letters == "" {
		return false
	}
	if dir > 0 {
		raw, p, ok := readSlotAt(text, pos, protect)
		if !ok || (strings.ToLower(raw) != "<sup>" && strings.ToLower(raw) != "<sub>") {
			return false
		}
		var inner strings.Builder
		for p < len(text) && inner.Len() < 8 {
			if rawSlot, nextP, okSlot := readSlotAt(text, p, protect); okSlot {
				if strings.ToLower(rawSlot) == "</sup>" || strings.ToLower(rawSlot) == "</sub>" {
					break
				}
				p = nextP
				continue
			}
			if isASCIILetter(text[p]) {
				c := text[p]
				if c >= 'A' && c <= 'Z' {
					c += 'a' - 'A'
				}
				inner.WriteByte(c)
			}
			p++
		}
		return strings.HasPrefix(inner.String(), letters)
	}
	raw, p, ok := readSlotBefore(text, pos, protect)
	if !ok || (strings.ToLower(raw) != "</sup>" && strings.ToLower(raw) != "</sub>") {
		return false
	}
	var rev []byte
	for p > 0 && len(rev) < 8 {
		if rawSlot, prevP, okSlot := readSlotBefore(text, p, protect); okSlot {
			if strings.ToLower(rawSlot) == "<sup>" || strings.ToLower(rawSlot) == "<sub>" {
				break
			}
			p = prevP
			continue
		}
		p--
		if isASCIILetter(text[p]) {
			c := text[p]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			rev = append(rev, c)
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return strings.HasSuffix(string(rev), letters)
}

var latexCmdNameRe = regexp.MustCompile(`\\[A-Za-z]+`)

// adjacentFormulaHasLetters 检查位置 pos 紧邻侧（dir=+1 向右，dir=-1 向左）的冻结公式
// 剥离 LaTeX 命令名（如 \frac、\infty）后的边界变量字母是否以 letters 开头（右侧）或结尾（左侧）。
func adjacentFormulaHasLetters(text string, pos, dir int, protect map[string]string, letters string) bool {
	var key string
	if dir > 0 {
		p := pos
		for p < len(text) && p-pos <= 4 && (text[p] == ' ' || text[p] == '\t' || text[p] == '(' || text[p] == '_' || text[p] == '-') {
			p++
		}
		if p < len(text) && text[p] == 0 {
			end := strings.IndexByte(text[p+1:], 0)
			if end > 0 {
				key = text[p : p+1+end+1]
			}
		} else if strings.HasPrefix(text[p:], "⟦:") {
			if end := strings.Index(text[p:], "⟧"); end > 0 {
				key = text[p : p+end+len("⟧")]
			}
		}
	} else {
		p := pos
		for p > 0 && pos-p <= 4 && (text[p-1] == ' ' || text[p-1] == '\t' || text[p-1] == ')' || text[p-1] == '_' || text[p-1] == '-') {
			p--
		}
		if p > 0 && text[p-1] == 0 {
			start := strings.LastIndexByte(text[:p-1], 0)
			if start >= 0 {
				key = text[start:p]
			}
		} else if strings.HasSuffix(text[:p], "⟧") {
			if start := strings.LastIndex(text[:p], "⟦:"); start >= 0 {
				key = text[start:p]
			}
		}
	}
	if key == "" {
		return false
	}
	raw, ok := protect[key]
	if !ok || (!strings.Contains(raw, "$") && !strings.Contains(raw, `\(`) && !strings.Contains(raw, `\[`)) {
		return false
	}
	// 右侧公式若以括号参数开头（如 $(f,g)$、$(\mathcal{F})$），为函数调用参数而非紧贴裸变量角标
	if dir > 0 {
		body := raw
		switch {
		case strings.HasPrefix(body, "$$"):
			body = body[2:]
		case strings.HasPrefix(body, "$"):
			body = body[1:]
		case strings.HasPrefix(body, `\(`) || strings.HasPrefix(body, `\[`):
			body = body[2:]
		}
		body = strings.TrimLeft(body, " \t\n\r")
		if len(body) > 0 && (body[0] == '(' || body[0] == '[') {
			return false
		}
	}
	// 先剥离 LaTeX 命令名（\frac/\infty/\alpha 等），仅保留公式中的裸变量字母
	stripped := latexCmdNameRe.ReplaceAllString(raw, "")
	var vars strings.Builder
	for i := 0; i < len(stripped); i++ {
		c := stripped[i]
		if c >= 'a' && c <= 'z' {
			vars.WriteByte(c)
		} else if c >= 'A' && c <= 'Z' {
			vars.WriteByte(c + ('a' - 'A'))
		}
	}
	v := vars.String()
	if dir > 0 {
		return strings.HasPrefix(v, letters)
	}
	return strings.HasSuffix(v, letters)
}

func hasASCIIVowel(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'a', 'e', 'i', 'o', 'u', 'y', 'A', 'E', 'I', 'O', 'U', 'Y':
			return true
		}
	}
	return false
}

// concatSplitWord 检查小写词 w 是否唯一匹配原文分歧块中相邻 2 或 3 个 token 的拼接；
// 按 token 字节长度切片 origWord 以保留各段原始大小写（如 nodesK→nodes K）。
// 豁免 ≤2 字符短词（如 pf）与“单字母 + 无元音辅音簇”（保护无元音晶体学空间群如 Pbcm/Pnnm）。
func concatSplitWord(origWord, w string, block []string) (string, bool) {
	if len(w) <= 2 {
		return "", false
	}
	found := ""
	record := func(parts []string) bool {
		if len(parts) == 2 && len(parts[0]) == 1 && !hasASCIIVowel(parts[1]) {
			return false
		}
		if found == "" {
			found = strings.Join(parts, " ")
			return true
		}
		return found == strings.Join(parts, " ")
	}
	for k := 0; k+1 < len(block); k++ {
		if len(block[k])+len(block[k+1]) == len(w) && block[k]+block[k+1] == w {
			p1 := len(block[k])
			if !record([]string{origWord[:p1], origWord[p1:]}) {
				return "", false
			}
		}
		if k+2 < len(block) && len(block[k])+len(block[k+1])+len(block[k+2]) == len(w) &&
			block[k]+block[k+1]+block[k+2] == w {
			p1 := len(block[k])
			p2 := p1 + len(block[k+1])
			if !record([]string{origWord[:p1], origWord[p1:p2], origWord[p2:]}) {
				return "", false
			}
		}
	}
	return found, found != ""
}

// resync 在分歧处向前窗口搜索重同步点：MD 前进 a、原文前进 b 后两序列
// 再次对齐。a/b 各限 8，按总步数从小到大试；同步数内先试两侧都前进
// （真词损伤是 1:1 替换，平衡对齐优先），再试单侧跳步（公式碎片在原文
// 留下的多余 token），否则受损词会抢先对齐到原文后文的同形词上。
// 找不到返回 -1。
func resync(md, org []string, i, j int) (int, int) {
	for d := 1; d <= 16; d++ {
		for a := 1; a < d && a <= 8; a++ {
			b := d - a
			if b > 8 {
				continue
			}
			si, sj := i+a, j+b
			if si < len(md) && sj < len(org) && md[si] == org[sj] && agreed(md, org, si, sj) {
				return a, b
			}
		}
		for _, ab := range [][2]int{{0, d}, {d, 0}} {
			if ab[0] > 8 || ab[1] > 8 {
				continue
			}
			si, sj := i+ab[0], j+ab[1]
			if si < len(md) && sj < len(org) && md[si] == org[sj] && agreed(md, org, si, sj) {
				return ab[0], ab[1]
			}
		}
	}
	return -1, -1
}

// wideSync 大窗口重同步：小窗口失败后，向前 ≤300 token 找 MD 当前词或
// 原文当前词的再次出现。跳步窗口大，只接受严格的双 token 确认（或序列
// 末尾）——弱确认会把漂移区锁到同形词的错误出现位置上。
// 跳过的纯单侧 token 块不参与替换。
func wideSync(md, org []string, i, j int) (int, int, bool) {
	for jj := j + 1; jj < len(org) && jj <= j+300; jj++ {
		if org[jj] == md[i] && agreedStrict(md, org, i, jj) {
			return i, jj, true
		}
	}
	for ii := i + 1; ii < len(md) && ii <= i+300; ii++ {
		if md[ii] == org[j] && agreedStrict(md, org, ii, j) {
			return ii, j, true
		}
	}
	return i, j, false
}

// agreed 对齐确认（resync 窗口 ≤8 用）：连续命中 2 个 token；或已到双
// 序列末尾；或 ≥5 字母的强锚词可单 token 确认。
func agreed(md, org []string, i, j int) bool {
	two := i+1 < len(md) && j+1 < len(org) && md[i+1] == org[j+1]
	eof := i == len(md)-1 && j == len(org)-1
	return two || eof || len(md[i]) >= 5
}

// agreedStrict 同步确认的严格口径：连续命中 2 个 token，或已到双序列
// 末尾（供 wideSync 大跳步使用）。
func agreedStrict(md, org []string, i, j int) bool {
	two := i+1 < len(md) && j+1 < len(org) && md[i+1] == org[j+1]
	eof := i == len(md)-1 && j == len(org)-1
	return two || eof
}

// alignTokens 原文分词（小写）：先去行尾连字符（与 BuildVocab 同规则），
// 再按非字母切分，保留单字母 token 以对齐公式碎片。
func alignTokens(orig string) []string {
	var toks []string
	for _, t := range tokenSplit.Split(dehyphenate(orig), -1) {
		if t != "" {
			toks = append(toks, strings.ToLower(t))
		}
	}
	return toks
}

// distLE2 编辑距离 ≤2（两行 DP，行最小值提前退出）。
func distLE2(a, b string) bool {
	if a == b {
		return false
	}
	la, lb := len(a), len(b)
	d := la - lb
	if d < 0 {
		d = -d
	}
	if d > 2 {
		return false
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		rowMin := cur[0]
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := prev[j] + 1
			if u := cur[j-1] + 1; u < v {
				v = u
			}
			if u := prev[j-1] + cost; u < v {
				v = u
			}
			cur[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > 2 {
			return false
		}
		prev, cur = cur, prev
	}
	return prev[lb] <= 2
}
