package render

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"literature-translation/internal/repair"
)

// texfix.go — KaTeX 渲染前的 TeX 窄清洗：损伤公式能机械修复则修复，
// 修不了的保持原样（渲染端降级红字显示），不猜测作者意图。
//
// 每条规则必须过三道准入门（缺一不可，texfix_test.go 逐条锁定）：
//  1. 恒等性：KaTeX 可渲染的公式必须逐字节原样返回；
//  2. 等价性：只做 KaTeX 支持矩阵的等价映射、LaTeX 语法有效性最小修复、
//     KaTeX 硬限制适配。目标不唯一的不修——例如生造词 \equivq 可能是
//     \equiv 或 "\equiv q" 的 OCR 粘连，映射会丢字符，只能降级；
//  3. 回归守门：通用边界与常见语法陷阱均须由单测与模糊测试锁定
//     （\rightarrow 分词、嵌套环境、\left.、\tag{…} 内嵌花括号、环境内外的 &）。
//
// 实现不变量：
//   - 命令必须整词分词：\rightarrow 若被当作 \right + 定界符会误伤合法公式；
//   - 前导反斜杠奇偶区分：\\ 为换行符，\\tag / \\normalfont 不得误判为命令；
//   - 定界符捕获按 控制词 > 控制符号 > 单字符 顺序，\left\{ 的 \{
//     要整体捕获，且未闭合 \left/\right 不得消费后续结构命令；
//   - 剥除空转或未闭合命令时，若前后紧邻 ASCII 字母须保留空格分隔防拼接成新命令；
//   - 所有修补走「编辑列表 + 倒序防重叠应用」，扫描期坐标与改写期坐标同源；
//   - 花括号失衡与复杂数组行结构损伤不在修复范围，直接交由渲染端降级显示。

// TexFixStats 记清洗规则的命中明细（键=规则名，值=命中次数；一条公式
// 可同时命中多条规则，次数与受影响公式数是两个口径）。
type TexFixStats map[string]int

// 同义映射：LaTeX 标准命令，KaTeX 未实现且目标唯一。扩展条目必须先在
// 目标 KaTeX 版本上验证为真 Undefined（与"缺参数"类报错区分），再补充对应单测锁定。
var texSynonymCmds = map[string]string{
	"hdots":         "dots",
	"displaylimits": "limits",
}

// 仅在活动数学模式（!inText）下生效的替换：
// - \textless/\textgreater：KaTeX 0.16.22 仅在文本模式支持，数学模式裸用必报错；
// - \mathbbm/\mathds：bbm/dsfont 常用黑板粗体宏，等价映射到双引擎支持的 \mathbb。
var texMathOnlyReplace = map[string]string{
	"textless":    "<",
	"textgreater": ">",
	"mathbbm":     `\mathbb`,
	"mathds":      `\mathbb`,
}

// 数学模式内语义空转的命令：不携带字形内容，剥除零视觉损失
// （KaTeX 均未实现，裸用必抛 ParseError）。
var texNullCmds = map[string]bool{
	"normalfont": true,
	"noindent":   true,
	"indent":     true,
	"medskip":    true,
	"bigskip":    true,
	"smallskip":  true,
}

type texTokKind uint8

const (
	tokOther texTokKind = iota
	tokSpace
	tokComment
	tokVerb
	tokCmd
	tokCtrlSym
	tokLBrace
	tokRBrace
	tokAmp
)

type texTok struct {
	kind texTokKind
	s, e int
}

type texEdit struct {
	s, e int
	r    string
}

// macroDefCmds 出现时，定界符可能来自宏展开，保守跳过 \left/\right 剥除。
var macroDefCmds = map[string]bool{
	"def":                 true,
	"gdef":                true,
	"edef":                true,
	"xdef":                true,
	"let":                 true,
	"futurelet":           true,
	"newcommand":          true,
	"renewcommand":        true,
	"providecommand":      true,
	"DeclareMathOperator": true,
	"global":              true,
}

// scanTexTokens 轻量 TeX 词法扫描器：统一区分控制词、控制符号（\\ 整体消费，天然区分
// 反斜杠奇偶性）、% 注释、\verb[*]<sep>...<sep>、花括号与 &，供命令改写、多 \tag 收敛与结构修补共用。
func scanTexTokens(tex string) []texTok {
	toks := make([]texTok, 0, len(tex)/2+4)
	for i := 0; i < len(tex); {
		c := tex[i]
		switch c {
		case ' ', '\t', '\r', '\n':
			j := i + 1
			for j < len(tex) && (tex[j] == ' ' || tex[j] == '\t' || tex[j] == '\r' || tex[j] == '\n') {
				j++
			}
			toks = append(toks, texTok{tokSpace, i, j})
			i = j
		case '%':
			j := i + 1
			for j < len(tex) && tex[j] != '\n' {
				j++
			}
			toks = append(toks, texTok{tokComment, i, j})
			i = j
		case '{':
			toks = append(toks, texTok{tokLBrace, i, i + 1})
			i++
		case '}':
			toks = append(toks, texTok{tokRBrace, i, i + 1})
			i++
		case '&':
			toks = append(toks, texTok{tokAmp, i, i + 1})
			i++
		case '\\':
			if i+1 >= len(tex) {
				toks = append(toks, texTok{tokCtrlSym, i, i + 1})
				i++
				continue
			}
			next := tex[i+1]
			if isASCIILetterByte(next) || next == '@' {
				name, j, isVerb := repair.ReadTeXCtrlWord(tex, i)
				if isVerb {
					toks = append(toks, texTok{tokVerb, i, j})
					i = j
					continue
				}
				toks = append(toks, texTok{tokCmd, i, j})
				if name == "url" || name == "href" || name == "includegraphics" {
					// URL 主参数内 % 是字面字符，直接整体跳过防误切成 tokComment
					if end, _, _ := repair.SkipTeXPrefixRawArgs(tex, name, j); end > j {
						toks = append(toks, texTok{tokOther, j, end})
						i = end
						continue
					}
				}
				i = j
				continue
			}
			_, sz := utf8.DecodeRuneInString(tex[i+1:])
			toks = append(toks, texTok{tokCtrlSym, i, i + 1 + sz})
			i += 1 + sz
		default:
			_, sz := utf8.DecodeRuneInString(tex[i:])
			toks = append(toks, texTok{tokOther, i, i + sz})
			i += sz
		}
	}
	return toks
}

