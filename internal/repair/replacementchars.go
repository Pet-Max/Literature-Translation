// 替换符还原：对上游解析器将原 PDF 中合法的数学字母/希腊字符损毁为 U+FFFD 的情形，
// 以原生 PDF 文本层（orig）为唯一依据做强上下文锚定恢复；原 PDF 本身也缺失字符
// （同位置为 U+FFFD、PUA 或空/多义）时保持原样不动。
package repair

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// replRunRe 匹配完整的连续 U+FFFD 段，避免将 3–4 字符数学符号段切片为 2+1 导致两侧互为停界失败。
var replRunRe = regexp.MustCompile(`\x{FFFD}+`)

// fixReplacementChars 基于原文 PDF 文本层强上下文锚定恢复 1–4 个连续 U+FFFD。
// 与 controlchars 一致：跳过代码区与 URL；要求前+后有效词总量 >=3（且两侧各 >=1 词），
// 原文全部命中点须一致产出相同符号，且非 U+FFFD/PUA/控制码，方才写回。
// 内部迭代至不动点（最多 4 轮），确保相邻 U+FFFD 恢复后解除互相遮蔽时单次调用即幂等。
func fixReplacementChars(md, orig string, st *Stats) string {
	if !strings.ContainsRune(md, '\uFFFD') || orig == "" {
		return md
	}
	for pass := 0; pass < 4; pass++ {
		next := fixReplacementCharsPass(md, orig, st)
		if next == md || !strings.ContainsRune(next, '\uFFFD') {
			return next
		}
		md = next
	}
	return md
}

// fixReplacementCharsPass 执行一轮 U+FFFD 恢复：先冻结代码区、链接与 URL，再对每个
// 替换符连续段取前后各 3 个词作为锚点，在原文中定位唯一一致的片段并格式化后写回；
// 位于 GFM 管道表格行内的恢复结果对其中的 | 按语境转义（正文写成 \|，行内数学写成 \vert），避免拆分单元格。
func fixReplacementCharsPass(md, orig string, st *Stats) string {
	prot := map[string]string{}
	n := 0
	keep := func(s string) string {
		if strings.ContainsRune(s, 0) {
			return s
		}
		n++
		key := fmt.Sprintf("\x00R%d\x00", n)
		prot[key] = s
		return key
	}
	work := protectCode(md, keep)
	work = freezeLinksAndURLsBeforeMath(work, keep)
	work = freezeLinkTargetsAfterMath(work, keep)

	locs := replRunRe.FindAllStringIndex(work, -1)
	if len(locs) == 0 {
		return unfreeze(work, prot)
	}
	inlineRanges := inlineDollarRanges(work)
	inMath := func(pos int) bool {
		for _, r := range inlineRanges {
			if pos >= r[0] && pos < r[1] {
				return true
			}
		}
		return false
	}

	masked := maskReplacementContextSameLen(work)
	type repl struct {
		start, end int
		text       string
		note       string
	}
	var repls []repl
	for _, l := range locs {
		runCount := utf8.RuneCountInString(work[l[0]:l[1]])
		if runCount < 1 || runCount > 4 {
			continue
		}
		before := adjacentMaskedWords(masked[:l[0]], false, 3)
		after := adjacentMaskedWords(masked[l[1]:], true, 3)
		if !hasStrongReplacementContext(before, after) {
			continue
		}
		mid, ok := replacementAnchorWithFallback(orig, before, after, runCount)
		if !ok {
			continue
		}
		inM := inMath(l[0])
		rep, okConv := formatRecoveredSymbol(mid, inM)
		if !okConv {
			continue
		}
		if strings.ContainsRune(rep, '|') && inPipeTableRow(work, l[0]) {
			if inM {
				nextLetter := l[1] < len(work) && isASCIILetterByte(work[l[1]])
				rep = escapePipeInTableMath(rep, nextLetter)
			} else if len(rep) >= 2 && rep[0] == '$' && rep[len(rep)-1] == '$' {
				rep = escapePipeInTableMath(rep, false)
			} else {
				rep = strings.ReplaceAll(rep, "|", `\|`)
			}
		}
		if inM && endsWithTeXCtrlWord(rep) && l[1] < len(work) && isASCIILetterByte(work[l[1]]) {
			rep += " "
		}
		repls = append(repls, repl{
			start: l[0],
			end:   l[1],
			text:  rep,
			note:  fmt.Sprintf("替换符 U+FFFD×%d → %s", runCount, rep),
		})
	}
	for i := len(repls) - 1; i >= 0; i-- {
		r := repls[i]
		work = work[:r.start] + r.text + work[r.end:]
		st.Syms++
		st.detail(r.note)
	}
	return unfreeze(work, prot)
}

