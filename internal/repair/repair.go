// Package repair 用原 PDF 文本层校准 MinerU 解析 MD 的三类损伤。
//
//  1. 拼写损伤：MinerU 云端（vlm 与 pipeline 皆然）对页面重新做文字识别，
//     衬线体 "ff" 常被误读为单个 f（different→diferent、diffusion→difusion），
//     行尾连字符偶尔合并不当（timedomain、one-toone、configura tion）。
//     以原 PDF 文本层为词表：
//     - 词在词表中 → 保留；
//     - 词不在词表，但与相邻非词拼接后成词（configura+tion）→ 合并；
//     - 词不在词表，但可拆成两个词表词（timedomain→time domain）→ 拆分；
//     - 词不在词表，但词表中恰有一个编辑距离 ≤1 的候选（diferent→different）→ 替换；
//     - 其余不动并记录（避免误伤）。
//  2. 真词损伤：连字误读恰好产出合法英文词（offer→over、fields→yields、
//     off-diagonal→of-diagonal），词表法原理上拦不住。改用上下文锚定：
//     MD 与原文的分词序列近似平行，分歧块为"MD 单词 ↔ 原文唯一词表候选"
//     且编辑距离 ≤2 时替换（anchorRepair）。
//  3. 符号损伤：MinerU 丢失或误写数学符号——|00⟩ 丢成 |00i、⟩⟨ 误写成
//     \right.\left.、行内公式丢 →、LaTeX 引号被误认为公式。按白名单规则
//     修复（normalizeSymbols）；凡涉及具体内容的替换，一律先在原文文本层
//     找到锚点才落笔，找不到只记录不动。
//
// 原 PDF 文本层先经 normalizeOrig 归一（CM 字体连字 ﬀﬁﬂ 等还原为字母
// 序列）再建词表，否则 "eﬀects" 会被切成 "e"+"ects" 毒化词表，拼写校准
// 对 ff/fi 类损伤整体失效。
//
// 公式 $…$、代码块、行内代码、URL 与内联 HTML 标签在词级修复阶段受冻结保护，不做改写
// （HTML 表格与残余 <eq> 会先无损转换为 Markdown 结构后再参与符号校准）。
//
// 规则准入不变量（修改任何规则前必须同时满足，由 invariants_test.go 锁定）：
//  1. 清洁恒等性：输入与原 PDF 文本层完全一致时不得误伤合法跨学科文本；
//  2. 严格幂等性：Calibrate(Calibrate(x)) == Calibrate(x)，不得出现多趟震荡；
//  3. 保护区隔离：围栏代码、行内反引号、URL 与公式在对应阶段逐字节不可变；
//  4. 跨学科安全：保护驼峰/全大写标识符、技术代码与非物理合法数学写法。
package repair

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

// TableRejection 记录因超出安全预算而被截断或拒绝的表格，供导出/管线硬阻断。
type TableRejection struct {
	TableIndex int    `json:"table_index"`
	Limit      string `json:"limit"`
	Reason     string `json:"reason"`
}

// Stats 是一次校准的统计。
type Stats struct {
	Fixed          int              // 编辑距离替换
	Merged         int              // 相邻合并
	Split          int              // 一词拆二
	Ctx            int              // 上下文锚定替换（真词损伤）
	Syms           int              // 符号修复（ket/bra/公式内定界符/引号/箭头/<eq>）
	Tables         int              // HTML 表格转 Markdown 表格
	AlgoBlocks     int              // MinerU 算法/例句 div 块无损解包
	Accents        int              // 分离重音符合成（H¨anggi→Hänggi）
	Ctrl           int              // 控制码还原为希腊字母等（PDF 文本层锚定）
	Display        int              // 伪行间公式 $…$ 升级为 $$…$$
	SupSub         int              // 散文级 HTML 上下标解包（MinerU 误包整句为下标）
	MathFix        int              // 数学区伪影归一（间距宏/排版引号/引用撕裂/伪上标/冗余残片）
	Kept           []string         // 存疑未动的词（去重，供日志）
	Details        []string         // 逐条修改记录（供 calibrate 命令人工抽查，封顶 maxDetails）
	RejectedTables []TableRejection // 超出硬上限被迫截断的表格（禁止作为完整成品交付）
}