// 以下扫描原语直接委托 repair 包的单一事实来源（TeXCmdSpec / URL % 规则 / 平衡括号）。
func skipSpaceAndComments(tex string, i int) int {
	return repair.SkipTeXSpaceAndComments(tex, i)
}

func skipRawCmdArgs(tex, name string, afterCmd int) int {
	end, _, _ := repair.SkipTeXPrefixRawArgs(tex, name, afterCmd)
	return end
}

// walkActiveTexTokens 按当前数学/文本模式遍历有效记号流，自动跳过原样参数与 \TextOrMath 的未生效分支，
// 并结合内层 $/$$ 与 \(/\) 恢复状态同步 inText 标记。回调返回的下标若大于 tk.e，则整体跳过至该位置。
func walkActiveTexTokens(tex string, toks []texTok, fn func(tk texTok) int) {
	walkTeXModes(tex, toks, func(tk texTok, _ bool, _ int) int { return fn(tk) })
}

func walkTeXModes(tex string, toks []texTok, visit func(texTok, bool, int) int) {
	const (
		pendNone uint8 = iota
		pendText
		pendMath
	)
	type braceFrame struct {
		inText   bool
		delimLen int
		skipNext bool
	}
	type scanDelim struct {
		kind        byte
		restoreText bool
	}
	type skipSpan struct {
		s, e int
	}
	var braceStack []braceFrame
	var delimStack []scanDelim
	var branchSkips []skipSpan
	inText := false
	fn := func(tk texTok) int { return visit(tk, inText, len(braceStack)) }
	pending := pendNone
	pendingSkipNext := false
	consumedUntil := -1

	for _, tk := range toks {
		for len(branchSkips) > 0 && tk.s >= branchSkips[0].s {
			if branchSkips[0].e > consumedUntil {
				consumedUntil = branchSkips[0].e
			}
			branchSkips = branchSkips[1:]
		}
		if tk.s < consumedUntil {
			continue
		}
		switch tk.kind {
		case tokComment, tokVerb, tokSpace, tokAmp:
			if tk.kind == tokAmp {
				pending = pendNone
				pendingSkipNext = false
			}
			if skip := fn(tk); skip > consumedUntil {
				consumedUntil = skip
			}
		case tokOther:
			ch := tex[tk.s:tk.e]
			pending = pendNone
			pendingSkipNext = false
			if ch == "$" {
				if inText {
					delimStack = append(delimStack, scanDelim{kind: '$', restoreText: true})
					inText = false
				} else if len(delimStack) > 0 && delimStack[len(delimStack)-1].kind == '$' {
					top := delimStack[len(delimStack)-1]
					delimStack = delimStack[:len(delimStack)-1]
					if top.restoreText {
						inText = true
					}
				}
			}
			if skip := fn(tk); skip > consumedUntil {
				consumedUntil = skip
			}
		case tokCtrlSym:
			sym := tex[tk.s:tk.e]
			pending = pendNone
			pendingSkipNext = false
			if sym == `\(` {
				delimStack = append(delimStack, scanDelim{kind: ')', restoreText: inText})
				inText = false
			} else if sym == `\)` && !inText && len(delimStack) > 0 && delimStack[len(delimStack)-1].kind == ')' {
				top := delimStack[len(delimStack)-1]
				delimStack = delimStack[:len(delimStack)-1]
				if top.restoreText {
					inText = true
				}
			}
			if skip := fn(tk); skip > consumedUntil {
				consumedUntil = skip
			}
		case tokLBrace:
			braceStack = append(braceStack, braceFrame{
				inText:   inText,
				delimLen: len(delimStack),
				skipNext: pendingSkipNext,
			})
			pendingSkipNext = false
			switch pending {
			case pendText:
				inText = true
			case pendMath:
				inText = false
			}
			pending = pendNone
			if skip := fn(tk); skip > consumedUntil {
				consumedUntil = skip
			}
		case tokRBrace:
			pending = pendNone
			pendingSkipNext = false
			if skip := fn(tk); skip > consumedUntil {
				consumedUntil = skip
			}
			if len(braceStack) > 0 {
				top := braceStack[len(braceStack)-1]
				braceStack = braceStack[:len(braceStack)-1]
				inText = top.inText
				if len(delimStack) > top.delimLen {
					delimStack = delimStack[:top.delimLen]
				}
				if top.skipNext {
					if end := repair.SkipTeXSingleArg(tex, tk.e); end > consumedUntil {
						consumedUntil = end
					}
				}
			}
		case tokCmd:
			name := tex[tk.s+1 : tk.e]
			if name == "TextOrMath" {
				pending = pendNone
				pendingSkipNext = false
				if !inText {
					if end := repair.SkipTeXSingleArg(tex, tk.e); end > consumedUntil {
						consumedUntil = end
					}
					pending = pendMath
				} else {
					k := skipSpaceAndComments(tex, tk.e)
					if k < len(tex) && tex[k] == '{' {
						pending = pendText
						pendingSkipNext = true
					} else {
						firstEnd := repair.SkipTeXSingleArg(tex, tk.e)
						secondEnd := repair.SkipTeXSingleArg(tex, firstEnd)
						if secondEnd > firstEnd {
							branchSkips = append(branchSkips, skipSpan{s: firstEnd, e: secondEnd})
						}
					}
				}
				continue
			}
			pending = pendNone
			pendingSkipNext = false
			if skip := fn(tk); skip > tk.e {
				if skip > consumedUntil {
					consumedUntil = skip
				}
				continue
			}
			nextPos, tail, hasTail := repair.SkipTeXPrefixRawArgs(tex, name, tk.e)
			if nextPos > consumedUntil {
				consumedUntil = nextPos
			}
			if hasTail {
				switch tail {
				case repair.TeXArgText:
					pending = pendText
				case repair.TeXArgMath:
					pending = pendMath
				}
			}
		}
	}
}

