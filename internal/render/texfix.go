package render

import (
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

// multiTagEnvs 是内嵌 KaTeX 0.16.22 实测支持逐行 \tag / \tag* 的全部顶层环境。
var multiTagEnvs = map[string]bool{
	"align":    true,
	"align*":   true,
	"alignat":  true,
	"alignat*": true,
	"gather":   true,
	"gather*":  true,
}

// indepSingleTagEnvs 是 KaTeX 0.16.22 实测各自拥有独立单 \tag 作用域的顶层环境
// （连续两个 equation/equation* 或后接 align/顶层 \tag 均合法；aligned/gathered/split/array/CD/cases 不独立）。
var indepSingleTagEnvs = map[string]bool{
	"equation":  true,
	"equation*": true,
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
	stats    TexFixStats // 规则命中明细（次数口径）
	affected int         // 命中过至少一条规则的公式数（公式口径）
}

func (f *texFixer) fix(tex string) string {
	out, stats := sanitizeTex(tex)
	if f != nil {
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

// sanitizeTex 清洗主入口。三步流水：命令级改写 → 多 \tag 收敛 →
// 结构配对修补（编辑列表统一应用）；迭代至不动点以消除级联暴露（如 \end&{} → \end{} → ""），保证单次调用即幂等。
func sanitizeTex(tex string) (string, TexFixStats) {
	stats := TexFixStats{}
	for pass := 0; pass < 64; pass++ {
		next := rewriteKnownCmds(tex, stats)
		next = keepFirstTag(next, stats)
		next = fixStructure(next, stats)
		if next == tex {
			break
		}
		tex = next
	}
	return tex, stats
}

// rewriteKnownCmds 基于词法器应用同义映射与空转命令剥除，跳过 \\、% 注释、\verb、原样参数及 \TextOrMath 未生效分支。
func rewriteKnownCmds(tex string, stats TexFixStats) string {
	if !strings.ContainsRune(tex, '\\') {
		return tex
	}
	toks := scanTexTokens(tex)
	var edits []texEdit
	walkActiveTexTokens(tex, toks, func(tk texTok) int {
		if tk.kind != tokCmd {
			return 0
		}
		name := tex[tk.s+1 : tk.e]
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

func matchBrace(tex string, i int) int {
	return repair.MatchTeXBrace(tex, i, false)
}

// keepFirstTag 按 KaTeX 0.16.22 实际能力收敛多 \tag / \tag*：
// - align / align* / alignat / alignat* / gather / gather* 顶层环境每行允许 1 个 \tag（或 \tag*），且各独立环境互不污染；
// - equation / equation* 顶层环境各自独立允许 1 个 \tag（或 \tag*），结束后不污染后续环境；
// - 其余环境（aligned/gathered/array/split/CD/cases 等）与顶层共享首个 \tag；
// - 含宏定义（\def/\newcommand 等）时整条公式保守跳过，避免删掉真实 \tag 或误留未执行宏体内的 \tag。
func keepFirstTag(tex string, stats TexFixStats) string {
	if !strings.Contains(tex, `\tag`) {
		return tex
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex
	}
	type envFrame struct {
		multi     bool
		indep     bool
		baseBrace int
		baseLeft  int
		rowHasTag bool
	}
	var envs []envFrame
	var edits []texEdit
	braceDepth := 0
	leftDepth := 0
	globalHasTag := false

	walkActiveTexTokens(tex, toks, func(tk texTok) int {
		switch tk.kind {
		case tokLBrace:
			braceDepth++
		case tokRBrace:
			if braceDepth > 0 {
				braceDepth--
			}
		case tokCtrlSym:
			if tex[tk.s:tk.e] == `\\` && len(envs) == 1 && envs[0].multi && braceDepth == envs[0].baseBrace && leftDepth == envs[0].baseLeft {
				envs[0].rowHasTag = false
			}
		case tokCmd:
			name := tex[tk.s+1 : tk.e]
			switch name {
			case "bgroup":
				braceDepth++
			case "egroup":
				if braceDepth > 0 {
					braceDepth--
				}
			case "left":
				leftDepth++
			case "right":
				if leftDepth > 0 {
					leftDepth--
				}
			case "cr", "newline":
				if len(envs) == 1 && envs[0].multi && braceDepth == envs[0].baseBrace && leftDepth == envs[0].baseLeft {
					envs[0].rowHasTag = false
				}
			case "begin", "end":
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
					isTop := len(envs) == 0
					envs = append(envs, envFrame{
						multi:     isTop && multiTagEnvs[envName],
						indep:     isTop && (multiTagEnvs[envName] || indepSingleTagEnvs[envName]),
						baseBrace: braceDepth,
						baseLeft:  leftDepth,
					})
				} else if len(envs) > 0 {
					envs = envs[:len(envs)-1]
				}
				return e
			case "tag":
				j := skipSpaceAndComments(tex, tk.e)
				starEnd := tk.e
				if j < len(tex) && tex[j] == '*' {
					j++
					starEnd = j
					j = skipSpaceAndComments(tex, j)
				}
				hasArg := j < len(tex) && tex[j] == '{'
				argEnd := -1
				if hasArg {
					argEnd = matchBrace(tex, j)
				}
				keep := false
				if len(envs) >= 1 && envs[0].indep && !globalHasTag {
					if !envs[0].rowHasTag {
						envs[0].rowHasTag = true
						keep = true
					}
				} else if !globalHasTag {
					globalHasTag = true
					keep = true
				}
				if keep {
					if hasArg && argEnd > 0 {
						return argEnd
					}
					return starEnd
				}
				stripEnd := j
				if hasArg && argEnd > 0 {
					stripEnd = argEnd
				}
				edits = append(edits, texEdit{tk.s, stripEnd, ""})
				return stripEnd
			}
		}
		return 0
	})
	if len(edits) == 0 {
		return tex
	}
	out := applyTexEdits(tex, edits)
	if out != tex {
		stats["多 \\tag 只留首个"]++
	}
	return out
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
			case "begin", "end":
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
					edits = append(edits, texEdit{tk.s, e, ""})
					stats["孤立 \\end 剥除"]++
					return e
				}
				for k := len(scopes) - 1; k >= envIdx; k-- {
					flushScopeLefts(&scopes[k])
				}
				topName := scopes[envIdx].name
				scopes = scopes[:envIdx]
				envDepth--
				if envName != topName {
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

// isStructuralTok 判断候选定界符是否为自身带结构语义的控制 token（避免被 \left/\right 吞并）。
func isStructuralTok(tok string) bool {
	switch tok {
	case `\left`, `\right`, `\middle`, `\begin`, `\end`, `\bgroup`, `\egroup`, `\begingroup`, `\endgroup`,
		`\\`, `\cr`, `\newline`, `&`, `{`, `}`:
		return true
	}
	return false
}