// BlockingError 若存在截断/拒绝的表格则返回阻断错误；否则返回 nil。
func (st Stats) BlockingError() error {
	if len(st.RejectedTables) == 0 {
		return nil
	}
	first := st.RejectedTables[0]
	return fmt.Errorf("第 %d 张 HTML 表格超出安全上限（%s），无法完整保留，已拒绝导出：%s", first.TableIndex, first.Limit, first.Reason)
}

const maxDetails = 500

func (st *Stats) detail(msg string) {
	if len(st.Details) < maxDetails {
		st.Details = append(st.Details, msg)
	}
}

// wordRe 只匹配 ASCII 字母串；公式记号、URL、hex 哈希不受影响。
var (
	wordRe     = regexp.MustCompile(`[A-Za-z]{2,}`)
	dispRe     = regexp.MustCompile(`(?s)\$\$.+?\$\$`)
	inlineRe   = regexp.MustCompile(`\$[^$\n]+?\$`)
	tagRe      = regexp.MustCompile(`</?[A-Za-z][^>]*>`)
	litTblRe   = regexp.MustCompile(`<!--\s*lit-table:[^\n]*?-->`)
	tokenSplit = regexp.MustCompile(`[^A-Za-z]+`)
)

// urlRe 匹配 Markdown 链接/图片及裸 URL。链接域名中的短词（如
// example.org.cn 的 "org"）绝不能进入词级修复。
var urlRe = regexp.MustCompile(`!?\[[^\]]*\]\([^)]*\)|https?://[^\s)<>"']+`)

// Options 控制启用哪些校准层，两层独立开关：
// 符号层修 |00⟩、公式定界符/箭头等记号损伤；词级层修拼写与真词损伤
// （over→offer 类）。
type Options struct {
	Spelling bool // 词级：上下文锚定 + 拼写规则（修正/合并/拆分）
	Symbols  bool // 符号：ket/bra、\right.\left.、引号公式、箭头回填
}

// Apply 校准 mdPath 指向的 Markdown 文件（原地写回），origText 为原 PDF
// 文本层内容。返回统计。
func Apply(mdPath, origText string, opt Options) (Stats, error) {
	md, err := os.ReadFile(mdPath)
	if err != nil {
		return Stats{}, fmt.Errorf("读取解析 MD 失败: %w", err)
	}
	res, err2 := Calibrate(string(md), origText, opt)
	if err2 != nil {
		return Stats{}, err2
	}
	if err := res.Stats.BlockingError(); err != nil {
		return res.Stats, err
	}
	if err := os.WriteFile(mdPath, []byte(res.Text), 0o644); err != nil {
		return Stats{}, err
	}
	return res.Stats, nil
}

// Result 是 Markdown 校准的结果（文本 + 统计）。
type Result struct {
	Text  string
	Stats Stats
}

// StripLeadingBOM 仅剥离文档最前导的 UTF-8 BOM，保留正文中的合法 U+FEFF 零宽字符。
const utf8BOM = "\xEF\xBB\xBF"

func StripLeadingBOM(s string) string {
	return strings.TrimPrefix(s, utf8BOM)
}

// NormalizeStructure 仅执行无损结构性还原（HTML 表格→Markdown 管道表、
// 算法/例句 div 块解包、残余 <eq>→$…$、散文级上下标解包），同时保护围栏代码块与行内代码不变。
// 纯结构还原在干净文档上逐字节不变，供扫描件（无文本层）、关闭校准及
// 独立 MD 翻译/导出路径共用，避免 HTML 表格在 goldmark 渲染时静默丢失。
func NormalizeStructure(md string) (string, Stats) {
	var st Stats
	text := normalizeStructureWithStats(md, &st)
	return text, st
}

