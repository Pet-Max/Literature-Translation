// mathartifacts.go — 数学区常见排版伪影的通用归一（按文本词法/结构特征设计、
// 不绑定特定文献）：
//
//  1. 间距宏归一：`\ :` / `\ ,` / `\ ;` / `\ !` → `\:` / `\,` / `\;` / `\!`
//     （跳过 `\\ :` 换行、`%` 注释、`\verb` 与 `\text{...}` 等文本区参数）
//
//  2. 公式引用接回：`$\operatorname{Eq.}$ . (3)` → `Eq. (3)`（点在 math 内/外两种变体均覆盖）
//
//  3. 伪上标还原：`$^{4 \mathrm{V} ,}$` → `4 V,`（仅限行内以 `^` 开头且内容以逗号/分号收尾的片段）
//
//  4. 冗余脚标残片移除：`$…$ <sub>x</sub>` → `$…$`（仅当前式已含同一下标/上标时移除）
//
//  5. 无外层花括号的重音+字体宏补括号：`\mathring \mathrm{A}` → `\mathring{\mathrm{A}}`
//     （补齐外层花括号，避免重音作用域误落到 `\mathrm` 控制词上）
//
// 本层随 Symbols 开关执行；未启用时保留数学内容。
package repair

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	// 公式引用撕裂：$\operatorname{Eq.}$ . (3) 与 $\operatorname{Eq} .$ . (2)。
	// 带编号与裸引用两条分写：裸引用不能吞掉公式后的空格（per Eq. below）
	eqRefNumRe  = regexp.MustCompile(`\$ ?\\operatorname ?\{ ?E ?q ?\.? ?\} ?\.? ?\$ ?\.? ?\((\d+)\)`)
	eqRefBareRe = regexp.MustCompile(`\$ ?\\operatorname ?\{ ?E ?q ?\.? ?\} ?\.? ?\$(?: ?\.)?`)
	// 伪上标：$^{…,}$ / $^{…;}$（内容以句读收尾，句读单独捕获以便还原）
	bogusSupRe = regexp.MustCompile(`\$\^ ?\{ ?([^$]*?[^ ,;\$]) ?([,;]) ?\}\$`)
	// 公式后紧跟的 sub/sup 残片（RE2 无反向引用，分写两条；公式组含闭合 $）
	dupSubFragRe = regexp.MustCompile(`(\$[^$\n]+?\$) ?<sub>([^<]{1,30}?)</sub>`)
	dupSupFragRe = regexp.MustCompile(`(\$[^$\n]+?\$) ?<sup>([^<]{1,30}?)</sup>`)
	// 还原伪上标内容时剥 \mathrm 包装（惰性捕获避开花括号内空格；嵌套形态原样保留）
	mathrmWrapRe = regexp.MustCompile(`\\mathrm ?\{ ?([^{}]*?) ?\}`)
	// 后置句读去重：伪上标还原后与紧随的同句读合并（4 V, , we → 4 V, we）。
	// 整体层才能看到 span 外的文本，代码块/URL 已提前冻结不受影响。
	dupCommaRe = regexp.MustCompile(`, , ?`)
	dupSemiRe  = regexp.MustCompile(`; ; ?`)
)

// fixMathArtifacts 数学区伪影归一入口。先通过 protectCode 与 freezeLinksAndURLsBeforeMath 冻结代码和 URL，
// 再按 MarkdownSpans 边界在公式跨度内做窄归一，避免跨围栏或链接误改写。
func fixMathArtifacts(text string, st *Stats) string {
	prot := map[string]string{}
	n := 0
	keep := func(s string) string {
		if strings.ContainsRune(s, 0) {
			return s
		}
		n++
		key := fmt.Sprintf("\x00M%d\x00", n) // M 前缀防与 freeze 的 \x00N\x00 键碰撞
		prot[key] = s
		return key
	}
	text = protectCode(text, keep)
	text = freezeLinksAndURLsBeforeMath(text, keep)

	// 跨公式边界的两条先做
	text = reattachEqRef(text, st)
	text = dropDupSubFragment(text, st)

	// 上述两项跨公式边界改写后，重新扫描 Markdown 跨度边界。
	text = mapMarkdownSpans(text, func(m string, k SpanKind) string {
		if !simpleDollarMath(m, k) {
			return m
		}
		if k == DisplayMath {
			return keep(fixDisplayMath(m, st))
		}
		return fixInlineMath(m, st)
	})
	text = freezeLinkTargetsAfterMath(text, keep)

	// 伪上标句读还原后置去重：与紧随的同句读合并（整体层才能看到 span 外文本）。
	// 仅处理单空格分隔的同句读，学术正文不存在合法的「, ,」「; ;」形态。
	for _, d := range []struct {
		re  *regexp.Regexp
		rep string
		tag string
	}{
		{dupCommaRe, ", ", "双逗号"},
		{dupSemiRe, "; ", "双分号"},
	} {
		if fixed := d.re.ReplaceAllString(text, d.rep); fixed != text {
			st.MathFix++
			st.detail(d.tag + "去重")
			text = fixed
		}
	}

	return unfreeze(text, prot)
}