var (
	replProtRe         = regexp.MustCompile(`\x00[A-Za-z]*\d+\x00`)
	replSciProtRe      = regexp.MustCompile(`⟦:\d+⟧`)
	replGreekPUARe     = regexp.MustCompile(`[\x{0370}-\x{03FF}\x{E000}-\x{F8FF}\x{FFFD}]`)
	replNonASCIIWordRe = regexp.MustCompile(`[A-Za-z0-9]*[^\x00-\x7F\p{P}\p{S}\s][A-Za-z0-9]*`)
	replParaBrkRe      = regexp.MustCompile(`\r?\n\s*\r?\n`)
	replTeXCmdRe       = regexp.MustCompile(`\\[A-Za-z]+`)
	gfmDelimiterRowRe  = regexp.MustCompile(`^\s*(?:\|\s*:?-+:?\s*(?:\|\s*:?-+:?\s*)*\|?|:?-+:?\s*\|\s*(?::?-+:?\s*(?:\|\s*:?-+:?\s*)*\|?)?)\s*$`)
)

// escapePipeInTableMath 把 GFM 管道表格行内数学区中的 | 替换为 \vert，
// 避免被 Markdown 表格解析器拆成列分隔符，同时避免写成 \| 被 KaTeX/Typst 渲染成双竖线范数。
func escapePipeInTableMath(rep string, nextIsASCIILetter bool) string {
	var b strings.Builder
	b.Grow(len(rep) + 8)
	for i := 0; i < len(rep); i++ {
		if rep[i] != '|' {
			b.WriteByte(rep[i])
			continue
		}
		b.WriteString(`\vert`)
		if i+1 < len(rep) {
			if isASCIILetterByte(rep[i+1]) {
				b.WriteByte(' ')
			}
		} else if nextIsASCIILetter {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// stripBlockquotePrefix 剥离行首重复的 Markdown 引用块前缀（如 "> "、"> > "）。
func stripBlockquotePrefix(line string) string {
	for {
		trimmed := strings.TrimLeft(line, " \t")
		if !strings.HasPrefix(trimmed, ">") {
			return trimmed
		}
		line = strings.TrimPrefix(trimmed[1:], " ")
	}
}

// inPipeTableRow 报告 s 的 pos 字节所在行是否为 GFM 管道表格的表头行或任意数据行（含引用块内表格与单列表格）：
// 当前行（剥离引用前缀后）须含 |，且紧邻下一行是分隔行（表头行），或向上沿连续含 | 行可抵达分隔行（数据行）。
func inPipeTableRow(s string, pos int) bool {
	ls := strings.LastIndexByte(s[:pos], '\n') + 1
	le := strings.IndexByte(s[ls:], '\n')
	if le < 0 {
		le = len(s)
	} else {
		le += ls
	}
	cur := stripBlockquotePrefix(strings.TrimRight(s[ls:le], "\r"))
	if !strings.ContainsRune(cur, '|') {
		return false
	}
	if le < len(s) {
		ne := strings.IndexByte(s[le+1:], '\n')
		if ne < 0 {
			ne = len(s)
		} else {
			ne += le + 1
		}
		next := stripBlockquotePrefix(strings.TrimRight(s[le+1:ne], "\r"))
		if gfmDelimiterRowRe.MatchString(next) {
			return true
		}
	}
	for curStart := ls; curStart > 0; {
		prevEnd := curStart - 1
		prevStart := strings.LastIndexByte(s[:prevEnd], '\n') + 1
		prev := stripBlockquotePrefix(strings.TrimRight(s[prevStart:prevEnd], "\r"))
		if gfmDelimiterRowRe.MatchString(prev) {
			return true
		}
		if !strings.ContainsRune(prev, '|') {
			break
		}
		curStart = prevStart
	}
	return false
}

// maskReplacementContextSameLen 在与 work 等长的字节视图中一次性将受保护区块、
// 科学公式占位、数学公式、HTML 标签、其他缺失/私用字符、含非 ASCII 字母词与段落分隔
// 原位涂成停界字节 0x01（保持 1:1 字节偏移），使循环仅做 O(1) 贴邻词扫描。
func maskReplacementContextSameLen(s string) []byte {
	masked := []byte(s)
	fillStop := func(re *regexp.Regexp) {
		for _, loc := range re.FindAllIndex(masked, -1) {
			for i := loc[0]; i < loc[1]; i++ {
				masked[i] = 0x01
			}
		}
	}
	fillStop(replProtRe)
	fillStop(replSciProtRe)
	fillStop(dispRe)
	// 不涂抹自身包含 U+FFFD 的行内公式，使公式内的 U+FFFD 仍能锚定外侧英文上下文并走 alreadyInMath 路径；
	// 但涂抹其中的 LaTeX 控制词（如 \in、\to、\bar、\max），避免命令名泄漏为散文锚词引发误匹配。
	for _, loc := range inlineRe.FindAllIndex(masked, -1) {
		seg := s[loc[0]:loc[1]]
		if strings.ContainsRune(seg, '\uFFFD') {
			for _, cloc := range replTeXCmdRe.FindAllStringIndex(seg, -1) {
				for i := loc[0] + cloc[0]; i < loc[0]+cloc[1]; i++ {
					masked[i] = 0x01
				}
			}
			continue
		}
		for i := loc[0]; i < loc[1]; i++ {
			masked[i] = 0x01
		}
	}
	fillStop(tagRe)
	fillStop(replGreekPUARe)
	fillStop(replNonASCIIWordRe)
	fillStop(replParaBrkRe)
	return masked
}

func isASCIILetterByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isASCIIAlnumByte(b byte) bool {
	return isASCIILetterByte(b) || (b >= '0' && b <= '9')
}

// adjacentMaskedWords 从已涂抹停界字节 0x01 的视图中，按 forward 方向提取紧邻的最多 limit 个 ASCII 字母数字词。
func adjacentMaskedWords(buf []byte, forward bool, limit int) []string {
	var out []string
	if forward {
		for i := 0; i < len(buf); {
			if buf[i] == 0x01 {
				break
			}
			if !isASCIIAlnumByte(buf[i]) {
				i++
				continue
			}
			start := i
			for i < len(buf) && isASCIIAlnumByte(buf[i]) {
				i++
			}
			out = append(out, string(buf[start:i]))
			if len(out) >= limit {
				break
			}
		}
		return out
	}
	for i := len(buf) - 1; i >= 0; {
		if buf[i] == 0x01 {
			break
		}
		if !isASCIIAlnumByte(buf[i]) {
			i--
			continue
		}
		end := i + 1
		for i >= 0 && isASCIIAlnumByte(buf[i]) {
			i--
		}
		out = append(out, string(buf[i+1:end]))
		if len(out) >= limit {
			break
		}
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}

// hasStrongReplacementContext 校验前后锚词是否满足强上下文门槛（两侧均非空、总词数 ≥3、含字母词且总字节 ≥4）。
func hasStrongReplacementContext(before, after []string) bool {
	if len(before) == 0 || len(after) == 0 || len(before)+len(after) < 3 {
		return false
	}
	hasAlphaWord := false
	totalBytes := 0
	for _, w := range before {
		totalBytes += len(w)
		if wordRe.MatchString(w) {
			hasAlphaWord = true
		}
	}
	for _, w := range after {
		totalBytes += len(w)
		if wordRe.MatchString(w) {
			hasAlphaWord = true
		}
	}
	return hasAlphaWord && totalBytes >= 4
}

// replacementAnchorWithFallback 先用完整 3+3 上下文锚定；若因原 PDF 跨行断词等原因未命中，
// 按 2+2 → 2+1 → 1+2 顺序回退（仍严格满足 hasStrongReplacementContext 与原文唯一一致匹配）。
func replacementAnchorWithFallback(orig string, before, after []string, wantRunes int) (string, bool) {
	if mid, ok, matched := replacementAnchorStatus(orig, before, after, wantRunes); matched {
		return mid, ok
	}
	type pair struct{ nb, na int }
	for _, p := range []pair{{2, 2}, {2, 1}, {1, 2}} {
		if len(before) < p.nb || len(after) < p.na {
			continue
		}
		bSub := before[len(before)-p.nb:]
		aSub := after[:p.na]
		if len(bSub) == len(before) && len(aSub) == len(after) {
			continue
		}
		if !hasStrongReplacementContext(bSub, aSub) {
			continue
		}
		if mid, ok, matched := replacementAnchorStatus(orig, bSub, aSub, wantRunes); matched {
			return mid, ok
		}
	}
	return "", false
}

// replacementAnchorStatus 在 orig 中定位 before...after 之间的符号片段，并区分
// "上下文未命中"（matched=false）与"命中但多义或不安全"（matched=true, ok=false），
// 回退到更短上下文时不得覆盖已有的多义结论。要求所有命中位置产出完全相同的非空合法片段，
// 且基础字符数恰好等于 wantRunes，并排除 U+FFFD、PUA 与控制字符。
func replacementAnchorStatus(orig string, before, after []string, wantRunes int) (mid string, ok, matched bool) {
	if len(before) == 0 || len(after) == 0 || wantRunes < 1 {
		return "", false, false
	}
	sep := `[^\p{L}\p{N}]+`
	var b strings.Builder
	b.WriteString(`(?i)^\b`)
	for i, w := range before {
		b.WriteString(regexp.QuoteMeta(w) + `\b`)
		if i+1 < len(before) {
			b.WriteString(sep)
		}
	}
	// 容许符号前后紧邻标点/空格或无空白贴连后续词（如 "𝑐is"），但不吞掉组合重音符 \p{Mn}、通用符号 \p{S}、U+FFFD 与私用区
	b.WriteString(`[^\p{L}\p{N}\p{Mn}\p{S}\x{FFFD}\x{E000}-\x{F8FF}]*?([^\s,;:.!?()\[\]{}"'«»<>]{1,12}?)[^\p{L}\p{N}\p{Mn}\p{S}\x{FFFD}\x{E000}-\x{F8FF}]*?\b`)
	for i, w := range after {
		b.WriteString(regexp.QuoteMeta(w) + `\b`)
		if i+1 < len(after) {
			b.WriteString(sep)
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return "", false, false
	}
	// 从首个锚词的每次出现处起扫，兼顾重叠窗口；先做锚词定位可避免反复全篇扫描剩余 PDF 原文。
	starts := regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(before[0])+`\b`).FindAllStringIndex(orig, -1)
	chosen := ""
	for _, start := range starts {
		m := re.FindStringSubmatch(orig[start[0]:])
		if m == nil {
			continue
		}
		matched = true
		cand := strings.TrimSpace(m[1])
		if cand == "" {
			return "", false, true
		}
		if chosen == "" {
			chosen = cand
		} else if chosen != cand {
			return "", false, true
		}
	}
	if !matched {
		return "", false, false
	}
	baseCount := 0
	for _, r := range chosen {
		if unicode.Is(unicode.Mn, r) {
			if _, ok := combiningAccentTeX(r); !ok {
				return "", false, true
			}
			continue
		}
		if !isSafeRecoveredRune(r) {
			return "", false, true
		}
		baseCount++
	}
	if baseCount != wantRunes {
		return "", false, true
	}
	return chosen, true, true
}

// isSafeRecoveredRune 报告候选码点是否可安全写回正文/公式（放行字母、符号与数学数字，拒绝控制符、空白、U+FFFD 与私用区）。
func isSafeRecoveredRune(r rune) bool {
	if r == '\uFFFD' || r == '$' || r == '`' || unicode.IsControl(r) || unicode.IsSpace(r) {
		return false
	}
	// 拒绝任何私用区字符（U+E000–F8FF、Plane 15/16）
	if (r >= 0xE000 && r <= 0xF8FF) || (r >= 0xF0000 && r <= 0x10FFFF) {
		return false
	}
	// 放行 Unicode 数学数字（U+1D7CE–U+1D7FF，类别 Nd）；其中 U+1D7EC–U+1D7F5（无衬线粗体数字）
	// 由 mathAlnumToTeX 拒绝（嵌套字体命令在双引擎下失真），此时整段恢复放弃。
	if r >= 0x1D7CE && r <= 0x1D7FF {
		return true
	}
	return unicode.IsLetter(r) || unicode.IsSymbol(r)
}

// combiningAccentTeX 将受支持的 Unicode 组合重音码点映射到对应 LaTeX 重音命令。
func combiningAccentTeX(r rune) (string, bool) {
	switch r {
	case 0x0302:
		return `\hat`, true
	case 0x0303:
		return `\tilde`, true
	case 0x0304:
		return `\bar`, true
	case 0x0307:
		return `\dot`, true
	case 0x0308:
		return `\ddot`, true
	case 0x20D7:
		return `\vec`, true
	}
	return "", false
}

// formatRecoveredSymbol 将恢复的数学字母数字字符（U+1D400–U+1D7FF）规范化为标准 LaTeX
// （在正文外包 `$...$`，保证 KaTeX、Typst 字体覆盖与双语翻译一致），其余合法 Greek/Unicode
// 单符号直接写回或按 math 上下文保真。
func formatRecoveredSymbol(mid string, alreadyInMath bool) (string, bool) {
	hasMathAlnum := false
	hasCombining := false
	var texParts []string
	var plainParts []rune
	for _, r := range mid {
		if unicode.Is(unicode.Mn, r) {
			accent, ok := combiningAccentTeX(r)
			if !ok || len(texParts) == 0 {
				return "", false
			}
			texParts[len(texParts)-1] = accent + "{" + texParts[len(texParts)-1] + "}"
			hasCombining = true
			continue
		}
		if tex, ok := mathAlnumToTeX(r); ok {
			hasMathAlnum = true
			texParts = append(texParts, tex)
		} else {
			if r >= 0x1D400 && r <= 0x1D7FF {
				return "", false
			}
			if r >= 0x0370 && r <= 0x03FF {
				if gtex, gok := plainGreekToTeX(r); gok {
					texParts = append(texParts, gtex)
					plainParts = append(plainParts, r)
					continue
				}
			}
			texParts = append(texParts, string(r))
			plainParts = append(plainParts, r)
		}
	}
	if !hasMathAlnum && !hasCombining && len(plainParts) > 0 {
		if alreadyInMath {
			return strings.Join(texParts, " "), true
		}
		return string(plainParts), true
	}
	texBody := strings.Join(texParts, " ")
	if texBody == "" {
		return "", false
	}
	if alreadyInMath {
		return texBody, true
	}
	return "$" + texBody + "$", true
}

// mathAlnumToTeX 将 Unicode 数学字母数字符号（U+1D400–U+1D7FF 及 BMP 类字母数学符号）规范化为标准 LaTeX 序列。
func mathAlnumToTeX(r rune) (string, bool) {
	// 普朗克常数 U+210E
	if r == 0x210E {
		return "h", true
	}
	// BMP 类字母数学符号区中空缺位置的数学粗体/斜体/手写体/哥特体映射
	switch r {
	case 0x212C:
		return `\mathcal{B}`, true
	case 0x2130:
		return `\mathcal{E}`, true
	case 0x2131:
		return `\mathcal{F}`, true
	case 0x210B:
		return `\mathcal{H}`, true
	case 0x2110:
		return `\mathcal{I}`, true
	case 0x2112:
		return `\mathcal{L}`, true
	case 0x2133:
		return `\mathcal{M}`, true
	case 0x211B:
		return `\mathcal{R}`, true
	case 0x212F:
		return `\mathcal{e}`, true
	case 0x210A:
		return `\mathcal{g}`, true
	case 0x2134:
		return `\mathcal{o}`, true
	case 0x2102:
		return `\mathbb{C}`, true
	case 0x210D:
		return `\mathbb{H}`, true
	case 0x2115:
		return `\mathbb{N}`, true
	case 0x2119:
		return `\mathbb{P}`, true
	case 0x211A:
		return `\mathbb{Q}`, true
	case 0x211D:
		return `\mathbb{R}`, true
	case 0x2124:
		return `\mathbb{Z}`, true
	case 0x212D:
		return `\mathfrak{C}`, true
	case 0x210C:
		return `\mathfrak{H}`, true
	case 0x2111:
		return `\mathfrak{I}`, true
	case 0x211C:
		return `\mathfrak{R}`, true
	case 0x2128:
		return `\mathfrak{Z}`, true
	}
	if r < 0x1D400 || r > 0x1D7FF {
		return "", false
	}
	if (r >= 0x1D5D4 && r < 0x1D608) || (r >= 0x1D63C && r < 0x1D670) ||
		(r >= 0x1D756 && r < 0x1D7CA) {
		// 内嵌双引擎缺少单层无衬线粗体数学命令，嵌套 \boldsymbol{\mathsf{...}} 会丢失无衬线字形，
		// 因此拒绝无衬线粗体区段（含下方无衬线粗体数字 0x1D7EC–0x1D7F5）；其余花体/哥特体/希腊粗体
		// 仍按基础符号命令恢复（双引擎可能弱化字重，但保留原符号语义）。
		return "", false
	}
	type latinBlock struct {
		base rune
		cmd  string
	}
	latinBlocks := []latinBlock{
		{0x1D400, `\mathbf`},
		{0x1D434, ""}, // 数学斜体：使用默认数学斜体
		{0x1D468, `\boldsymbol`},
		{0x1D49C, `\mathcal`},
		{0x1D4D0, `\boldsymbol{\mathcal`}, // 双重闭合花括号 `}}` 在下方统一补齐
		{0x1D504, `\mathfrak`},
		{0x1D538, `\mathbb`},
		{0x1D56C, `\boldsymbol{\mathfrak`}, // 粗哥特体
		{0x1D5A0, `\mathsf`},
		{0x1D608, `\mathsfit`},
		{0x1D670, `\mathtt`},
	}
	for _, b := range latinBlocks {
		if r >= b.base && r < b.base+52 {
			off := int(r - b.base)
			var ch byte
			if off < 26 {
				ch = byte('A' + off)
			} else {
				ch = byte('a' + (off - 26))
			}
			if b.cmd == "" {
				return string(ch), true
			}
			if strings.HasPrefix(b.cmd, `\boldsymbol{\`) {
				return b.cmd + `{` + string(ch) + `}}`, true
			}
			return b.cmd + `{` + string(ch) + `}`, true
		}
	}
	// 希腊字母区块（每段 58 个码位）：0..24 为 Α..Ω（17=ϴ），25=∇，26..50 为 α..ω，51..57 为变体
	type greekBlock struct {
		base rune
		font string
	}
	greekBlocks := []greekBlock{
		{0x1D6A8, `\mathbf`},     // 粗体希腊字母
		{0x1D6E2, ""},            // 斜体希腊字母
		{0x1D71C, `\boldsymbol`}, // 粗斜体希腊字母
	}
	upperNames := []string{
		"A", "B", `\Gamma`, `\Delta`, "E", "Z", "H", `\Theta`,
		"I", "K", `\Lambda`, "M", "N", `\Xi`, "O", `\Pi`,
		"P", `\Theta`, `\Sigma`, "T", `\Upsilon`, `\Phi`, "X", `\Psi`, `\Omega`,
	}
	lowerNames := []string{
		`\alpha`, `\beta`, `\gamma`, `\delta`, `\varepsilon`, `\zeta`, `\eta`, `\theta`,
		`\iota`, `\kappa`, `\lambda`, `\mu`, `\nu`, `\xi`, "o", `\pi`,
		`\rho`, `\varsigma`, `\sigma`, `\tau`, `\upsilon`, `\varphi`, `\chi`, `\psi`, `\omega`,
	}
	variantNames := []string{
		`\partial`, `\epsilon`, `\vartheta`, `\varkappa`, `\phi`, `\varrho`, `\varpi`,
	}
	for _, gb := range greekBlocks {
		if r >= gb.base && r < gb.base+58 {
			off := int(r - gb.base)
			sym := ""
			switch {
			case off < 25:
				sym = upperNames[off]
				if len(sym) == 1 || off == 17 {
					// 禁止用同形拉丁字母替代希腊字符。
					return "", false
				}
				if gb.font != `\mathbf` {
					sym = `\mathit{` + sym + `}`
				}
			case off == 25:
				sym = `\nabla`
			case off < 51:
				sym = lowerNames[off-26]
			default:
				sym = variantNames[off-51]
			}
			if gb.font != "" {
				return gb.font + `{` + sym + `}`, true
			}
			return sym, true
		}
	}
	// 数学数字（跳过无衬线粗体数字 0x1D7EC–0x1D7F5，与上方无衬线粗体拉丁字母同口径拒绝）
	for _, dbase := range []rune{0x1D7CE, 0x1D7D8, 0x1D7E2, 0x1D7F6} {
		if r >= dbase && r < dbase+10 {
			d := string(byte('0' + (r - dbase)))
			switch dbase {
			case 0x1D7CE:
				return `\mathbf{` + d + `}`, true
			case 0x1D7D8:
				return `\mathbb{` + d + `}`, true
			case 0x1D7E2:
				return `\mathsf{` + d + `}`, true
			case 0x1D7F6:
				return `\mathtt{` + d + `}`, true
			}
		}
	}
	return "", false
}

// plainGreekToTeX 把 BMP 希腊字母（U+0370–U+03FF）映射为 LaTeX 命令名；
// 供 formatRecoveredSymbol 对原样写回的希腊字母同时准备 TeX 形式，未收录的码点返回 false。
func plainGreekToTeX(r rune) (string, bool) {
	switch r {
	case 'α':
		return `\alpha`, true
	case 'β':
		return `\beta`, true
	case 'γ':
		return `\gamma`, true
	case 'δ':
		return `\delta`, true
	case 'ε':
		return `\varepsilon`, true
	case 'ϵ':
		return `\epsilon`, true
	case 'ζ':
		return `\zeta`, true
	case 'η':
		return `\eta`, true
	case 'θ':
		return `\theta`, true
	case 'ϑ':
		return `\vartheta`, true
	case 'ι':
		return `\iota`, true
	case 'κ':
		return `\kappa`, true
	case 'ϰ':
		return `\varkappa`, true
	case 'λ':
		return `\lambda`, true
	case 'μ':
		return `\mu`, true
	case 'ν':
		return `\nu`, true
	case 'ξ':
		return `\xi`, true
	case 'π':
		return `\pi`, true
	case 'ϖ':
		return `\varpi`, true
	case 'ρ':
		return `\rho`, true
	case 'ϱ':
		return `\varrho`, true
	case 'ς':
		return `\varsigma`, true
	case 'σ':
		return `\sigma`, true
	case 'τ':
		return `\tau`, true
	case 'υ':
		return `\upsilon`, true
	case 'φ':
		return `\varphi`, true
	case 'ϕ':
		return `\phi`, true
	case 'χ':
		return `\chi`, true
	case 'ψ':
		return `\psi`, true
	case 'ω':
		return `\omega`, true
	case 'Γ':
		return `\Gamma`, true
	case 'Δ':
		return `\Delta`, true
	case 'Θ':
		return `\Theta`, true
	case 'Λ':
		return `\Lambda`, true
	case 'Ξ':
		return `\Xi`, true
	case 'Π':
		return `\Pi`, true
	case 'Σ':
		return `\Sigma`, true
	case 'Υ':
		return `\Upsilon`, true
	case 'Φ':
		return `\Phi`, true
	case 'Ψ':
		return `\Psi`, true
	case 'Ω':
		return `\Omega`, true
	}
	return "", false
}