func normalizeStructureWithStats(md string, st *Stats) string {
	md = StripLeadingBOM(md)
	prot := map[string]string{}
	n := 0
	keep := func(s string) string {
		if strings.ContainsRune(s, 0) {
			return s
		}
		n++
		key := fmt.Sprintf("\x00S%d\x00", n)
		prot[key] = s
		return key
	}
	if !strings.Contains(md, "<") {
		return md
	}
	// 先按完整 Markdown 语法采集跨度并定位真实 HTML 表格及算法块区间；仅在确认存在的容器内
	// 抑制缩进代码块判定，从而在不破坏容器外部缩进代码块（及内部反引号/公式保护）
	// 的前提下完整还原含空行后缩进行的多行 HTML 表格与算法块内公式。
	base := markdownSpansDetail(md, true, nil)
	tableRanges := htmlTableRanges(md, base)
	algoRanges := algoBlockRanges(md, base)
	interiors := append(append([][2]int(nil), tableRanges...), algoRanges...)
	spans := base
	if len(interiors) > 0 {
		spans = markdownSpansDetail(md, true, interiors)
	}
	text := mapMarkdownSpansAt(md, spans, func(start int, raw string, k SpanKind) string {
		if k != ScriptSpan && strings.Contains(raw, "<") {
			return keep(raw)
		}
		if (k == DisplayMath || k == CodeSpan) && strings.ContainsRune(raw, '\n') && posInRanges(start, algoRanges) {
			return keep(raw)
		}
		return raw
	})
	text = tablesToMarkdown(text, st, prot)
	text = eqToMath(text, st)
	text = unwrapAlgoBlocks(text, st, prot)
	text = unwrapProseSupSub(text, st)
	return unfreeze(text, prot)
}

func posInRanges(pos int, ranges [][2]int) bool {
	for _, r := range ranges {
		if pos >= r[0] && pos < r[1] {
			return true
		}
	}
	return false
}

// mapMarkdownSpansAt 与 mapMarkdownSpans 相同，只是把跨度的起始字节偏移也交给 fn。
func mapMarkdownSpansAt(md string, spans []mdSpanDetail, fn func(start int, raw string, k SpanKind) string) string {
	var b strings.Builder
	last := 0
	for _, s := range spans {
		raw := md[s.Start:s.End]
		if v := fn(s.Start, raw, s.Kind); v != raw {
			b.WriteString(md[last:s.Start])
			b.WriteString(v)
			last = s.End
		}
	}
	if last == 0 {
		return md
	}
	b.WriteString(md[last:])
	return b.String()
}

// htmlTableStructTagRe 匹配以表格结构标签开头的文本（已去掉行首引用标记、空白与前导 HTML 注释）。
// 标签名不分大小写，与 tableOpenRe 的找表口径一致。
var htmlTableStructTagRe = regexp.MustCompile(`(?i)^</?(?:table|caption|colgroup|col|thead|tbody|tfoot|tr|td|th)(?:[\s/>]|$)`)

// htmlLeadingCommentRe 匹配行首的一条单行 HTML 注释（“<!-- 说明 --><tr …” 这种写法）。
var htmlLeadingCommentRe = regexp.MustCompile(`^<!--.*?-->`)

func stripQuotePrefixN(line string, maxN int) (depth int, afterQ int, wsTrimmed string) {
	i := 0
	for i < len(line) && (maxN < 0 || depth < maxN) {
		j := i
		for j < len(line) && line[j] == ' ' && j-i < 3 {
			j++
		}
		if j < len(line) && line[j] == '>' {
			depth++
			i = j + 1
			if i < len(line) && (line[i] == ' ' || line[i] == '\t') {
				i++
			}
			continue
		}
		break
	}
	return depth, i, strings.TrimLeft(line[i:], " \t\r")
}

func gapIsBlankAtQuoteDepth(gap string, qDepth int) bool {
	lines := strings.Split(gap, "\n")
	// gap 位于前一行尾（不含换行）与下一行首之间，仅检查中间完整空行或同深度空引用行。
	for idx := 1; idx < len(lines)-1; idx++ {
		ln := strings.TrimSuffix(lines[idx], "\r")
		d, _, trimmed := stripQuotePrefixN(ln, qDepth)
		if trimmed != "" || d != qDepth {
			return false
		}
	}
	return true
}

func indentedBlockEnds(md string, base []mdSpanDetail) []int {
	ends := make([]int, len(base))
	for i := len(base) - 1; i >= 0; i-- {
		if !base[i].indented {
			continue
		}
		ends[i] = base[i].End
		if i+1 < len(base) && base[i+1].indented {
			ls1 := strings.LastIndexByte(md[:base[i].Start], '\n') + 1
			ls2 := strings.LastIndexByte(md[:base[i+1].Start], '\n') + 1
			q1, _, _ := stripQuotePrefixN(md[ls1:base[i].End], -1)
			q2, _, _ := stripQuotePrefixN(md[ls2:base[i+1].End], -1)
			if q1 == q2 && gapIsBlankAtQuoteDepth(md[base[i].End:base[i+1].Start], q1) {
				ends[i] = ends[i+1]
			}
		}
	}
	return ends
}