// fixDisplayMath 行间公式：做内容级归一（间距宏、无花括号重音+字体宏），伪上标还原仅限行内。
func fixDisplayMath(m string, st *Stats) string {
	out := m
	if fixed := fixSplitMathSpacing(out); fixed != out {
		st.MathFix++
		st.detail("间距宏归一：\\ : / \\ , / \\ ; / \\ !")
		out = fixed
	}
	if fixed := fixUnbracedAccentFont(out); fixed != out {
		st.MathFix++
		st.detail("重音字体宏补括号：\\accent{\\font{...}}")
		out = fixed
	}
	return out
}

// fixSplitMathSpacing 词法级间距宏归一：将数学区中被裂开的间距宏（`\ :`、`\ ,`、`\ ;`、`\ !`）
// 归一为 `\:`、`\,`、`\;`、`\!`。严格检查连续反斜杠奇偶性（跳过 `\\ :` 等换行后标点），
// 并复用公共词法表跳过 `%` 行注释、`\verb` 与 `\text{...}`/`\tag{...}`/`\url{...}` 等原样/文本参数。
func fixSplitMathSpacing(s string) string {
	if !strings.Contains(s, `\ `) {
		return s
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		if s[i] == '%' {
			nl := strings.IndexByte(s[i:], '\n')
			if nl < 0 {
				break
			}
			i += nl + 1
			continue
		}
		if s[i] != '\\' {
			i++
			continue
		}
		// 连续消费整段反斜杠：偶数个全是转义/换行（如 \\），不构成命令起始。
		j := i
		for j < len(s) && s[j] == '\\' {
			j++
		}
		if (j-i)%2 == 0 {
			i = j
			continue
		}
		cmdPos := j - 1
		if j >= len(s) {
			break
		}
		if isASCIIAlpha(s[j]) || s[j] == '@' {
			cmd, k, isVerb := ReadTeXCtrlWord(s, cmdPos)
			if isVerb {
				i = k
				continue
			}
			if cmd == "operatorname" || cmd == "mbox" {
				p := k
				if cmd == "operatorname" && p < len(s) && s[p] == '*' {
					p++
				}
				p = SkipTeXSpaceAndComments(s, p)
				if p < len(s) && s[p] == '{' {
					if endBrace := MatchTeXBrace(s, p, false); endBrace > p {
						i = endBrace
						continue
					}
				}
			}
			pos, tail, hasTail := SkipTeXPrefixRawArgs(s, cmd, k)
			if hasTail && tail == TeXArgText {
				if end := SkipTeXRawArg(s, pos, false); end > pos {
					i = end
					continue
				}
			}
			if pos > k {
				i = pos
				continue
			}
			i = k
			continue
		}
		if s[j] == ' ' && j+1 < len(s) {
			switch s[j+1] {
			case ':', ',', ';', '!':
				b.WriteString(s[last:cmdPos])
				b.WriteByte('\\')
				b.WriteByte(s[j+1])
				last = j + 2
				i = j + 2
				continue
			}
		}
		i = j + 1
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// fixUnbracedAccentFont 词法级无外层花括号重音+单参数字体/文本宏补括号
// （如 \mathring \mathrm{A}、\widehat \boldsymbol{\mathcal{F}}）；
// 严格遵守前导反斜杠奇偶性（跳过 \\hat ...）、跳过 % 注释（且不跨注释改写）与 \verb，
// 支持单层/多层平衡嵌套花括号，且不触碰已合法的 0 参数符号（如 \widehat \Gamma、\dddot \nu）。
func fixUnbracedAccentFont(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		if s[i] == '%' {
			bs := i
			for bs > 0 && s[bs-1] == '\\' {
				bs--
			}
			if (i-bs)%2 == 0 {
				nl := strings.IndexByte(s[i:], '\n')
				if nl < 0 {
					break
				}
				i += nl + 1
				continue
			}
		}
		if s[i] != '\\' {
			i++
			continue
		}
		// 统计连续反斜杠个数：偶数个反斜杠表示 \\ 换行，不构成命令
		bs := i
		for bs > 0 && s[bs-1] == '\\' {
			bs--
		}
		if (i-bs)%2 == 1 {
			i++
			continue
		}
		if i+1 >= len(s) || !isASCIIAlpha(s[i+1]) {
			i++
			continue
		}
		accent, j, isVerb := ReadTeXCtrlWord(s, i)
		if isVerb || !TeXAccentWrapCmds[accent] {
			i = j
			continue
		}
		// 跳过空白与注释；若中间夹有 % 行注释，保守不跨注释改写
		k := SkipTeXSpaceAndComments(s, j)
		if strings.ContainsRune(s[j:k], '%') || k+1 >= len(s) || s[k] != '\\' || !isASCIIAlpha(s[k+1]) {
			i = j
			continue
		}
		fontCmd, m, fontVerb := ReadTeXCtrlWord(s, k)
		if fontVerb || !TeXAccentFontArgCmds[fontCmd] {
			i = j
			continue
		}
		p := m
		if fontCmd == "operatorname" && p < len(s) && s[p] == '*' {
			p++
		}
		pBrace := SkipTeXSpaceAndComments(s, p)
		if strings.ContainsRune(s[p:pBrace], '%') || pBrace >= len(s) || s[pBrace] != '{' {
			i = j
			continue
		}
		endBrace := MatchTeXBrace(s, pBrace, false)
		if endBrace <= pBrace {
			i = j
			continue
		}
		inner := fixUnbracedAccentFont(s[pBrace+1 : endBrace-1])
		b.WriteString(s[last:i])
		b.WriteString(`\` + accent + `{` + s[k:pBrace+1] + inner + `}}`)
		last = endBrace
		i = endBrace
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// fixInlineMath 行内公式：内容级归一 + 伪上标还原（重复句读由整体层后置去重）。
// 若剥除 \mathrm 后仍残留 LaTeX 命令（如 \prime、\alpha），说明属于合法数学记号，跳过还原防命令泄漏出数学区。
func fixInlineMath(m string, st *Stats) string {
	out := fixDisplayMath(m, st)
	if loc := bogusSupRe.FindStringSubmatchIndex(out); loc != nil {
		unwrapped := unwrapMathrm(out[loc[2]:loc[3]])
		if !strings.ContainsRune(unwrapped, '\\') {
			content := unwrapped + out[loc[4]:loc[5]] // 句读还原到内容尾部
			st.MathFix++
			st.detail("伪上标还原：" + out[loc[0]:loc[1]] + " → " + content)
			out = out[:loc[0]] + content + out[loc[1]:]
		}
	}
	return out
}

// reattachEqRef 把甩出的公式引用编号接回，整体还原为普通文本。
// 带编号优先，裸引用其次。裸引用只额外并入紧跟的单个句点（解析常把 "Eq." 拆成
// 公式内点加公式外点，源文本本身只有一个点），不并入其后的空格。
func reattachEqRef(text string, st *Stats) string {
	text = eqRefNumRe.ReplaceAllStringFunc(text, func(m string) string {
		ref := "Eq. (" + eqRefNumRe.FindStringSubmatch(m)[1] + ")"
		st.MathFix++
		st.detail("公式引用还原：" + m + " → " + ref)
		return ref
	})
	return eqRefBareRe.ReplaceAllStringFunc(text, func(m string) string {
		st.MathFix++
		st.detail("公式引用还原：" + m + " → Eq.")
		return "Eq."
	})
}

// dropDupSubFragment 公式后紧跟的 sub/sup 残片，仅当前式已含同一
// 脚标（下标查 _、上标查 ^）才判定冗余删除。
func dropDupSubFragment(text string, st *Stats) string {
	for _, d := range []struct {
		re   *regexp.Regexp
		tag  string
		mark byte
	}{
		{dupSubFragRe, "sub", '_'},
		{dupSupFragRe, "sup", '^'},
	} {
		text = d.re.ReplaceAllStringFunc(text, func(m string) string {
			g := d.re.FindStringSubmatch(m)
			formula, frag := g[1], g[2]
			if !formulaHasScript(formula, frag, d.mark) {
				return m
			}
			st.MathFix++
			st.detail("冗余脚标残片移除：<" + d.tag + ">" + frag + "</" + d.tag + ">（前式已含）")
			return formula
		})
	}
	return text
}

// formulaHasScript 判断公式（去空格归一后）是否已含脚标 c（mark 为 '_' 或 '^'）：
// 支持 _{c}、_{\mathrm{c}} 与 _c（后者要求其后随非字母，防 _rate 吃掉 r）。
func formulaHasScript(formula, c string, mark byte) bool {
	norm := strings.Map(func(r rune) rune {
		if r == ' ' {
			return -1
		}
		return r
	}, formula)
	if strings.Contains(norm, string(mark)+"{"+c+"}") ||
		strings.Contains(norm, string(mark)+"{\\mathrm{"+c+"}}") {
		return true
	}
	for pos := 0; pos+1+len(c) <= len(norm); pos++ {
		if norm[pos] == mark && strings.HasPrefix(norm[pos+1:], c) {
			end := pos + 1 + len(c)
			if end >= len(norm) || !isASCIILetter(norm[end]) {
				return true
			}
		}
	}
	return false
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// unwrapMathrm 剥内容里的 \mathrm{X} 包装（无嵌套花括号的简单形态）。
func unwrapMathrm(s string) string {
	for i := 0; i < 4; i++ { // 有限次，防意外深嵌套死循环
		next := mathrmWrapRe.ReplaceAllString(s, "$1")
		if next == s {
			break
		}
		s = next
	}
	return s
}