func hasMacroDef(tex string, toks []texTok) bool {
	cu := -1
	for _, tk := range toks {
		if tk.s < cu || tk.kind != tokCmd {
			continue
		}
		name := tex[tk.s+1 : tk.e]
		if macroDefCmds[name] {
			return true
		}
		if end := skipRawCmdArgs(tex, name, tk.e); end > tk.e {
			cu = end
		}
	}
	return false
}

// rewriteBoldCmds 词法级把 \bm / \pmb 改写为 \boldsymbol（KaTeX 真粗体），
// 跳过 \\ 换行后的普通字母（如 a\\bm）、% 注释、\verb、原样参数及 \TextOrMath 未生效分支。
func rewriteBoldCmds(tex string) string {
	if !strings.Contains(tex, `\bm`) && !strings.Contains(tex, `\pmb`) {
		return tex
	}
	toks := scanTexTokens(tex)
	var edits []texEdit
	walkActiveTexTokens(tex, toks, func(tk texTok) int {
		if tk.kind != tokCmd {
			return 0
		}
		name := tex[tk.s+1 : tk.e]
		if name == "bm" || name == "pmb" {
			edits = append(edits, texEdit{tk.s, tk.e, `\boldsymbol`})
		}
		return 0
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// texFixer 聚合一次排版构建内全部公式的清洗命中。nil 与零值安全：
// 不关心统计的调用方传 nil 或零值结构体，清洗照常执行。
type texFixer struct {
	audit      ScientificAudit
	labels     map[string]string
	restricted int         // 涉及不受信任命令的公式数（不是清洗次数）
	stats      TexFixStats // 规则命中明细（次数口径）
	affected   int         // 命中过至少一条规则的公式数（公式口径）
}

// Both backends suppress untrusted commands. Report the affected formula
// count, never a URL, path or HTML argument. Definitions are not expanded.
func restrictedTeX(tex string) bool {
	if !strings.Contains(tex, `\h`) && !strings.Contains(tex, `\url`) && !strings.Contains(tex, `\includegraphics`) {
		return false
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return false
	}
	restricted := false
	walkActiveTexTokens(tex, toks, func(t texTok) int {
		if t.kind == tokCmd {
			switch tex[t.s+1 : t.e] {
			case "href", "url", "includegraphics", "htmlClass", "htmlId", "htmlStyle", "htmlData":
				restricted = true
			}
		}
		return 0
	})
	return restricted
}

func (d *Document) RestrictedFormulas() int {
	if d.fx == nil {
		return 0
	}
	return d.fx.restricted
}
func RestrictedWarning(n int) string {
	return fmt.Sprintf("%d 条公式含受限的链接、图片或 HTML 命令，参数可能未显示，请核对原文", n)
}

func (f *texFixer) fix(tex string) string {
	expanded, changed, unhandled := expandScientific(tex)
	out, stats := sanitizeTex(expanded)
	if f != nil {
		if changed {
			f.audit.Expanded++
		}
		if unhandled {
			f.audit.Unhandled++
		}
		if restrictedTeX(tex) {
			f.restricted++
		}
		if len(stats) > 0 {
			f.affected++
			if f.stats == nil {
				f.stats = TexFixStats{}
			}
		}
		for k, v := range stats {
			f.stats[k] += v
		}
	}
	return out
}

// sanitizeTex 清洗主入口。五步流水：命令级改写 → 文本模式上标补 $ → 兼容环境等价归一 →
// 多 \tag 收敛 → 结构配对修补（编辑列表统一应用）；迭代至不动点以消除级联暴露（如 \end&{} → \end{} → ""），保证单次调用即幂等。
func sanitizeTex(tex string) (string, TexFixStats) {
	stats := TexFixStats{}
	for pass := 0; pass < 64; pass++ {
		next := rewriteKnownCmds(tex, stats)
		next = wrapTextSuperscripts(next, stats)
		next = normalizeCompatEnvs(next, stats)
		next = deduplicateTags(next, stats)
		next = fixStructure(next, stats)
		if next == tex {
			break
		}
		tex = next
	}
	return tex, stats
}

// wrapTextSuperscripts 在文本模式（\text{...} 等）下，仅为明确带花括号指数的上标 X^{Y}
// 补齐行内数学定界符 $X^{Y}$。严格不触碰含下划线 _ 的标识符（如 \text{model_v1}），
// 并跳过 \ce/\pu/\SI/\tag 等原生或化学参数组与宏定义公式。
func wrapTextSuperscripts(tex string, stats TexFixStats) string {
	if !strings.ContainsRune(tex, '^') || !strings.ContainsRune(tex, '\\') {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	var edits []texEdit
	walkTeXModes(tex, toks, func(tk texTok, inText bool, _ int) int {
		if tk.kind == tokCmd {
			argCount := 0
			switch tex[tk.s+1 : tk.e] {
			case "ce", "pu", "si", "unit", "num", "ang", "tag", "label", "ref", "eqref",
				"url", "includegraphics":
				argCount = 1
			case "SI", "qty", "href", "htmlClass", "htmlId", "htmlStyle", "htmlData":
				argCount = 2
			case "SIrange", "qtyrange":
				argCount = 3
			}
			if argCount > 0 {
				pos := skipSpaceAndComments(tex, tk.e)
				if pos < len(tex) && tex[pos] == '*' {
					pos = skipSpaceAndComments(tex, pos+1)
				}
				if pos < len(tex) && tex[pos] == '[' {
					if endOpt := skipOptionalBracket(tex, pos); endOpt > pos {
						pos = skipSpaceAndComments(tex, endOpt)
					}
				}
				end := pos
				for a := 0; a < argCount; a++ {
					j := skipSpaceAndComments(tex, end)
					e := matchBrace(tex, j)
					if e <= j {
						break
					}
					end = e
				}
				if end > pos {
					return end
				}
				return 0
			}
			return 0
		}
		if !inText {
			return 0
		}
		if tk.kind != tokOther || tex[tk.s:tk.e] != "^" {
			return 0
		}
		j := tk.e
		for j < len(tex) && (tex[j] == ' ' || tex[j] == '\t') {
			j++
		}
		if j >= len(tex) || tex[j] != '{' {
			return 0
		}
		supEnd := matchBrace(tex, j)
		if supEnd < 0 {
			return 0
		}
		supInner := tex[j+1 : supEnd-1]
		if strings.TrimSpace(supInner) == "" || !safeTextSupInner(supInner) {
			return supEnd
		}
		k := supEnd
		for k < len(tex) && (tex[k] == ' ' || tex[k] == '\t') {
			k++
		}
		if k < len(tex) && (tex[k] == '^' || tex[k] == '_') {
			return supEnd
		}
		p := tk.s
		hadGap := false
		for p > 0 && (tex[p-1] == ' ' || tex[p-1] == '\t') {
			p--
			hadGap = true
		}
		if p > 0 && tex[p-1] == '}' {
			// 基底为花括号组时可能本身是 A_{i} 或复杂分组，保守跳过以免误拆。
			return supEnd
		}
		q := p
		for q > 0 && isASCIIAlnumByte(tex[q-1]) {
			q--
		}
		if q > 0 && (tex[q-1] == '_' || tex[q-1] == '^' || tex[q-1] == '\\') {
			return supEnd
		}
		if hadGap {
			if q == p {
				q = tk.s
			} else {
				base := tex[q:p]
				if len(base) > 1 && !allASCIIDigits(base) {
					q = tk.s
				}
			}
		}
		if len(edits) > 0 && q <= edits[len(edits)-1].e {
			prev := &edits[len(edits)-1]
			if q == prev.e {
				prev.e = supEnd
				prev.r = "$" + tex[prev.s:supEnd] + "$"
				stats["文本模式上标补 $"]++
				return supEnd
			}
			return supEnd
		}
		edits = append(edits, texEdit{q, supEnd, "$" + tex[q:supEnd] + "$"})
		stats["文本模式上标补 $"]++
		return supEnd
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

func safeTextSupInner(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '$', '_', '\n', '\r', '%', '&':
			return false
		case '\\':
			if i+1 < len(s) && (s[i+1] == '(' || s[i+1] == ')' || s[i+1] == '[' || s[i+1] == ']') {
				return false
			}
			for _, kw := range []string{"verb", "TextOrMath", "begin", "end", "text"} {
				if strings.HasPrefix(s[i+1:], kw) {
					n := i + 1 + len(kw)
					if n >= len(s) || !isASCIILetterByte(s[n]) {
						return false
					}
				}
			}
		}
	}
	return true
}

func isASCIIAlnumByte(b byte) bool {
	return isASCIILetterByte(b) || (b >= '0' && b <= '9')
}

func allASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// rewriteKnownCmds 基于词法器应用同义映射、数学模式比较/黑板宏与 \prescript 等价清洗及空转命令剥除，
// 跳过 \\、% 注释、\verb、原样参数及 \TextOrMath 未生效分支。
func rewriteKnownCmds(tex string, stats TexFixStats) string {
	if !strings.ContainsRune(tex, '\\') {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	var edits []texEdit
	walkTeXModes(tex, toks, func(tk texTok, inText bool, _ int) int {
		if tk.kind != tokCmd {
			return 0
		}
		name := tex[tk.s+1 : tk.e]
		if !inText {
			if name == "prescript" {
				if rep, end, ok := expandPrescript(tex, tk.e); ok {
					stats["展开 \\prescript"]++
					edits = append(edits, texEdit{tk.s, end, rep})
					return end
				}
				return 0
			}
			if name == "boldsymbol" || name == "bm" {
				if rep, end, ok := wrapNestedBoldFontArg(tex, name, tk.e); ok {
					stats["补齐 \\"+name+" 内嵌字体花括号"]++
					edits = append(edits, texEdit{tk.s, end, rep})
					return end
				}
			}
			if rep, ok := texMathOnlyReplace[name]; ok {
				stats["数学模式 \\"+name+"→"+rep]++
				edits = append(edits, texEdit{tk.s, tk.e, rep})
				return 0
			}
		}
		if rep, ok := texSynonymCmds[name]; ok {
			stats["映射 \\"+name+"→\\"+rep]++
			edits = append(edits, texEdit{tk.s, tk.e, `\` + rep})
		} else if texNullCmds[name] {
			stats["剥除 \\"+name]++
			edits = append(edits, texEdit{tk.s, tk.e, ""})
		}
		return 0
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// expandPrescript 仅在 3 个平衡花括号参数齐全时将 \prescript{sup}{sub}{base}
// 展开为双引擎一致支持的 {}^{sup}_{sub}{base}；参数残缺时保守不动。
func expandPrescript(tex string, afterCmd int) (string, int, bool) {
	j1 := skipSpaceAndComments(tex, afterCmd)
	if j1 >= len(tex) || tex[j1] != '{' {
		return "", 0, false
	}
	e1 := matchBrace(tex, j1)
	if e1 < 0 {
		return "", 0, false
	}
	j2 := skipSpaceAndComments(tex, e1)
	if j2 >= len(tex) || tex[j2] != '{' {
		return "", 0, false
	}
	e2 := matchBrace(tex, j2)
	if e2 < 0 {
		return "", 0, false
	}
	j3 := skipSpaceAndComments(tex, e2)
	if j3 >= len(tex) || tex[j3] != '{' {
		return "", 0, false
	}
	e3 := matchBrace(tex, j3)
	if e3 < 0 {
		return "", 0, false
	}
	sup := trimPrescriptArg(tex[j1+1 : e1-1])
	sub := trimPrescriptArg(tex[j2+1 : e2-1])
	base := tex[j3+1 : e3-1]
	var b strings.Builder
	if sup != "" || sub != "" {
		b.WriteString("{}")
		if sup != "" {
			b.WriteString("^{" + sup + "}")
		}
		if sub != "" {
			b.WriteString("_{" + sub + "}")
		}
	}
	b.WriteString("{" + base + "}")
	return b.String(), e3, true
}

// trimPrescriptArg 去除参数首尾空白；若有效内容含未转义 % 注释且原本以换行结尾，保留末尾换行，
// 防止展开后的闭括号 } 被注释行吞掉。
func trimPrescriptArg(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if hasUnescapedComment(trimmed) && strings.ContainsAny(raw[strings.LastIndex(raw, trimmed)+len(trimmed):], "\r\n") {
		return trimmed + "\n"
	}
	return trimmed
}

func hasUnescapedComment(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '%' {
			return true
		}
	}
	return false
}

func skipOptionalBracket(tex string, pos int) int {
	if pos >= len(tex) || tex[pos] != '[' {
		return pos
	}
	depth := 0
	for i := pos; i < len(tex); i++ {
		if tex[i] == '\\' {
			i++
			continue
		}
		switch tex[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return pos
}

// wrapNestedBoldFontArg 在活动数学模式下把缺外层花括号的双层粗体字体修饰
// （如 \boldsymbol \mathcal{W}、\bm \mathbb{E}）规整为 \boldsymbol{\mathcal{W}}，
// 仅在紧随的字体命令自带完整平衡花括号参数时触发，避免猜测残缺语法。
func wrapNestedBoldFontArg(tex, boldCmd string, afterCmd int) (string, int, bool) {
	j := skipSpaceAndComments(tex, afterCmd)
	if j >= len(tex) || tex[j] != '\\' {
		return "", 0, false
	}
	k := j + 1
	for k < len(tex) && isASCIILetterByte(tex[k]) {
		k++
	}
	inner := tex[j+1 : k]
	switch inner {
	case "mathcal", "mathbb", "mathrm", "mathbf", "mathsf", "mathfrak", "mathscr",
		"mathit", "mathtt", "text", "textrm", "textbf", "textit":
	default:
		return "", 0, false
	}
	argStart := skipSpaceAndComments(tex, k)
	if argStart >= len(tex) {
		return "", 0, false
	}
	if tex[argStart] == '{' {
		argEnd := matchBrace(tex, argStart)
		if argEnd < 0 {
			return "", 0, false
		}
		return `\` + boldCmd + `{` + tex[j:argEnd] + `}`, argEnd, true
	}
	if isASCIILetterByte(tex[argStart]) && (argStart+1 >= len(tex) || !isASCIILetterByte(tex[argStart+1])) {
		argEnd := argStart + 1
		return `\` + boldCmd + `{\` + inner + `{` + tex[argStart:argEnd] + `}}`, argEnd, true
	}
	return "", 0, false
}

// normalizeCompatEnvs 仅对 KaTeX 0.16.22 不原生支持但存在唯一等价映射的环境做安全归一：
//   - flalign / flalign* → align / align*（配对完整时）
//   - multline* → gather*（配对完整且本层不含 & 时）
//   - multline → 若含顶层显式 \tag 则映射为 gather*；否则映射为 gather 并在非末行补 \nonumber，
//     保持 multline 整块仅产生单个方程编号的语义（配对完整且本层不含 & 时）
//
// 不猜测 eqnarray（3 列语义不同）与 subequations（子编号语义）。
func normalizeCompatEnvs(tex string, stats TexFixStats) string {
	if !strings.Contains(tex, "multline") && !strings.Contains(tex, "flalign") {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	type multRowBreak struct {
		pos      int
		hasNoNum bool
	}
	type envOpen struct {
		name           string
		target         string
		openStart      int
		openEnd        int
		openDepth      int
		hasAmp         bool
		hasExplicitTag bool
		curRowNoNum    bool
		rowBreaks      []multRowBreak
	}
	var stack []envOpen
	var edits []texEdit
	walkTeXModes(tex, toks, func(tk texTok, inText bool, depth int) int {
		if inText {
			return 0
		}
		if tk.kind == tokAmp {
			if len(stack) > 0 {
				stack[len(stack)-1].hasAmp = true
			}
			return 0
		}
		if tk.kind == tokCtrlSym && tex[tk.s:tk.e] == `\\` {
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if top.name == "multline" && depth == top.openDepth {
					top.rowBreaks = append(top.rowBreaks, multRowBreak{pos: tk.s, hasNoNum: top.curRowNoNum})
					top.curRowNoNum = false
				}
			}
			return 0
		}
		if tk.kind != tokCmd {
			return 0
		}
		cmd := tex[tk.s+1 : tk.e]
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			if top.name == "multline" && depth == top.openDepth {
				switch cmd {
				case "cr", "newline":
					top.rowBreaks = append(top.rowBreaks, multRowBreak{pos: tk.s, hasNoNum: top.curRowNoNum})
					top.curRowNoNum = false
					return 0
				case "nonumber", "notag":
					top.curRowNoNum = true
					return 0
				case "tag":
					top.hasExplicitTag = true
					return 0
				}
			}
		}
		if cmd != "begin" && cmd != "end" {
			return 0
		}
		j := skipSpaceAndComments(tex, tk.e)
		if j >= len(tex) || tex[j] != '{' {
			return 0
		}
		e := matchBrace(tex, j)
		if e < 0 {
			return 0
		}
		envName := strings.TrimSpace(tex[j+1 : e-1])
		if cmd == "begin" {
			target := ""
			switch envName {
			case "flalign":
				target = "align"
			case "flalign*":
				target = "align*"
			case "multline":
				target = "gather"
			case "multline*":
				target = "gather*"
			}
			stack = append(stack, envOpen{name: envName, target: target, openStart: tk.s, openEnd: e, openDepth: depth})
			return e
		}
		if len(stack) == 0 {
			return e
		}
		top := stack[len(stack)-1]
		if top.name != envName {
			return e
		}
		stack = stack[:len(stack)-1]
		if top.target != "" {
			if (top.name == "multline" || top.name == "multline*") && top.hasAmp {
				return e
			}
			target := top.target
			if top.name == "multline" {
				if top.hasExplicitTag {
					target = "gather*"
				} else {
					for _, br := range top.rowBreaks {
						if !br.hasNoNum {
							ins := ` \nonumber `
							if br.pos > 0 && (tex[br.pos-1] == ' ' || tex[br.pos-1] == '\t' || tex[br.pos-1] == '\n') {
								ins = `\nonumber `
							}
							edits = append(edits, texEdit{br.pos, br.pos, ins})
						}
					}
				}
			}
			edits = append(edits,
				texEdit{top.openStart, top.openEnd, `\begin{` + target + `}`},
				texEdit{tk.s, e, `\end{` + target + `}`},
			)
			stats["映射环境 {"+top.name+"}→{"+target+"}"]++
		}
		return e
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

func matchBrace(tex string, i int) int {
	return repair.MatchTeXBrace(tex, i, false)
}

// nextDelimToken 从 pos 起跳过空白与注释，读取紧随 \left/\right 的候选定界符。
// 若遇到自身具结构语义的 token（如 \end、\left、&、{、}、\\），返回空串以免重叠吞并。
func nextDelimToken(tex string, pos int) (end int, delim string) {
	j := skipSpaceAndComments(tex, pos)
	if j >= len(tex) {
		return pos, ""
	}
	var cand string
	if tex[j] == '\\' {
		if j+1 >= len(tex) {
			return pos, ""
		}
		if isASCIILetterByte(tex[j+1]) || tex[j+1] == '@' {
			m := j + 1
			for m < len(tex) && (isASCIILetterByte(tex[m]) || tex[m] == '@') {
				m++
			}
			cand = tex[j:m]
		} else {
			_, sz := utf8.DecodeRuneInString(tex[j+1:])
			cand = tex[j : j+1+sz]
		}
	} else {
		_, sz := utf8.DecodeRuneInString(tex[j:])
		cand = tex[j : j+sz]
	}
	if isStructuralTok(cand) {
		return pos, ""
	}
	return j + len(cand), cand
}

// fixStructure 结构配对修补：环境名对齐、孤立 \end、按作用域隔离的未配对 \left/\right、
// 环境外的孤立 &。不遇 \\ / \cr 清空栈（KaTeX 接受 \left(a\\b\right)）；
// 剥离不可见定界符 \left. / \right. 时连带去除 `.`；含 \middle 或宏定义时保守不动。
func fixStructure(tex string, stats TexFixStats) string {
	type scopeKind uint8
	const (
		scopeRoot scopeKind = iota
		scopeEnv
		scopeBrace
		scopeSemiGroup
	)
	type leftEntry struct {
		pos       int
		hasMiddle bool
	}
	type structScope struct {
		kind  scopeKind
		name  string
		lefts []leftEntry
	}

	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		// 含宏定义时（如 \def\a{&}、\def\R{\right)}），整项保守跳过避免改坏未展开宏体结构
		return tex
	}

	var edits []texEdit
	stripLeft := func(e leftEntry) {
		if e.hasMiddle {
			return
		}
		end, delim := nextDelimToken(tex, e.pos+len(`\left`))
		rep := delim
		if delim == "." {
			rep = ""
		}
		if delim == "" {
			end = e.pos + len(`\left`)
		}
		edits = append(edits, texEdit{e.pos, end, rep})
		stats["未闭合 \\left 剥除"]++
	}
	flushScopeLefts := func(sc *structScope) {
		for _, le := range sc.lefts {
			stripLeft(le)
		}
		sc.lefts = nil
	}

	scopes := []structScope{{kind: scopeRoot}}
	envDepth := 0

	walkActiveTexTokens(tex, toks, func(tk texTok) int {
		switch tk.kind {
		case tokLBrace:
			scopes = append(scopes, structScope{kind: scopeBrace})
		case tokRBrace:
			// 仅在最近环境之内寻找可闭合的 scopeBrace，绝不越界弹出 scopeEnv
			idx := -1
			for k := len(scopes) - 1; k >= 1; k-- {
				if scopes[k].kind == scopeEnv {
					break
				}
				if scopes[k].kind == scopeBrace {
					idx = k
					break
				}
			}
			if idx >= 1 {
				for k := len(scopes) - 1; k >= idx; k-- {
					flushScopeLefts(&scopes[k])
				}
				scopes = scopes[:idx]
			}
		case tokAmp:
			if envDepth == 0 {
				edits = append(edits, texEdit{tk.s, tk.e, ""})
				stats["孤立 & 剥除"]++
			} else if scopes[len(scopes)-1].kind == scopeEnv {
				// 同一环境行内 & 切分单元格，\left 不可跨 &
				flushScopeLefts(&scopes[len(scopes)-1])
			}
		case tokCmd:
			name := tex[tk.s+1 : tk.e]
			switch name {
			case "bgroup":
				scopes = append(scopes, structScope{kind: scopeBrace})
			case "egroup":
				idx := -1
				for k := len(scopes) - 1; k >= 1; k-- {
					if scopes[k].kind == scopeEnv {
						break
					}
					if scopes[k].kind == scopeBrace {
						idx = k
						break
					}
				}
				if idx >= 1 {
					for k := len(scopes) - 1; k >= idx; k-- {
						flushScopeLefts(&scopes[k])
					}
					scopes = scopes[:idx]
				}
			case "begingroup":
				scopes = append(scopes, structScope{kind: scopeSemiGroup})
			case "endgroup":
				if len(scopes) > 1 && scopes[len(scopes)-1].kind == scopeSemiGroup {
					flushScopeLefts(&scopes[len(scopes)-1])
					scopes = scopes[:len(scopes)-1]
				}
			case "begin", "end", "qend":
				j := skipSpaceAndComments(tex, tk.e)
				if j >= len(tex) || tex[j] != '{' {
					return 0
				}
				e := matchBrace(tex, j)
				if e < 0 {
					return 0
				}
				envName := strings.TrimSpace(tex[j+1 : e-1])
				if name == "begin" {
					scopes = append(scopes, structScope{kind: scopeEnv, name: envName})
					envDepth++
					return e
				}
				envIdx := -1
				for k := len(scopes) - 1; k >= 1; k-- {
					if scopes[k].kind == scopeEnv {
						envIdx = k
						break
					}
				}
				if envIdx < 0 {
					if name == "qend" {
						// 无匹配的未闭合 \begin{env} 时，保守不动 \qend{...}
						return 0
					}
					edits = append(edits, texEdit{tk.s, e, ""})
					stats["孤立 \\end 剥除"]++
					return e
				}
				topName := scopes[envIdx].name
				if name == "qend" && envName != topName {
					// \qend 仅在闭合栈顶同名 \begin{env} 时视为 \end OCR 误识
					return 0
				}
				for k := len(scopes) - 1; k >= envIdx; k-- {
					flushScopeLefts(&scopes[k])
				}
				scopes = scopes[:envIdx]
				envDepth--
				if name == "qend" {
					edits = append(edits, texEdit{tk.s, e, `\end{` + topName + `}`})
					stats["OCR \\qend→\\end 修复"]++
				} else if envName != topName {
					edits = append(edits, texEdit{tk.s, e, `\end{` + topName + `}`})
					stats["环境名对齐 \\end"]++
				}
				return e
			case "left":
				top := &scopes[len(scopes)-1]
				top.lefts = append(top.lefts, leftEntry{pos: tk.s})
			case "middle":
				top := &scopes[len(scopes)-1]
				if len(top.lefts) > 0 {
					top.lefts[len(top.lefts)-1].hasMiddle = true
				}
			case "right":
				end, delim := nextDelimToken(tex, tk.e)
				top := &scopes[len(scopes)-1]
				if len(top.lefts) > 0 {
					top.lefts = top.lefts[:len(top.lefts)-1]
					if delim != "" {
						return end
					}
					return 0
				}
				rep := delim
				if delim == "." {
					rep = ""
				}
				if delim == "" {
					end = tk.e
				}
				edits = append(edits, texEdit{tk.s, end, rep})
				stats["孤立 \\right 剥除"]++
			}
		}
		return 0
	})
	for k := len(scopes) - 1; k >= 0; k-- {
		flushScopeLefts(&scopes[k])
	}
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// applyTexEdits 按起点倒序防重叠应用编辑，并防止剥除后前后 ASCII 字母拼接成新命令。
func applyTexEdits(tex string, edits []texEdit) string {
	sort.Slice(edits, func(a, b int) bool {
		if edits[a].s != edits[b].s {
			return edits[a].s > edits[b].s
		}
		return edits[a].e > edits[b].e
	})
	lastStart := len(tex)
	for _, ed := range edits {
		if ed.s < 0 || ed.e < ed.s || ed.e > lastStart {
			continue
		}
		rep := ed.r
		if ed.s > 0 && isASCIILetterByte(tex[ed.s-1]) {
			if (len(rep) > 0 && isASCIILetterByte(rep[0])) ||
				(len(rep) == 0 && ed.e < len(tex) && isASCIILetterByte(tex[ed.e])) {
				rep = " " + rep
			}
		}
		tex = tex[:ed.s] + rep + tex[ed.e:]
		lastStart = ed.s
	}
	return tex
}

// isASCIILetterByte 判断字节是否为 ASCII 英文字母（用于识别可能拼接为命令的边界）。
func isASCIILetterByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// HasResidualFormulaDamage 基于 TeX 词法与文本/数学模式识别，检查活动数学区内是否仍残留
// 空分式、截断控制词、孤立/非法数学定界符、连写重复上下标、未闭合环境或失衡花括号，以及 U+FFFD。
// 会跳过宏定义公式、\verb、% 注释、\text 等文本参数（含合法同组内嵌 \(...\)）及 \label/\ref/\url/\href 等原样参数。
func HasResidualFormulaDamage(tex string) bool {
	if tex == "" {
		return false
	}
	if strings.ContainsRune(tex, '\uFFFD') {
		return true
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return false
	}
	depth := 0
	for _, tk := range toks {
		switch tk.kind {
		case tokLBrace:
			depth++
		case tokRBrace:
			depth--
			if depth < 0 {
				return true
			}
		case tokCmd:
			switch tex[tk.s+1 : tk.e] {
			case "bgroup":
				depth++
			case "egroup":
				depth--
				if depth < 0 {
					return true
				}
			}
		}
	}
	if depth != 0 {
		return true
	}

	var envStack []string
	braceIDs := []int{0}
	nextBraceID := 0
	var parenStack []int
	damaged := false
	walkTeXModes(tex, toks, func(tk texTok, inText bool, _ int) int {
		if damaged {
			return len(tex)
		}
		if tk.kind == tokComment || tk.kind == tokVerb || tk.kind == tokSpace {
			return 0
		}
		switch tk.kind {
		case tokLBrace:
			nextBraceID++
			braceIDs = append(braceIDs, nextBraceID)
			return 0
		case tokRBrace:
			if len(braceIDs) > 1 {
				braceIDs = braceIDs[:len(braceIDs)-1]
			}
			return 0
		case tokCtrlSym:
			curGroup := braceIDs[len(braceIDs)-1]
			switch tex[tk.s:tk.e] {
			case `\(`:
				parenStack = append(parenStack, curGroup)
			case `\)`:
				// 合法 \(...\) 必须在文本模式内开启并在同一花括号组内闭合（闭合后 walkTeXModes 恢复 inText=true）。
				if !inText || len(parenStack) == 0 || parenStack[len(parenStack)-1] != curGroup {
					damaged = true
					return len(tex)
				}
				parenStack = parenStack[:len(parenStack)-1]
			}
			return 0
		}
		if inText {
			return 0
		}
		switch tk.kind {
		case tokCmd:
			name := tex[tk.s+1 : tk.e]
			switch name {
			case "q", "equivq":
				damaged = true
				return len(tex)
			case "frac", "dfrac", "tfrac":
				j1 := skipSpaceAndComments(tex, tk.e)
				if j1 < len(tex) && tex[j1] == '{' {
					if e1 := matchBrace(tex, j1); e1 > j1 && strings.TrimSpace(tex[j1+1:e1-1]) == "" {
						j2 := skipSpaceAndComments(tex, e1)
						if j2 < len(tex) && tex[j2] == '{' {
							if e2 := matchBrace(tex, j2); e2 > j2 && strings.TrimSpace(tex[j2+1:e2-1]) == "" {
								damaged = true
								return len(tex)
							}
						}
					}
				}
			case "begin", "end":
				j := skipSpaceAndComments(tex, tk.e)
				if j < len(tex) && tex[j] == '{' {
					if e := matchBrace(tex, j); e > j {
						envName := strings.TrimSpace(tex[j+1 : e-1])
						if name == "begin" {
							envStack = append(envStack, envName)
						} else if len(envStack) == 0 || envStack[len(envStack)-1] != envName {
							damaged = true
							return len(tex)
						} else {
							envStack = envStack[:len(envStack)-1]
						}
						return e
					}
				}
			case "label", "ref", "eqref":
				j := skipSpaceAndComments(tex, tk.e)
				if j < len(tex) && tex[j] == '*' {
					j = skipSpaceAndComments(tex, j+1)
				}
				if j < len(tex) && tex[j] == '{' {
					if e := matchBrace(tex, j); e > j {
						return e
					}
				}
			}
		case tokOther:
			ch := tex[tk.s:tk.e]
			if ch == "_" || ch == "^" {
				argStart := skipSpaceAndComments(tex, tk.e)
				if argStart >= len(tex) {
					return 0
				}
				var argEnd int
				if tex[argStart] == '{' {
					argEnd = matchBrace(tex, argStart)
				} else if tex[argStart] == '\\' {
					_, next, _ := repair.ReadTeXCtrlWord(tex, argStart)
					argEnd = next
				} else {
					_, sz := utf8.DecodeRuneInString(tex[argStart:])
					argEnd = argStart + sz
				}
				if argEnd > argStart {
					afterArg := skipSpaceAndComments(tex, argEnd)
					if afterArg < len(tex) && tex[afterArg:afterArg+1] == ch {
						damaged = true
						return len(tex)
					}
				}
			}
		}
		return 0
	})
	return damaged || len(parenStack) > 0 || len(envStack) > 0
}

// isStructuralTok 判断候选定界符是否为自身带结构语义的控制 token（避免被 \left/\right 吞并）。
func isStructuralTok(tok string) bool {
	switch tok {
	case `\left`, `\right`, `\middle`, `\begin`, `\end`, `\bgroup`, `\egroup`, `\begingroup`, `\endgroup`,
		`\\`, `\cr`, `\newline`, `&`, `{`, `}`:
		return true
	}
	return false
}