func firstContinuationAfter(md string, pos, limit, qDepth int) (wsTrimmed string, actualQDepth int, ok bool) {
	cur := pos
	if cur < limit && md[cur] == '\r' {
		cur++
	}
	if cur < limit && md[cur] == '\n' {
		cur++
	}
	for cur < limit {
		nl := strings.IndexByte(md[cur:limit], '\n')
		lineEnd := limit
		if nl >= 0 {
			lineEnd = cur + nl
		}
		ln := strings.TrimSuffix(md[cur:lineEnd], "\r")
		d, _, rest := stripQuotePrefixN(ln, qDepth)
		if rest == "" {
			if qDepth > 0 && d < qDepth {
				return "", 0, false
			}
			cur = lineEnd + 1
			continue
		}
		return rest, d, true
	}
	return "", 0, false
}

func findContainingSpan(base []mdSpanDetail, pos int) int {
	idx := sort.Search(len(base), func(i int) bool { return base[i].End > pos })
	if idx < len(base) && base[idx].Start <= pos && pos < base[idx].End {
		return idx
	}
	return -1
}

func maskSpansForTableScan(work string, spans []mdSpanDetail) string {
	if len(spans) == 0 {
		return work
	}
	buf := []byte(work)
	for _, s := range spans {
		if s.Kind == ScriptSpan {
			continue
		}
		for k := s.Start; k < s.End && k < len(buf); k++ {
			if buf[k] != '\n' && buf[k] != '\r' {
				buf[k] = ' '
			}
		}
	}
	return string(buf)
}

// htmlTableRanges 返回需要在第二遍扫描中豁免“缩进代码块”判定的 HTML 表格字节区间。
// 先在禁用缩进代码块的副本上清理越出原始缩进块边界的孤立反引号/公式定界符，
// 再在屏蔽围栏代码块与行内代码/公式后的文本上定位平衡的 <table>...</table>。
func htmlTableRanges(md string, base []mdSpanDetail) [][2]int {
	if !tableOpenRe.MatchString(md) {
		return nil
	}
	hasIndented := false
	for _, b := range base {
		if b.indented {
			hasIndented = true
			break
		}
	}
	var maskedText string
	var blockEnds []int
	if !hasIndented {
		maskedText = maskSpansForTableScan(md, base)
	} else {
		blockEnds = indentedBlockEnds(md, base)
		work := md
		maxPasses := len(base)*4 + 16
		for pass := 0; pass < maxPasses; pass++ {
			spans := markdownSpansDetail(work, false, nil)
			var buf []byte
			for _, s := range spans {
				if s.Kind == ScriptSpan {
					continue
				}
				bIdx := findContainingSpan(base, s.Start)
				if bIdx < 0 || !base[bIdx].indented || s.End <= blockEnds[bIdx] {
					continue
				}
				if buf == nil {
					buf = []byte(work)
				}
				bEnd := base[bIdx].End
				p := s.Start
				if p < bEnd && p < len(buf) {
					switch buf[p] {
					case '`', '$', '~':
						ch := buf[p]
						for p < bEnd && p < len(buf) && buf[p] == ch {
							buf[p] = ' '
							p++
						}
					case '\\':
						buf[p] = ' '
						if p+1 < bEnd && p+1 < len(buf) {
							buf[p+1] = ' '
						}
					default:
						buf[p] = ' '
					}
				}
			}
			if buf == nil {
				break
			}
			work = string(buf)
		}
		maskedText = maskSpansForTableScan(work, markdownSpansDetail(work, false, nil))
	}

	var ranges [][2]int
	pos := 0
	for pos < len(maskedText) {
		loc := tableOpenRe.FindStringIndex(maskedText[pos:])
		if loc == nil {
			break
		}
		start, openEnd := pos+loc[0], pos+loc[1]
		end := findBalancedHTMLTableEnd(maskedText, start)
		if end < 0 {
			pos = openEnd
			continue
		}
		bIdx := findContainingSpan(base, start)
		if bIdx >= 0 {
			if !base[bIdx].indented {
				pos = openEnd
				continue
			}
			blockEnd := blockEnds[bIdx]
			if end <= blockEnd {
				pos = end
				continue
			}
			lineStart := strings.LastIndexByte(md[:base[bIdx].Start], '\n') + 1
			qDepth, _, _ := stripQuotePrefixN(md[lineStart:base[bIdx].End], -1)
			cont, actualQ, ok := firstContinuationAfter(md, blockEnd, end, qDepth)
			if !ok || actualQ != qDepth {
				pos = openEnd
				continue
			}
			for cloc := htmlLeadingCommentRe.FindStringIndex(cont); cloc != nil; cloc = htmlLeadingCommentRe.FindStringIndex(cont) {
				cont = strings.TrimLeft(cont[cloc[1]:], " \t")
			}
			if !htmlTableStructTagRe.MatchString(cont) {
				pos = openEnd
				continue
			}
			tblLineStart := strings.LastIndexByte(md[:start], '\n') + 1
			ranges = append(ranges, [2]int{tblLineStart, end})
			pos = end
			continue
		}
		if openEnd < end {
			ranges = append(ranges, [2]int{openEnd, end})
		}
		pos = end
	}
	return ranges
}

