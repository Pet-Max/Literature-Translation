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
	"overbar":       "overline",
	"Breve":         "breve",
	"textmathcal":   "mathcal",
	// KaTeX 不支持 \em / \itshape，映射到声明式斜体开关 \it（注意：嵌套在 \textbf 内部时双引擎会重置字重，
	// 但单独使用的 \em / {\em ...} 无法直接改为需要花括号实参的 \emph）。
	"em": "it",
}

// 仅在活动数学模式（!inText）下生效的替换：
// - \textless/\textgreater：KaTeX 仅在文本模式支持，数学模式不支持；
// - \mathbbm/\mathds：bbm/dsfont 常用黑板粗体宏，等价映射到双引擎支持的 \mathbb；
// - \mit：Plain TeX 数学斜体声明式开关，等价映射到同为声明式开关的 \it（避免 \mathit 后接 \mathrm 等命令时抛参错）；
// - \box：模态逻辑常见写法，数学模式等价映射到 \Box；
// - \hfill：数学模式内不可用，映射为 \qquad 保留水平留白；
// - \mathbfit：等价映射到双引擎支持的 \boldsymbol；
// - \AA/\textregistered：在数学模式外包 \text{...} 以消除严格模式告警并保持双引擎一致。
var texMathOnlyReplace = map[string]string{
	"textless":       "<",
	"textgreater":    ">",
	"mathbbm":        `\mathbb`,
	"mathds":         `\mathbb`,
	"mit":            `\it`,
	"box":            `\Box`,
	"hfill":          `\qquad`,
	"mathbfit":       `\boldsymbol`,
	"AA":             `\text{\AA}`,
	"textregistered": `\text{\textregistered}`,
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

// 双端渲染均拦截不受信任命令；此处仅统计受影响的公式数，
// 不上报具体 URL、路径或 HTML 属性参数，也不展开宏定义。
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

// sanitizeTex 清洗主入口。多步流水：命令与文本修饰归一 → 文本脚标/命令补 $ → 前置双脚标补基 →
// 兼容环境归一 → \qquad 清洗 → 行尾 \tag 合并 → 多 \tag 收敛 → 结构配对修补（编辑列表统一应用）；
// 迭代至不动点以消除级联暴露（如 \end&{} → \end{} → ""），保证单次调用即幂等。
func sanitizeTex(tex string) (string, TexFixStats) {
	stats := TexFixStats{}
	for pass := 0; pass < 64; pass++ {
		next := rewriteKnownCmds(tex, stats)
		next = wrapTextSuperscripts(next, stats)
		next = wrapTextMathCmds(next, stats)
		next = fixDoublePreScripts(next, stats)
		next = normalizeCompatEnvs(next, stats)
		next = sanitizeQquadBloat(next, stats)
		next = fixTagParenBraceMerge(next, stats)
		next = deduplicateTags(next, stats)
		next = fixStructure(next, stats)
		if next == tex {
			break
		}
		tex = next
	}
	return tex, stats
}

// fixTagParenBraceMerge 修复上游公式解析将行尾 \tag{\(...\)} 的闭合 `\)` 与 `}` 合并为 `\}` 的确定性损伤
// （如 \tag{\((IC_{1})\} → \tag{\((IC_{1})\)}）。
// 严格准入：仅在整条公式花括号净差恰好为 +1、\tag{ 后紧接 \(、且行尾为未配对 `}` 对应的 `\}` 时改写；
// 花括号已平衡的合法公式（如 \tag{\{a\}}）逐字节不变。
func fixTagParenBraceMerge(tex string, stats TexFixStats) string {
	if !strings.Contains(tex, `\tag`) || !strings.Contains(tex, `\}`) {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	// 仅在整条公式花括号净差恰好为 +1（恰好少一个未闭合的 `}`）时才考虑修复。
	depth := 0
	for _, tk := range toks {
		switch tk.kind {
		case tokLBrace:
			depth++
		case tokRBrace:
			depth--
			if depth < 0 {
				return tex
			}
		}
	}
	if depth != 1 {
		return tex
	}
	// 定位末尾非空白 token 必须为 `\}`
	lastIdx := len(toks) - 1
	for lastIdx >= 0 && toks[lastIdx].kind == tokSpace {
		lastIdx--
	}
	if lastIdx < 0 || toks[lastIdx].kind != tokCtrlSym || tex[toks[lastIdx].s:toks[lastIdx].e] != `\}` {
		return tex
	}
	prevIdx := lastIdx - 1
	for prevIdx >= 0 && toks[prevIdx].kind == tokSpace {
		prevIdx--
	}
	if prevIdx >= 0 && toks[prevIdx].kind == tokCmd {
		switch tex[toks[prevIdx].s+1 : toks[prevIdx].e] {
		case "right", "big", "Big", "bigg", "Bigg", "bigr", "Bigr", "biggr", "Biggr":
			return tex
		}
	}
	tailTok := toks[lastIdx]
	// 在活动数学区找到最后一个未闭合的 \tag{ 后紧接 \(
	var tagOpenPos int = -1
	var parenStart int = -1
	walkActiveTexTokens(tex, toks, func(tk texTok) int {
		if tk.kind != tokCmd || tex[tk.s:tk.e] != `\tag` {
			return 0
		}
		j := skipSpaceAndComments(tex, tk.e)
		if j < len(tex) && tex[j] == '*' {
			j = skipSpaceAndComments(tex, j+1)
		}
		if j >= len(tex) || tex[j] != '{' {
			return 0
		}
		if matchBrace(tex, j) >= 0 {
			return 0 // 已正常闭合的 \tag{...} 不动
		}
		k := skipSpaceAndComments(tex, j+1)
		if k+2 <= len(tex) && tex[k:k+2] == `\(` {
			tagOpenPos = j
			parenStart = k + 2
		}
		return 0
	})
	if tagOpenPos < 0 || parenStart < 0 || parenStart >= tailTok.s {
		return tex
	}
	// 检查 parenStart 到 tailTok.s 之间花括号完全平衡且不含 \( 或 \)
	inner := tex[parenStart:tailTok.s]
	if strings.Contains(inner, `\)`) || strings.Contains(inner, `\(`) {
		return tex
	}
	innerDepth := 0
	for _, itk := range scanTexTokens(inner) {
		switch itk.kind {
		case tokLBrace:
			innerDepth++
		case tokRBrace:
			innerDepth--
			if innerDepth < 0 {
				return tex
			}
		}
	}
	if innerDepth != 0 {
		return tex
	}
	stats["修复行尾 \\tag{\\(...\\} 合并闭合"]++
	return tex[:tailTok.s] + `\)}` + tex[tailTok.e:]
}

// wrapTextSuperscripts 在文本模式（\text{...} 等）下，为明确带花括号脚标的原子数学表达式
// （X^{Y}、X_{Y}、X_{Y}^{Z}、X^{Z}_{Y}）补齐行内数学定界符 $...$。
// 严格不触碰无花括号下划线标识符（如 \text{model_v1}）与转义 \_（如 \text{foo\_bar}），
// 不递归进入脚标花括号内部，并跳过 \ce/\pu/\SI/\tag/\url 等原生或化学参数组与宏定义公式。
func wrapTextSuperscripts(tex string, stats TexFixStats) string {
	if (!strings.ContainsRune(tex, '^') && !strings.ContainsRune(tex, '_')) || !strings.ContainsRune(tex, '\\') {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	var edits []texEdit
	walkTeXModes(tex, toks, func(tk texTok, inText bool, _ int) int {
		if tk.kind == tokCmd {
			if end := skipProtectedTeXCmdArgs(tex, tk); end != 0 {
				return end
			}
			return 0
		}
		if !inText {
			return 0
		}
		if tk.kind != tokOther {
			return 0
		}
		firstOp := tex[tk.s:tk.e]
		if firstOp != "^" && firstOp != "_" {
			return 0
		}
		j := tk.e
		for j < len(tex) && (tex[j] == ' ' || tex[j] == '\t') {
			j++
		}
		if j >= len(tex) || tex[j] != '{' {
			return 0
		}
		scriptEnd := matchBrace(tex, j)
		if scriptEnd < 0 {
			return 0
		}
		firstInner := tex[j+1 : scriptEnd-1]
		if strings.TrimSpace(firstInner) == "" || !safeTextScriptInner(firstInner, firstOp == "_") {
			return scriptEnd
		}
		// 可选地整体并入紧随的配对异向脚标（如 C_{b}^{2}、D_{mm^{\prime}}^{l}、x^{2}_{i}）
		finalEnd := scriptEnd
		k := scriptEnd
		for k < len(tex) && (tex[k] == ' ' || tex[k] == '\t') {
			k++
		}
		if k < len(tex) && (tex[k] == '^' || tex[k] == '_') {
			secondOp := tex[k : k+1]
			if secondOp == firstOp {
				// 连续同向脚标（如 a^{b}^{c}）属损伤形态，保守跳过交由下游处理
				return scriptEnd
			}
			j2 := k + 1
			for j2 < len(tex) && (tex[j2] == ' ' || tex[j2] == '\t') {
				j2++
			}
			if j2 < len(tex) && tex[j2] == '{' {
				if end2 := matchBrace(tex, j2); end2 > j2 {
					secondInner := tex[j2+1 : end2-1]
					if strings.TrimSpace(secondInner) != "" && safeTextScriptInner(secondInner, true) {
						// 再确认后面没有第三重脚标
						k2 := end2
						for k2 < len(tex) && (tex[k2] == ' ' || tex[k2] == '\t') {
							k2++
						}
						if k2 < len(tex) && (tex[k2] == '^' || tex[k2] == '_') {
							return end2
						}
						finalEnd = end2
					} else {
						return end2
					}
				} else {
					return scriptEnd
				}
			} else {
				return scriptEnd
			}
		}
		p := tk.s
		hadGap := false
		for p > 0 && (tex[p-1] == ' ' || tex[p-1] == '\t') {
			p--
			hadGap = true
		}
		if p > 0 && (tex[p-1] == '}' || tex[p-1] == '$') {
			// 基底为花括号组或刚结束的行内公式（如 $\theta^{i}$^{j}）时保守跳过，避免二次包裹掩盖受损双上标。
			return finalEnd
		}
		q := p
		for q > 0 && isASCIIAlnumByte(tex[q-1]) {
			q--
		}
		if q > 0 && (tex[q-1] == '_' || tex[q-1] == '^' || tex[q-1] == '\\') {
			return finalEnd
		}
		if firstOp == "_" {
			// 下标必须有明确紧邻或单字母数学基底（如 B_{i}、C_{b}^{2}、D_{max}、Re_{c}），
			// 禁止对无基底裸 _{...} 或长普通英文词（>4 字符）误包。
			base := tex[q:p]
			if base == "" || len(base) > 4 || (hadGap && len(base) > 1) {
				return finalEnd
			}
		} else {
			base := tex[q:p]
			if hadGap {
				if q == p || (len(base) > 1 && !allASCIIDigits(base)) {
					q = tk.s
				}
			} else if len(base) > 4 && !allASCIIDigits(base) {
				q = tk.s
			}
		}
		if len(edits) > 0 && q <= edits[len(edits)-1].e {
			prev := &edits[len(edits)-1]
			if q == prev.e {
				prev.e = finalEnd
				prev.r = "$" + tex[prev.s:finalEnd] + "$"
				stats["文本模式脚标补 $"]++
				return finalEnd
			}
			return finalEnd
		}
		edits = append(edits, texEdit{q, finalEnd, "$" + tex[q:finalEnd] + "$"})
		stats["文本模式脚标补 $"]++
		return finalEnd
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// safeTextScriptInner 检查文本模式上下标内容是否可安全并入行内 $...$，
// 拒绝含数学定界符、换行、注释、对齐符及结构化环境/文本切换命令的片段。
func safeTextScriptInner(s string, allowNestedScript bool) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '$', '\n', '\r', '%', '&':
			return false
		case '_':
			if !allowNestedScript {
				return false
			}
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

// 文本模式（\text{...}）下裸用不受支持的纯数学零参数命令白名单。
var textModeMathZeroArg = map[string]bool{
	"alpha": true, "beta": true, "gamma": true, "delta": true, "epsilon": true, "varepsilon": true,
	"zeta": true, "eta": true, "theta": true, "vartheta": true, "iota": true, "kappa": true,
	"lambda": true, "mu": true, "nu": true, "xi": true, "pi": true, "varpi": true,
	"rho": true, "varrho": true, "sigma": true, "varsigma": true, "tau": true, "upsilon": true,
	"phi": true, "varphi": true, "chi": true, "psi": true, "omega": true,
	"Gamma": true, "Delta": true, "Theta": true, "Lambda": true, "Xi": true, "Pi": true,
	"Sigma": true, "Upsilon": true, "Phi": true, "Psi": true, "Omega": true,
	"in": true, "notin": true, "leq": true, "le": true, "geq": true, "ge": true,
	"neq": true, "ne": true, "approx": true, "sim": true, "simeq": true, "equiv": true,
	"cong": true, "propto": true, "to": true, "rightarrow": true, "leftarrow": true,
	"Rightarrow": true, "Leftarrow": true, "leftrightarrow": true, "mapsto": true,
	"subset": true, "subseteq": true, "supset": true, "supseteq": true,
	"cup": true, "cap": true, "times": true, "cdot": true, "pm": true, "mp": true,
	"infty": true, "partial": true, "nabla": true, "forall": true, "exists": true,
	"emptyset": true, "varnothing": true, "mid": true, "parallel": true, "perp": true,
}

// 文本模式下裸用不受支持的带 1 个花括号参数的纯数学命令（不含在文本模式同样合法的 \underline）。
var textModeMathOneArg = map[string]bool{
	"mathbb": true, "mathcal": true, "mathfrak": true, "mathscr": true,
	"mathsf": true, "mathbf": true, "boldsymbol": true, "bm": true,
	"hat": true, "tilde": true, "bar": true, "vec": true, "dot": true, "ddot": true, "dddot": true,
	"check": true, "breve": true, "acute": true, "grave": true, "mathring": true,
	"overline": true, "widehat": true, "widetilde": true,
	"overrightarrow": true, "overleftarrow": true, "overleftrightarrow": true,
}

// skipProtectedTeXCmdArgs 在文本/数学模式扫描时整体跳过科学宏、标签、链接与图像命令的实参，
// 防止内部的 `_`、`^` 或裸数学命令被误包行内 `$...$`。
func skipProtectedTeXCmdArgs(tex string, tk texTok) int {
	cmd := tex[tk.s+1 : tk.e]
	argCount := 0
	switch cmd {
	case "ce", "pu", "si", "unit", "num", "ang", "tag", "label", "ref", "eqref",
		"url", "includegraphics":
		argCount = 1
	case "SI", "qty", "href", "htmlClass", "htmlId", "htmlStyle", "htmlData":
		argCount = 2
	case "SIrange", "qtyrange":
		argCount = 3
	}
	if argCount == 0 {
		return 0
	}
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
		urlMode := a == 0 && (cmd == "url" || cmd == "href")
		e := repair.MatchTeXBrace(tex, j, urlMode)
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

// wrapTextMathCmds 在文本模式（\text{...} 等）下，为裸露的纯数学命令（如 \theta、\in、\leq、\mathbb{R}）
// 补齐行内数学定界符 $...$。严格跳过原样参数与宏定义，不触碰任何合法文本命令。
func wrapTextMathCmds(tex string, stats TexFixStats) string {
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
		// 跳过原样/科学/标签命令参数
		if end := skipProtectedTeXCmdArgs(tex, tk); end != 0 {
			return end
		}
		if !inText {
			return 0
		}
		// 若前方紧邻无花括号重音/字体修饰命令（如 \text{\boldsymbol \mathcal{W}}、\text{\hat \alpha}），保守跳过防拆断嵌套命令
		if prev := tk.s - 1; prev >= 0 {
			for prev >= 0 && (tex[prev] == ' ' || tex[prev] == '\t') {
				prev--
			}
			if prev >= 0 && isASCIILetterByte(tex[prev]) {
				p := prev
				for p > 0 && isASCIILetterByte(tex[p-1]) {
					p--
				}
				if p > 0 && tex[p-1] == '\\' && hasOddLeadingBackslashes(tex, p-1) {
					prevCmd := tex[p : prev+1]
					if prevCmd == "mathrm" || prevCmd == "mathit" || textModeMathOneArg[prevCmd] {
						return 0
					}
				}
			}
		}
		end := 0
		if textModeMathZeroArg[name] {
			end = tk.e
		} else if textModeMathOneArg[name] {
			j := skipSpaceAndComments(tex, tk.e)
			if j < len(tex) && tex[j] == '{' {
				e := matchBrace(tex, j)
				if e > j && safeTextScriptInner(tex[j+1:e-1], true) {
					end = e
				}
			}
		} else if name == "stackrel" {
			j1 := skipSpaceAndComments(tex, tk.e)
			if j1 < len(tex) && tex[j1] == '{' {
				if e1 := matchBrace(tex, j1); e1 > j1 && safeTextScriptInner(tex[j1+1:e1-1], true) {
					j2 := skipSpaceAndComments(tex, e1)
					if j2 < len(tex) && tex[j2] == '{' {
						if e2 := matchBrace(tex, j2); e2 > j2 && safeTextScriptInner(tex[j2+1:e2-1], true) {
							end = e2
						}
					}
				}
			}
		}
		if end == 0 {
			return 0
		}
		// 若紧跟合法的 _{...}/^{...} 或单字符 _x/^x，一并纳入同一数学片段（同向脚标最多吸收一次）
		seenSub, seenSup := false, false
		for {
			k := end
			for k < len(tex) && (tex[k] == ' ' || tex[k] == '\t') {
				k++
			}
			if k < len(tex) && (tex[k] == '_' || tex[k] == '^') {
				isSub := tex[k] == '_'
				if (isSub && seenSub) || (!isSub && seenSup) {
					break
				}
				m := k + 1
				for m < len(tex) && (tex[m] == ' ' || tex[m] == '\t') {
					m++
				}
				if m < len(tex) && tex[m] == '{' {
					if me := matchBrace(tex, m); me > m && safeTextScriptInner(tex[m+1:me-1], true) {
						end = me
						if isSub {
							seenSub = true
						} else {
							seenSup = true
						}
						continue
					}
				} else if m < len(tex) && (isASCIIAlnumByte(tex[m]) || tex[m] == '*' || tex[m] == '+' || tex[m] == '-' || tex[m] == '\'') {
					end = m + 1
					if isSub {
						seenSub = true
					} else {
						seenSup = true
					}
					continue
				} else if m < len(tex) && tex[m] == '\\' {
					if subCmd, subEnd, isVerb := repair.ReadTeXCtrlWord(tex, m); !isVerb && subCmd == "prime" {
						end = subEnd
						if isSub {
							seenSub = true
						} else {
							seenSup = true
						}
						continue
					}
				}
			}
			break
		}
		if len(edits) > 0 && tk.s <= edits[len(edits)-1].e {
			return end
		}
		edits = append(edits, texEdit{tk.s, end, "$" + tex[tk.s:end] + "$"})
		stats["文本模式数学命令补 $"]++
		return end
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// fixDoublePreScripts 在活动数学模式下，为紧跟在同向脚本之后的前置脚本插入空基 {}
// （例如 \int_{\mathbb{S}^2} _{2} Y → \int_{\mathbb{S}^2} {}_{2} Y，
// 或 (A-B)^{1/2} ^{1}\mathbf{M} → (A-B)^{1/2} {}^{1}\mathbf{M}）。
// 合法 TeX 不含连续同向脚标，该规则不改变合法公式。
func fixDoublePreScripts(tex string, stats TexFixStats) string {
	if !strings.ContainsRune(tex, '_') && !strings.ContainsRune(tex, '^') {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	var edits []texEdit
	walkTeXModes(tex, toks, func(tk texTok, inText bool, _ int) int {
		if inText || tk.kind != tokOther {
			return 0
		}
		ch := tex[tk.s:tk.e]
		if ch != "_" && ch != "^" {
			return 0
		}
		argStart := skipSpaceAndComments(tex, tk.e)
		if argStart >= len(tex) || tex[argStart] != '{' {
			// 仅放行首脚本显式带花括号的合法连写模式（如 \int_{\mathbb{S}^2} _{2} Y 或 (A-B)^{1/2} ^{1}\mathbf{M}），
			// 未加括号的残缺下标（如 \kappa _ g _ {3}）属于上游损伤，由 HasResidualFormulaDamage 报告。
			return 0
		}
		argEnd := matchBrace(tex, argStart)
		if argEnd <= argStart {
			return 0
		}
		secondPos := skipSpaceAndComments(tex, argEnd)
		if secondPos >= len(tex) || tex[secondPos:secondPos+1] != ch {
			return 0
		}
		// 第二个脚本必须有完整参数且紧跟合法数学基底（字母/括号/非结构命令），避免误改残缺语法
		arg2Start := skipSpaceAndComments(tex, secondPos+1)
		if arg2Start >= len(tex) {
			return 0
		}
		var arg2End int
		if tex[arg2Start] == '{' {
			arg2End = matchBrace(tex, arg2Start)
		} else if isASCIIAlnumByte(tex[arg2Start]) {
			arg2End = arg2Start + 1
		} else {
			return 0
		}
		if arg2End <= arg2Start {
			return 0
		}
		after2 := skipSpaceAndComments(tex, arg2End)
		if after2 >= len(tex) {
			return 0
		}
		nextB := tex[after2]
		if nextB == '\\' {
			cmd, _, isVerb := repair.ReadTeXCtrlWord(tex, after2)
			if isVerb || !doublePreScriptBaseCmds[cmd] {
				return 0
			}
		} else if !isASCIILetterByte(nextB) && nextB != '(' && nextB != '[' && nextB != '{' {
			return 0
		}
		edits = append(edits, texEdit{secondPos, secondPos, "{}"})
		stats["前置上下标补空基 {}"]++
		return arg2End
	})
	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// doublePreScriptBaseCmds 允许在其前方补空基 {} 的合法后继 TeX 基底命令白名单（左定界、字体、重音、构造与希腊符号）。
var doublePreScriptBaseCmds = map[string]bool{
	"left": true, "bigl": true, "Bigl": true, "biggl": true, "Biggl": true,
	"mathrm": true, "mathbf": true, "mathit": true, "mathsf": true, "mathtt": true,
	"mathcal": true, "mathbb": true, "mathfrak": true, "mathscr": true,
	"boldsymbol": true, "bm": true, "pmb": true,
	"text": true, "textrm": true, "textbf": true, "textit": true, "textsf": true, "texttt": true, "operatorname": true,
	"hat": true, "widehat": true, "tilde": true, "widetilde": true, "bar": true,
	"overline": true, "underline": true, "vec": true, "dot": true, "ddot": true, "dddot": true,
	"check": true, "breve": true, "acute": true, "grave": true, "mathring": true,
	"sqrt": true, "frac": true, "dfrac": true, "tfrac": true, "cfrac": true, "binom": true,
	"overset": true, "underset": true, "stackrel": true, "boxed": true,
	"alpha": true, "beta": true, "gamma": true, "delta": true, "epsilon": true, "varepsilon": true,
	"zeta": true, "eta": true, "theta": true, "vartheta": true, "iota": true, "kappa": true,
	"lambda": true, "mu": true, "nu": true, "xi": true, "pi": true, "varpi": true,
	"rho": true, "varrho": true, "sigma": true, "varsigma": true, "tau": true, "upsilon": true,
	"phi": true, "varphi": true, "chi": true, "psi": true, "omega": true,
	"Gamma": true, "Delta": true, "Theta": true, "Lambda": true, "Xi": true, "Pi": true,
	"Sigma": true, "Upsilon": true, "Phi": true, "Psi": true, "Omega": true,
	"varGamma": true, "varDelta": true, "varTheta": true, "varLambda": true, "varXi": true,
	"varPi": true, "varSigma": true, "varUpsilon": true, "varPhi": true, "varPsi": true, "varOmega": true,
	"ell": true, "imath": true, "jmath": true, "nabla": true, "partial": true, "infty": true,
	"hbar": true, "wp": true, "Re": true, "Im": true, "aleph": true,
}

// rewriteKnownCmds 基于词法器应用同义映射、数学模式比较/黑板宏与 \prescript 等价清洗、
// 数学模式严格告警字符归一（– → \text{–}、† → \dagger）及空转命令剥除，
// 跳过 \\、% 注释、\verb、原样参数及 \TextOrMath 未生效分支。
func rewriteKnownCmds(tex string, stats TexFixStats) string {
	if !strings.ContainsRune(tex, '\\') && !strings.ContainsRune(tex, '–') && !strings.ContainsRune(tex, '†') {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	var edits []texEdit
	walkTeXModes(tex, toks, func(tk texTok, inText bool, _ int) int {
		if tk.kind == tokOther && !inText {
			ch := tex[tk.s:tk.e]
			switch ch {
			case "–":
				rep := `\text{–}`
				if needsBraceGroupBefore(tex, tk.s) {
					rep = `{` + rep + `}`
				}
				stats["数学模式 en-dash→\\text{–}"]++
				edits = append(edits, texEdit{tk.s, tk.e, rep})
			case "†":
				rep := `\dagger`
				if tk.e < len(tex) && isASCIILetterByte(tex[tk.e]) {
					rep = `\dagger `
				}
				stats["数学模式 †→\\dagger"]++
				edits = append(edits, texEdit{tk.s, tk.e, rep})
			}
			return 0
		}
		if tk.kind != tokCmd {
			return 0
		}
		name := tex[tk.s+1 : tk.e]
		if !inText {
			if name == "for" {
				// 数学模式下 \for 不是任何合法命令；仅当后紧跟空白 + 整词 "all" 时归并为 \forall
				j := tk.e
				for j < len(tex) && (tex[j] == ' ' || tex[j] == '\t') {
					j++
				}
				if j > tk.e && strings.HasPrefix(tex[j:], "all") &&
					(j+3 >= len(tex) || !isASCIILetterByte(tex[j+3])) {
					stats["合并 \\for all→\\forall"]++
					edits = append(edits, texEdit{tk.s, j + 3, `\forall`})
					return j + 3
				}
			}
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
			if repair.TeXAccentWrapCmds[name] {
				if rep, end, ok := wrapUnbracedAccentFontTex(tex, name, tk.e); ok {
					stats["补齐重音内嵌字体花括号"]++
					edits = append(edits, texEdit{tk.s, end, rep})
					return end
				}
			}
			if rep, ok := texMathOnlyReplace[name]; ok {
				outRep := rep
				if strings.HasPrefix(rep, `\text{`) && needsBraceGroupBefore(tex, tk.s) {
					outRep = `{` + rep + `}`
				}
				stats["数学模式 \\"+name+"→"+rep]++
				edits = append(edits, texEdit{tk.s, tk.e, outRep})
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

// wrapUnbracedAccentFontTex 在活动数学模式下为无外层花括号的重音+字体宏
// （如 \mathring \mathrm{A}）补齐外层花括号，覆盖 \(...\) 及直通 render 路径。
func wrapUnbracedAccentFontTex(tex, accent string, afterAccent int) (string, int, bool) {
	j := skipSpaceAndComments(tex, afterAccent)
	if strings.ContainsRune(tex[afterAccent:j], '%') || j >= len(tex) || tex[j] != '\\' {
		return "", 0, false
	}
	fontCmd, m, isVerb := repair.ReadTeXCtrlWord(tex, j)
	if isVerb || !repair.TeXAccentFontArgCmds[fontCmd] {
		return "", 0, false
	}
	p := m
	if fontCmd == "operatorname" && p < len(tex) && tex[p] == '*' {
		p++
	}
	p = skipSpaceAndComments(tex, p)
	if strings.ContainsRune(tex[m:p], '%') || p >= len(tex) || tex[p] != '{' {
		return "", 0, false
	}
	endBrace := matchBrace(tex, p)
	if endBrace <= p {
		return "", 0, false
	}
	return `\` + accent + `{` + tex[j:endBrace] + `}`, endBrace, true
}

// argTakingPrefixCmds 是在未加花括号时直接消费紧随单个记号的 TeX 数学修饰/构造命令集合；
// 当紧随其后的单个记号被展开为多记号形式（如 \text{–}、\text{\AA}）时，需外包 {...} 保持参数完整。
var argTakingPrefixCmds = map[string]bool{
	"hat": true, "tilde": true, "bar": true, "overbar": true, "vec": true,
	"dot": true, "ddot": true, "dddot": true, "ddddot": true,
	"check": true, "widecheck": true, "acute": true, "grave": true,
	"breve": true, "Breve": true, "mathring": true,
	"overline": true, "underline": true, "widehat": true, "widetilde": true,
	"overrightarrow": true, "overleftarrow": true, "overleftrightarrow": true,
	"overbrace": true, "underbrace": true, "xrightarrow": true, "xleftarrow": true,
	"mathrm": true, "mathbf": true, "mathit": true, "mathsf": true, "mathtt": true,
	"mathcal": true, "textmathcal": true, "mathbb": true, "mathbbm": true, "mathds": true,
	"mathfrak": true, "mathscr": true, "mathbfit": true,
	"boldsymbol": true, "bm": true, "pmb": true,
	"sqrt": true, "frac": true, "dfrac": true, "tfrac": true, "cfrac": true,
	"binom": true, "dbinom": true, "tbinom": true,
	"overset": true, "underset": true, "stackrel": true, "boxed": true,
	"cancel": true, "bcancel": true, "xcancel": true,
	"phantom": true, "hphantom": true, "vphantom": true, "smash": true,
	"text": true, "raisebox": true,
}

var twoArgPrefixCmds = map[string]bool{
	"frac": true, "dfrac": true, "tfrac": true, "cfrac": true,
	"binom": true, "dbinom": true, "tbinom": true,
	"overset": true, "underset": true, "stackrel": true,
	"textcolor": true, "colorbox": true, "raisebox": true,
}

var optArgPrefixCmds = map[string]bool{
	"sqrt": true, "xrightarrow": true, "xleftarrow": true,
}

// hasOddLeadingBackslashes 统计 tex[bsPos] 及其左侧连续反斜杠的个数是否为奇数，
// 用于判断紧随其后的字符是否处于转义状态。
func hasOddLeadingBackslashes(tex string, bsPos int) bool {
	bs := 0
	for r := bsPos; r >= 0 && tex[r] == '\\'; r-- {
		bs++
	}
	return bs%2 == 1
}

// matchGroupBackward 从 closeIdx 处的闭合定界符向前查找与之平衡的开定界符，
// 跳过被转义的定界符；返回开定界符索引，未找到返回 -1。
func matchGroupBackward(tex string, closeIdx int, openCh, closeCh byte) int {
	if closeIdx < 0 || tex[closeIdx] != closeCh {
		return -1
	}
	depth := 0
	for i := closeIdx; i >= 0; i-- {
		if i > 0 && hasOddLeadingBackslashes(tex, i-1) {
			continue
		}
		if tex[i] == closeCh {
			depth++
		} else if tex[i] == openCh {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// needsBraceGroupBefore 判断 pos 处若替换为多记号 TeX 序列（如 \text{–}、\text{\AA}），
// 是否需要外包 {...} 以避免被前置 ^、_ 或无花括号参数命令（含多参/可选参命令的后续参数）拆散。
func needsBraceGroupBefore(tex string, pos int) bool {
	cur := pos - 1
	for cur >= 0 && (tex[cur] == ' ' || tex[cur] == '\t' || tex[cur] == '\n' || tex[cur] == '\r') {
		cur--
	}
	if cur < 0 {
		return false
	}
	if tex[cur] == '^' || tex[cur] == '_' {
		return cur == 0 || !hasOddLeadingBackslashes(tex, cur-1)
	}
	groupCount := 0
	for groupCount < 2 && cur >= 0 && tex[cur] == '}' {
		openIdx := matchGroupBackward(tex, cur, '{', '}')
		if openIdx < 0 {
			return false
		}
		groupCount++
		cur = openIdx - 1
		for cur >= 0 && (tex[cur] == ' ' || tex[cur] == '\t' || tex[cur] == '\n' || tex[cur] == '\r') {
			cur--
		}
	}
	hadBracket := false
	if cur >= 0 && tex[cur] == ']' {
		openIdx := matchGroupBackward(tex, cur, '[', ']')
		if openIdx < 0 {
			return false
		}
		hadBracket = true
		cur = openIdx - 1
		for cur >= 0 && (tex[cur] == ' ' || tex[cur] == '\t' || tex[cur] == '\n' || tex[cur] == '\r') {
			cur--
		}
	}
	if cur < 0 || !isASCIILetterByte(tex[cur]) {
		return false
	}
	q := cur
	for q > 0 && isASCIILetterByte(tex[q-1]) {
		q--
	}
	if q == 0 || tex[q-1] != '\\' || !hasOddLeadingBackslashes(tex, q-1) {
		return false
	}
	cmd := tex[q : cur+1]
	switch groupCount {
	case 0:
		if hadBracket {
			return optArgPrefixCmds[cmd]
		}
		return argTakingPrefixCmds[cmd]
	case 1:
		return twoArgPrefixCmds[cmd]
	case 2:
		return cmd == "fcolorbox"
	}
	return false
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
	texGroupDepth := 0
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
			case "begingroup":
				texGroupDepth++
			case "endgroup":
				texGroupDepth--
				if texGroupDepth < 0 {
					return true
				}
			}
		}
	}
	if depth != 0 || texGroupDepth != 0 {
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
			case "q", "equivq", "qend":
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

// sanitizeQquadBloat 收敛多行数学环境中行首、行尾的过量 qquad。
// 仅含空白、注释、列分隔与 quad/qquad 的行是合法布局，保留其全部行列及间距。
// 含正文的行保留原有行尾 >=3 个 qquad 清理和行首 >=6 个封顶为 2 个的行为，
// 行中交换图箭头之间的间距保持原样。
func sanitizeQquadBloat(tex string, stats TexFixStats) string {
	if !strings.Contains(tex, `\qquad`) && !strings.Contains(tex, `\quad`) {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}

	const (
		qItemSpace uint8 = iota
		qItemComment
		qItemAmp
		qItemQuad
		qItemQquad
		qItemOther
	)
	type qRowItem struct {
		kind uint8
		s, e int
	}
	type qEnvFrame struct {
		active     bool
		braceDepth int
		items      []qRowItem
	}

	isMultiRowQEnv := func(name string) bool {
		switch name {
		case "array", "align", "align*", "aligned", "gather", "gather*", "gathered":
			return true
		}
		return false
	}

	var edits []texEdit
	flushRow := func(fr *qEnvFrame) {
		if !fr.active || len(fr.items) == 0 {
			fr.items = nil
			return
		}
		items := fr.items
		fr.items = nil

		// 纯空白间隔行承载版式间距信息，不作为源码损伤证据。
		hasOther := false
		for _, it := range items {
			if it.kind == qItemOther {
				hasOther = true
				break
			}
		}
		if !hasOther {
			return
		}

		// (2) 行尾连续 >=3 个 \qquad 剥除
		var tailQ []qRowItem
		for i := len(items) - 1; i >= 0; i-- {
			switch items[i].kind {
			case qItemSpace, qItemComment:
				continue
			case qItemQquad:
				tailQ = append(tailQ, items[i])
			default:
				i = -1
			}
		}
		if len(tailQ) >= 3 {
			first := tailQ[len(tailQ)-1]
			last := tailQ[0]
			edits = append(edits, texEdit{first.s, last.e, ""})
			stats["清除行尾过量 \\qquad"]++
		}

		// (3) 行首连续 >=6 个 \qquad 封顶为 2 个（允许跳过最多一个前导 &）
		var headQ []qRowItem
		seenAmp := false
		for i := 0; i < len(items); i++ {
			switch items[i].kind {
			case qItemSpace, qItemComment:
				continue
			case qItemAmp:
				if seenAmp || len(headQ) > 0 {
					i = len(items)
					break
				}
				seenAmp = true
			case qItemQquad:
				headQ = append(headQ, items[i])
			default:
				i = len(items)
			}
		}
		if len(headQ) >= 6 {
			edits = append(edits, texEdit{headQ[1].e, headQ[len(headQ)-1].e, ""})
			stats["收敛行首过量 \\qquad"]++
		}
	}

	var stack []qEnvFrame
	appendOther := func(fr *qEnvFrame, s, e int) {
		if !fr.active {
			return
		}
		if len(fr.items) == 0 || fr.items[len(fr.items)-1].kind != qItemOther {
			fr.items = append(fr.items, qRowItem{kind: qItemOther, s: s, e: e})
		}
	}

	walkTeXModes(tex, toks, func(tk texTok, inText bool, braceDepth int) int {
		if !inText && tk.kind == tokCmd {
			name := tex[tk.s+1 : tk.e]
			if name == "begin" {
				j := skipSpaceAndComments(tex, tk.e)
				if j < len(tex) && tex[j] == '{' {
					if e := matchBrace(tex, j); e > j {
						envName := strings.TrimSpace(tex[j+1 : e-1])
						after := e
						if envName == "array" {
							p := skipSpaceAndComments(tex, after)
							if p < len(tex) && tex[p] == '[' {
								if optEnd := skipOptionalBracket(tex, p); optEnd > p {
									p = skipSpaceAndComments(tex, optEnd)
								}
							}
							if p < len(tex) && tex[p] == '{' {
								if ce := matchBrace(tex, p); ce > p {
									after = ce
								}
							}
						}
						if len(stack) > 0 {
							appendOther(&stack[len(stack)-1], tk.s, after)
						}
						stack = append(stack, qEnvFrame{
							active:     isMultiRowQEnv(envName),
							braceDepth: braceDepth,
						})
						return after
					}
				}
			} else if name == "end" {
				j := skipSpaceAndComments(tex, tk.e)
				if j < len(tex) && tex[j] == '{' {
					if e := matchBrace(tex, j); e > j {
						if len(stack) > 0 {
							top := &stack[len(stack)-1]
							flushRow(top)
							stack = stack[:len(stack)-1]
						}
						return e
					}
				}
			}
		}

		if len(stack) == 0 {
			return 0
		}
		top := &stack[len(stack)-1]
		if !top.active {
			return 0
		}
		if inText || braceDepth > top.braceDepth {
			appendOther(top, tk.s, tk.e)
			return 0
		}

		switch tk.kind {
		case tokSpace:
			top.items = append(top.items, qRowItem{kind: qItemSpace, s: tk.s, e: tk.e})
		case tokComment:
			top.items = append(top.items, qRowItem{kind: qItemComment, s: tk.s, e: tk.e})
		case tokAmp:
			top.items = append(top.items, qRowItem{kind: qItemAmp, s: tk.s, e: tk.e})
		case tokCtrlSym:
			if tex[tk.s:tk.e] == `\\` {
				termEnd := tk.e
				p := skipInlineTexSpace(tex, termEnd)
				if p < len(tex) && tex[p] == '*' {
					termEnd = p + 1
					p = skipInlineTexSpace(tex, termEnd)
				}
				if p < len(tex) && tex[p] == '[' {
					if optEnd := skipOptionalBracket(tex, p); optEnd > p {
						termEnd = optEnd
					}
				}
				flushRow(top)
				return termEnd
			}
			appendOther(top, tk.s, tk.e)
		case tokCmd:
			switch tex[tk.s+1 : tk.e] {
			case "qquad":
				top.items = append(top.items, qRowItem{kind: qItemQquad, s: tk.s, e: tk.e})
			case "quad":
				top.items = append(top.items, qRowItem{kind: qItemQuad, s: tk.s, e: tk.e})
			case "cr":
				flushRow(top)
			case "hline":
				flushRow(top)
			default:
				appendOther(top, tk.s, tk.e)
			}
		default:
			appendOther(top, tk.s, tk.e)
		}
		return 0
	})

	if len(edits) == 0 {
		return tex
	}
	return applyTexEdits(tex, edits)
}

// skipInlineTexSpace 返回从 pos 起跳过空格与制表符后的索引。
func skipInlineTexSpace(tex string, pos int) int {
	for pos < len(tex) && (tex[pos] == ' ' || tex[pos] == '\t') {
		pos++
	}
	return pos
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