// Calibrate 完整校准，按 opt 分层门控：结构还原 → 重音符合成 → 符号修复 →
// 伪行间公式升级 → 上下文锚定 → 拼写规则。origText 为原 PDF 文本层（内部先
// 归一，重复归一幂等）。结构还原不受开关门控：它是无损还原，且是后续
// 修复的前提（HTML 表格里的 <eq> 公式要先落成 $…$ 才有符号修复）。
func Calibrate(md, origText string, opt Options) (Result, error) {
	orig := normalizeOrig(origText)
	vocab := BuildVocab(orig)
	var st Stats
	// 0) 无损结构性还原（HTML 表格 → Markdown 表格；残余 <eq> → $…$；
	//    散文级上下标解包）+ 冻结代码/URL/公式后做分离重音符合成
	text := normalizeStructureWithStats(md, &st)
	// Protect extra delimiters, code and nested inline math from the legacy
	// dollar-only OCR rewrites. Simple dollar math still gets symbol correction.
	var sciProt map[string]string
	var restore func(string) string
	text, sciProt, restore = protectScientificSpansWithMap(text)
	text = composeMarkdownAccents(text, &st)
	// 1) 符号修复（行内公式内容在此阶段单独处理）
	if opt.Symbols {
		text = fixControlChars(text, orig, &st)
		text = normalizeSymbols(text, orig, &st)
	}
	// 数学伪影修复也遵循符号开关；引号仅由上方带原文锚点的规则处理。
	if opt.Symbols {
		text = fixMathArtifacts(text, &st)
	}
	// 1.5) 伪行间公式升级：必须在符号修复之后——升级成的 $$ 块会被
	//      词级冻结且符号规则只处理行内 $…$，若提前升级会令独立成行的
	//      $…$ 内的符号损伤逃过修复。
	if opt.Symbols {
		text = promoteDisplayMath(text, &st)
	}
	// 2) 词级校准（公式/代码/标签冻结）：
	//    红线：收敛循环内部必须保持 anchorRepair -> localContextRepair -> repairProse
	//    固定顺序（先全局/局部真词锚定，再拼写合并/拆分/edit1），不可随意调换；
	//    符号箭头补扫仅在文本确有改动且 Symbols 开启时执行，保证单次调用即收敛幂等。
	if !opt.Spelling {
		return Result{Text: restore(text), Stats: st}, nil
	}
	origPairs := buildOrigPairs(orig)
	frozen, protect := freeze(text, true)
	// 将外层科学公式占位符映射（⟦:N⟧ → raw）透传一份到上下文检查表，
	// 使 adjacentFormulaHasLetters 对 \(...\) / \[...\] 同样生效，同时不污染 unfreeze。
	ctxProtect := protect
	if len(sciProt) > 0 {
		ctxProtect = make(map[string]string, len(protect)+len(sciProt))
		for k, v := range protect {
			ctxProtect[k] = v
		}
		for k, v := range sciProt {
			ctxProtect[k] = v
		}
	}
	for pass := 0; pass < 3; pass++ {
		before := frozen
		var suspect map[int]bool
		frozen, suspect = anchorRepair(frozen, orig, vocab, ctxProtect, &st)
		frozen = localContextRepair(frozen, orig, vocab, ctxProtect, &st, suspect)
		frozen = repairProse(frozen, vocab, origPairs, &st)
		if frozen == before {
			break
		}
	}
	st.Kept = dedupStrings(st.Kept)
	repaired := unfreeze(frozen, protect)
	if opt.Symbols && repaired != text {
		repaired = fixArrowsInMarkdown(repaired, orig, &st)
	}
	return Result{Text: restore(repaired), Stats: st}, nil
}

// Markdown 仅拼写校准（合并/拆分/编辑距离三规则），供测试直接验证词级
// 规则；生产路径走 Calibrate（符号 + 上下文锚定 + 拼写的完整组合）。
func Markdown(md string, vocab map[string]struct{}) (Result, error) {
	var st Stats
	frozen, protect := freeze(md, true)
	frozen = repairProse(frozen, vocab, nil, &st)
	st.Kept = dedupStrings(st.Kept)
	text := unfreeze(frozen, protect)
	return Result{Text: text, Stats: st}, nil
}

// buildOrigPairs 从归一化后的原文文本层提取相邻英文词二元组集合（小写、NUL 分隔），
// 供 repairProse 对末尾单大写变量粘连拆分提供原文锚定依据。
func buildOrigPairs(orig string) map[string]bool {
	toks := alignTokens(orig)
	if len(toks) < 2 {
		return nil
	}
	pairs := make(map[string]bool, len(toks)-1)
	for i := 0; i+1 < len(toks); i++ {
		pairs[toks[i]+"\x00"+toks[i+1]] = true
	}
	return pairs
}

// dedupStrings 对字符串切片按首次出现顺序去重。
func dedupStrings(xs []string) []string {
	if len(xs) < 2 {
		return xs
	}
	seen := make(map[string]struct{}, len(xs))
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if _, ok := seen[x]; ok {
			continue
		}
		seen[x] = struct{}{}
		out = append(out, x)
	}
	return out
}

// freeze 把需保护的区段替换为 \x00N\x00 占位符。
// 红线 1：键必须为纯数字，避免被分词正则 [A-Za-z]+ 捕获（字母前缀键曾会污染对齐）。
// 红线 2：冻结顺序严格固定为「代码与引用跨度（protectCode）→ URL → 公式（mapMarkdownSpans）→ 标签 → 表格元数据注释」，
// 若 URL 晚于公式类处理，链接内域名短词或参数会被当作词级/公式文本改写。
// freezeInline 为 false 时保留简单行内公式（符号修复需要改写其内部内容）。
func freeze(md string, freezeInline bool) (string, map[string]string) {
	protect := map[string]string{}
	n := 0
	keep := func(s string) string {
		// 已含占位符的匹配（如 $$…$$ 夹住了代码围栏）不再冻结：
		// 嵌套冻结曾让恢复顺序错乱、占位符以字面量泄漏进正文
		if strings.ContainsRune(s, 0) {
			return s
		}
		n++
		key := fmt.Sprintf("\x00%d\x00", n)
		protect[key] = s
		return key
	}
	text := protectCode(md, keep)
	text = urlRe.ReplaceAllStringFunc(text, keep)
	text = mapMarkdownSpans(text, func(raw string, k SpanKind) string {
		if k == DisplayMath || k == InlineMath && (freezeInline || !simpleDollarMath(raw, k)) {
			return keep(raw)
		}
		return raw
	})
	text = tagRe.ReplaceAllStringFunc(text, keep)
	text = litTblRe.ReplaceAllStringFunc(text, keep)
	return text, protect
}

var simpleSlot = regexp.MustCompile(`\x00[A-Z]?[0-9]+\x00`)

// unfreeze 恢复占位符：常见非嵌套纯数字键走单趟正则快路径，
// 含嵌套键或带字母前缀键时按键号从大到小（外层优先）恢复，避免 map 随机遍历残留占位符。
func unfreeze(text string, protect map[string]string) string {
	if len(protect) == 0 || !strings.ContainsRune(text, 0) {
		return text
	}
	// Simple, non-nested slots are by far the common case in textbooks.
	simple := true
	for k, v := range protect {
		if strings.ContainsRune(v, 0) || simpleSlot.FindString(k) != k {
			simple = false
			break
		}
	}
	if simple {
		return simpleSlot.ReplaceAllStringFunc(text, func(k string) string {
			if v, ok := protect[k]; ok {
				return v
			}
			return k
		})
	}
	keys := make([]string, 0, len(protect))
	for k := range protect {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool {
		return numOfKey(keys[a]) > numOfKey(keys[b])
	})
	for _, k := range keys {
		text = strings.ReplaceAll(text, k, protect[k])
	}
	return text
}

func numOfKey(k string) int {
	n := 0
	for _, c := range k {
		if c >= '0' && c <= '9' {
			n = n*10 + int(c-'0')
		}
	}
	return n
}
