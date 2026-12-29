// engine.go — 翻译主循环：切段 → 参考文献甄别 → 并发翻译（质量重试）
// → 收尾补翻 → 组装写盘。旧入口保留，管线通过 context 传递取消。
//
// 事件契约（前端依赖）：
//
//	{"event": "progress", "done": 12, "total": 34, "failed": 1,
//	 "done_idx": [0,1,2], "failed_idx": [5], "sweep": false}
//
// done 发「成功数」而非「已处理数」：与最终响应 done=total-failed 同口径。
package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"literature-translation/internal/repair"
)

// Event 翻译进度事件，由引擎直接发送。
type Event struct {
	Done      int   `json:"done"`
	Total     int   `json:"total"`
	Failed    int   `json:"failed"`
	DoneIdx   []int `json:"done_idx"`
	FailedIdx []int `json:"failed_idx"`
	Sweep     bool  `json:"sweep"`
}

// 质量重试与收尾补翻参数。
const (
	qualityAttempts = 4 // 1 次初译 + 3 次质量重试
	sweepAttempts   = 2 // 收尾补翻时每段的重试次数
	sweepPause      = 2 // 补翻前的错峰秒数
)

// SegmentFailure 最终翻译失败的段落。
type SegmentFailure struct {
	I       int    `json:"i"`
	Reasons string `json:"reasons"`
}

// LLMOptions LLM 连接参数。
type LLMOptions struct {
	BaseURL     string
	APIKey      string
	Model       string
	Concurrency int
}

// TranslateOptions 一次翻译任务的全部输入。MDText 与 MDPath 二选一。
type TranslateOptions struct {
	MDText          string
	MDPath          string
	OutPath         string
	ProgressPath    string // 空 = OutPath + ".progress.jsonl"
	Glossary        [][]string
	SystemRules     string
	UserRules       string
	Bilingual       bool
	SkipReferences  bool
	LLM             LLMOptions
	OnEvent         func(Event)                   // 进度事件回调（可为 nil）
	CheckpointError func(error)                   // 本轮断点首次未能写盘（可为 nil）
	Logf            func(format string, a ...any) // 诊断日志回调（对齐引擎 stderr，可为 nil）
}

// TranslateResult 是翻译调用的结果结构。
type TranslateResult struct {
	Total          int              `json:"total"`
	Done           int              `json:"done"`
	Failed         []SegmentFailure `json:"failed"`
	KeptReferences int              `json:"kept_references"`
	Warnings       []string         `json:"warnings"`
	OutPath        string           `json:"out_path"`
}

// 参考文献正则共享片段（供 engine.go 与 validator.go 共用，保持单一事实来源）。
const (
	refPartPat    = `(?:(?:de|del|della|di|du|la|le|van|von|der|den)\s+){0,2}`
	refSurnamePat = `(?:\p{Lu}['’])?\p{Lu}\p{L}*\p{Ll}(?:[-'’]\p{Lu}?\p{L}*\p{Ll})*`
	refYearPat    = `(?:18|19|20)\d{2}[a-z]?`
)

// 参考文献甄别：段首编号 + 序列递增 + 特征三重判定；另支持参考节标题后的引文条目与编号列表。
var (
	citeHeadRe          = regexp.MustCompile(`^\[(\d{1,3})\]\s`)
	authorInitialsRe    = regexp.MustCompile(`\b[A-Z]\. (\s*[A-Z]\. )+`)
	yearRe              = regexp.MustCompile(`\((?:19|20)\d{2}[a-z]?\)`)
	refSectionHeadingRe = regexp.MustCompile(`(?im)^#{1,3}\s*(?:\d+(?:\.\d+)*\.?\s+)?(?:references?|bibliography|works\s+cited|literature\s+cited|notes\s+and\s+references|参考文献)\s*$`)
	refEndHeadingRe     = regexp.MustCompile(`(?im)^#{1,2}\s+(?:appendix|acknowledg|致谢|附录)`)

	// 仅在参考节内部（inRefSection=true）启用，避免影响正文段落判定：
	// 兼容图书/期刊出版年份（(1981)、, 1981、. 2003.、; 2007;、— 1981a.，要求至少一侧带出版标点以避开孤立整数）、
	// Harvard 无点缩写年份（Surname, R 1977 / Surname, S S 1992）、单/双首字母作者、温哥华无点缩写（要求首字母大写+小写姓氏及引文边界）、
	// 全名作者（2 位及 3+ 位逗号列表）、续引破折号（— 1981a. / — forthcoming.）与文献库标识（arXiv/DOI/PMID）。
	refSectionYearRe      = regexp.MustCompile(`(?:\(` + refYearPat + `\)|(?:^|[\s.,;(—–-])` + refYearPat + `(?:\)|[.,;:])|[.,;—–-]\s*` + refYearPat + `(?:\)|[.,;:]|\s|$))`)
	harvardAuthorYearRe   = regexp.MustCompile(`\b` + refSurnamePat + `,\s+[A-Z](?:\s+[A-Z]){0,2}\s+` + refYearPat + `\b`)
	refContinuationDashRe = regexp.MustCompile(`^(?:—|–|-{2,3})\s*(?:` + refYearPat + `|forthcoming)\.`)
	refSectionAuthorRe    = regexp.MustCompile(`(?:(?:^|[\s,(;])[A-Z](?:\.?-[A-Z])?\.\s+` + refPartPat + refSurnamePat + `|\b` + refSurnamePat + `,\s+(?:[A-Z]\.|[A-Z](?:\s+[A-Z]){0,2}\s+` + refYearPat + `\b|\p{Lu}\p{Ll}+(?:[.,]|\s+(?:[A-Z]\.|and|&|\(` + refYearPat + `\))))|\b` + refSurnamePat + `\s+[A-Z]{1,3}(?:\.|,\s*(?:\p{Lu}|(?:de|del|della|di|du|la|le|van|von|der|den)\s+\p{Lu}|et\s+al\b))|\b\p{Lu}\p{Ll}+\s+` + refSurnamePat + `(?:,\s+\p{Lu}\p{Ll}+\s+` + refSurnamePat + `)*(?:,?\s+(?:and|&)\s+\p{Lu}\p{Ll}+\s+` + refSurnamePat + `)(?:\.|\s*\(` + refYearPat + `\)|,\s*` + refYearPat + `)|^(?:—|–|-{2,3})\s*(?:` + refYearPat + `|forthcoming)\.)`)
	refSectionIdRe        = regexp.MustCompile(`(?i)\b(?:arXiv:\d{4}\.\d+|10\.\d{4,9}/\S+|https?://doi\.org/\S+|PMID:\s*\d+)`)
)

// hasBlockProtectedSpan 判断块内是否含整块保护区段（围栏/缩进代码块、行间公式、HTML 表格或图片），
// 含保护区块的段不应被参考文献甄别器跳过；普通行内反引号代码片段不阻止参考文献识别。
func hasBlockProtectedSpan(chunk string) bool {
	for _, r := range regions(chunk) {
		seg := chunk[r.start:r.end]
		switch {
		case r.priority == 0:
			// repair.CodeSpan 同时涵盖围栏代码块、缩进代码块与行内反引号；
			// 仅将围栏代码块与多行/行首缩进代码块视为整块保护，放行行内反引号。
			if strings.HasPrefix(seg, "```") || strings.HasPrefix(seg, "~~~") || strings.Contains(seg, "\n") {
				return true
			}
			if (r.start == 0 || chunk[r.start-1] == '\n') && (strings.HasPrefix(seg, "    ") || strings.HasPrefix(seg, "\t")) {
				return true
			}
		case r.priority < 5:
			return true
		case r.priority == 5 && strings.HasPrefix(seg, "!["):
			return true
		}
	}
	return false
}

// BuildCacheKey 任务指纹：规则/术语/开关/模型任一变化即弃用旧进度。
// 与历史版本哈希算法逐字节一致（键序 bilingual/model/skip_refs/system），
// 旧归档进度文件的指纹因此继续可用。
func BuildCacheKey(system string, bilingual, skipRefs bool, model string) string {
	return ChunkHash(`{"bilingual": ` + jsonBool(bilingual) +
		`, "model": ` + jsonString(model) +
		`, "skip_refs": ` + jsonBool(skipRefs) +
		`, "system": ` + jsonString(system) + `}`)
}

// jsonBool 布尔值的 JSON 字面量。
func jsonBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// SelfCheck 引擎自检（预检用）：核心纯函数冒烟，不发起任何网络调用。
func SelfCheck() error {
	if got := len(Split("# a\n\ntext", DefaultMaxChars)); got != 1 {
		return fmt.Errorf("segmenter 异常: %d 段", got)
	}
	if BuildSystem(nil, "", "") == "" || ChunkHash("selfcheck") == "" {
		return fmt.Errorf("prompt/checkpoints 异常")
	}
	return nil
}

// refDetector 参考文献甄别器：
//  1. [N] 编号文献：段首 [N] + 编号单调递增（多条目块取最大编号）+ 特征 + 块保护；
//  2. 参考节条目：位于 References/Bibliography 等标题下的作者-年份制、单首字母/图书出版年份、
//     arXiv/DOI、[N]/[N.M]/1. 编号列表以及逐行符合特征的超长多行编号文献块。
//
// 不变量：进入参考节时记录 refHeadingLevel 并重置编号游标，后续遇到任意同级或更高级别的
// 非参考节标题（或任意级附录/致谢标题）必须立刻退出参考节，防多章文档误判后续正文。
type refDetector struct {
	enabled         bool
	last            int
	started         bool
	inRefSection    bool
	refHeadingLevel int
}

func newRefDetector(enabled bool) *refDetector { return &refDetector{enabled: enabled} }

// atxHeadingLevel 返回 ATX 标题的层级（1..6）；非 ATX 标题行返回 0。
func atxHeadingLevel(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n >= 1 && n <= 6 && n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		return n
	}
	return 0
}

func (d *refDetector) detect(chunk string) bool {
	if !d.enabled {
		return false
	}
	trimmed := strings.TrimLeftFunc(chunk, unicode.IsSpace)
	refBody := trimmed
	if lvl := atxHeadingLevel(trimmed); lvl > 0 {
		firstLine := trimmed
		if nl := strings.IndexByte(firstLine, '\n'); nl >= 0 {
			firstLine = firstLine[:nl]
		}
		switch {
		case refSectionHeadingRe.MatchString(firstLine):
			d.inRefSection = true
			d.refHeadingLevel = lvl
			// 新参考节重置编号状态机，防止多章图书下一章重新从 [1] 编号时断链
			d.started = false
			d.last = 0
		case refEndHeadingRe.MatchString(firstLine), d.inRefSection && lvl <= d.refHeadingLevel:
			d.inRefSection = false
			d.refHeadingLevel = 0
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, firstLine))
		if rest == "" {
			return false
		}
		refBody = rest
	}
	if hasBlockProtectedSpan(chunk) {
		return false
	}
	if m := citeHeadRe.FindStringSubmatch(trimmed); m != nil {
		n, _ := strconv.Atoi(m[1])
		seqOK := !d.started || (d.last < n && n <= d.last+refMaxGap)
		if seqOK && runeLen(chunk) <= refMaxRunes && (authorInitialsRe.MatchString(chunk) || yearRe.MatchString(chunk)) {
			maxN := n
			for _, sm := range refLineRe.FindAllStringSubmatch(chunk, -1) {
				if k, err := strconv.Atoi(sm[1]); err == nil && k > maxN {
					maxN = k
				}
			}
			d.started = true
			d.last = maxN
			return true
		}
		// 仅节外在此直接拒绝；处于参考节内部时继续回落到 looksLikeRefSectionBody 核验
		if !d.inRefSection {
			return false
		}
	}
	if d.inRefSection && !strings.HasPrefix(refBody, "#") {
		return looksLikeRefSectionBody(refBody)
	}
	return false
}

// hasRefSectionFeature 判断参考节内的单条或单段是否含常见引文特征。
func hasRefSectionFeature(s string) bool {
	return authorInitialsRe.MatchString(s) ||
		refSectionYearRe.MatchString(s) || refSectionAuthorRe.MatchString(s) ||
		refSectionIdRe.MatchString(s)
}

// looksLikeRefSectionBody 判定处于参考节标题下的段集合是否全部为文献条目：
// 支持 APA/作者-年份制、单首字母作者、出版年份、(章.条) 与 1. 编号列表，
// 并支持由单个超长多行编号列表构成但逐行符合特征的文献块。
func looksLikeRefSectionBody(text string) bool {
	paras := blockSplitRe.Split(strings.TrimSpace(text), -1)
	total, matched := 0, 0
	for _, p := range paras {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		total++
		if runeLen(p) > refMaxRunes {
			lines := splitLines(p)
			if len(lines) <= 1 {
				return false
			}
			lineTotal, lineMatched := 0, 0
			for _, ln := range lines {
				ln = strings.TrimSpace(ln)
				if ln == "" {
					continue
				}
				if runeLen(ln) > refMaxRunes {
					return false
				}
				lineTotal++
				if hasRefSectionFeature(ln) {
					lineMatched++
				}
			}
			if lineTotal == 0 {
				return false
			}
			lineOK := lineMatched == lineTotal || (lineTotal >= 3 && lineMatched*5 >= lineTotal*4)
			if !lineOK {
				return false
			}
			matched++
			continue
		}
		if hasRefSectionFeature(p) {
			matched++
		}
	}
	if total == 0 {
		return false
	}
	if total >= 3 {
		// 参考节内多段文献块允许少量 OCR 跨页断行续段（≥80% 段落命中特征即视为文献块）
		return matched*5 >= total*4
	}
	return matched == total
}

// TranslateContext 执行完整翻译并写出译文 MD；ctx 取消会中止全部阶段。
func TranslateContext(ctx context.Context, opts TranslateOptions) (*TranslateResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text := opts.MDText
	if text == "" && opts.MDPath != "" {
		data, err := os.ReadFile(opts.MDPath)
		if err != nil {
			return nil, err
		}
		text = string(data)
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("payload 需要 md_text 或 md_path")
	}
	text = repair.StripLeadingBOM(text)

	logf := func(format string, a ...any) {
		if opts.Logf != nil {
			opts.Logf(format, a...)
		}
	}
	emit := func(ev Event) {
		if opts.OnEvent != nil {
			opts.OnEvent(ev)
		}
	}

	// 文献归位：MinerU 阅读序可能把分跨栏底的 [N] 条目插在正文中间，
	// 翻译前聚拢到文末（refrelocate.go），保证逐条命中"保留原文"判定。
	if relocated, moved := RelocateReferences(text); moved > 0 {
		text = relocated
		logf("文献归位：%d 条参考文献移位至文末", moved)
	}

	chunks := Split(text, DefaultMaxChars)
	total := len(chunks)
	logf("切段完成：%d 段", total)

	// 参考文献甄别：线程池前按序单线程判定（内部有编号状态）
	detector := newRefDetector(opts.SkipReferences)
	refFlags := make([]bool, total)
	nRefs := 0
	for i, c := range chunks {
		refFlags[i] = detector.detect(c)
		if refFlags[i] {
			nRefs++
		}
	}
	if nRefs > 0 {
		logf("识别参考文献条目 %d 段，按原文保留不翻译", nRefs)
	}

	system := BuildSystem(opts.Glossary, opts.SystemRules, opts.UserRules)
	cacheKey := BuildCacheKey(system, opts.Bilingual, opts.SkipReferences, opts.LLM.Model)
	progressPath := opts.ProgressPath
	if progressPath == "" {
		progressPath = opts.OutPath + ".progress.jsonl"
	}
	progress, err := NewProgress(progressPath, cacheKey)
	if err != nil {
		return nil, err
	}
	reused := 0
	reusable := make([]bool, total)
	for i := 0; i < total; i++ {
		if progress.Reusable(i, chunks[i]) {
			prev, _ := progress.Done(i)
			if !validRestoredTable(chunks[i], prev) {
				logf("第 %d 段断点表格校验失败，将重新翻译", i+1)
				continue
			}
			reusable[i] = true
			reused++
		}
	}
	if reused > 0 {
		logf("断点续跑：复用已完成的 %d 段（源段哈希匹配）", reused)
	}

	var checkpointWarning sync.Once
	reportCheckpoint := func(err error) {
		if err != nil {
			checkpointWarning.Do(func() {
				logf("断点写入失败，本轮后续断点不再保存: %v", err)
				if opts.CheckpointError != nil {
					opts.CheckpointError(err)
				}
			})
		}
	}

	client := NewLLMClient(opts.LLM.BaseURL, opts.LLM.APIKey, opts.LLM.Model, 180.0, 4)
	defer client.Close()
	concurrency := opts.LLM.Concurrency
	if concurrency < 1 {
		concurrency = 1
	}
	if concurrency > 8 {
		concurrency = 8
	}

	var (
		mu      sync.Mutex
		results = make(map[int]string)
		okSet   = make(map[int]bool)
		failed  []SegmentFailure
	)

	emitProgress := func(sweep bool) {
		mu.Lock()
		badSet := make(map[int]bool, len(failed))
		for _, f := range failed {
			badSet[f.I] = true
		}
		// 非 nil 空切片：事件契约要求空列表为 []，JSON 序列化不得出现 null
		doneIdx := make([]int, 0, len(okSet))
		failedIdx := make([]int, 0, len(badSet))
		for i := range okSet {
			if !badSet[i] {
				doneIdx = append(doneIdx, i)
			}
		}
		for i := range badSet {
			failedIdx = append(failedIdx, i)
		}
		sort.Ints(doneIdx)
		sort.Ints(failedIdx)
		ev := Event{
			Done: len(doneIdx), Total: total, Failed: len(failedIdx),
			DoneIdx: doneIdx, FailedIdx: failedIdx, Sweep: sweep,
		}
		mu.Unlock()
		emit(ev)
	}

	appendFailed := func(i int, reasons string) {
		mu.Lock()
		failed = append(failed, SegmentFailure{I: i, Reasons: reasons})
		mu.Unlock()
	}

	// attemptSegment 单段翻译 attempts 次（重试附上次的译文与纠错提示），
	// 仍不过则登记失败。重试请求带上上次的 assistant 译文：请求本是无状态
	// 的，不带的话纠错提示指向的「上一次输出」模型根本看不到，等于盲重试。
	attemptSegment := func(i int, frozen Frozen, attempts int) (string, bool) {
		userMsg := BuildUser(frozen.Text)
		var history []ChatMessage
		lastReasons := []string{}
		for attempt := 1; attempt <= attempts; attempt++ {
			if ctx.Err() != nil {
				return "", false
			}
			// 首译取 0.1 求稳；校验重试略升至 0.2，帮助模型跳出确定性重复错误
			temp := 0.1
			if attempt > 1 {
				temp = 0.2
			}
			resp, err := client.CompleteContext(ctx, system, userMsg, temp, history)
			if err != nil {
				// LLMError：网络层已重试仍失败或确定性失败（4xx 等）
				logf("第 %d 段调用失败：%v", i+1, err)
				lastReasons = []string{err.Error()}
				break
			}
			reasons := Validate(frozen.Text, resp)
			if len(reasons) == 0 && strings.Contains(chunks[i], "|") && !validRestoredTable(chunks[i], Unfreeze(resp, frozen.Mapping)) {
				reasons = append(reasons, "表格结构被改动：请保留各单元格原始数据、所有标记及其位置")
			}
			if len(reasons) == 0 {
				if attempt > 1 {
					logf("第 %d 段第 %d 次尝试通过", i+1, attempt)
				}
				return resp, true
			}
			lastReasons = reasons
			logf("第 %d 段校验未过（第 %d 次）：%s", i+1, attempt, strings.Join(reasons, "；"))
			history = []ChatMessage{
				{Role: "assistant", Content: resp},
				{Role: "user", Content: BuildCorrection(reasons)},
			}
		}
		if ctx.Err() != nil {
			return "", false
		}
		reason := strings.Join(lastReasons, "；")
		reportCheckpoint(progress.RecordFailed(i, reason))
		appendFailed(i, reason)
		return "", false
	}

	translateOne := func(i int) {
		if ctx.Err() != nil {
			return
		}
		defer func() {
			// 兜底（翻译/回填/断点落盘的意外 panic）：登记该段失败并保留
			// 原文，不让一个畸形响应或磁盘错误杀掉整轮 run。
			if r := recover(); r != nil {
				logf("第 %d 段内部错误：%v\n%s", i+1, r, debug.Stack())
				mu.Lock()
				failed = append(failed, SegmentFailure{I: i, Reasons: fmt.Sprintf("内部错误: %v", r)})
				results[i] = chunks[i]
				mu.Unlock()
			}
		}()

		chunk := chunks[i]
		if refFlags[i] {
			mu.Lock()
			results[i] = chunk // 文献条目：原文保留，不计费不进校验
			okSet[i] = true
			mu.Unlock()
			return
		}
		if reusable[i] {
			zh, _ := progress.Done(i)
			mu.Lock()
			results[i] = zh
			okSet[i] = true
			mu.Unlock()
			return
		}
		frozen := freezeForTranslation(chunk)
		zh, ok := attemptSegment(i, frozen, qualityAttempts)
		if !ok {
			// 最终失败：保留原文占位，标记转人工
			mu.Lock()
			results[i] = chunk
			mu.Unlock()
			return
		}
		if ctx.Err() != nil {
			return
		}
		reportCheckpoint(acceptSegment(i, frozen, zh, chunks, progress, &mu, results, okSet))
	}

	// 有序工作池：索引经 FIFO channel 派发（并发=1 时严格按段序执行，保持事件顺序一致）。
	doneCh := make(chan int, total)
	idxCh := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idxCh {
				if ctx.Err() != nil {
					return
				}
				translateOne(i)
				doneCh <- i
			}
		}()
	}
	// 派发与收割并行：收割 goroutine 按 doneCh FIFO 逐个发进度事件
	//（每完成一段就发送一次事件；附带索引会
	// 阻塞在 worker 空闲上，若先派发完再收割，事件全变终态）。
	emitDone := make(chan struct{})
	go func() {
		defer close(emitDone)
		for range doneCh {
			if ctx.Err() == nil {
				emitProgress(false)
			}
		}
	}()
dispatch:
	for i := 0; i < total; i++ {
		select {
		case <-ctx.Done():
			break dispatch
		case idxCh <- i:
		}
	}
	close(idxCh)
	wg.Wait()
	close(doneCh)
	<-emitDone
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 收尾补翻：全池跑完后对失败段集中再捞一轮——此时并发已归零，上游
	// 限流/瞬时故障大多已恢复；成功段已在断点里，不受影响。
	if len(failed) > 0 {
		logf("收尾补翻：%d 段未过，%d 秒后集中重试", len(failed), sweepPause)
		if err := waitContext(ctx, sweepPause*time.Second); err != nil {
			return nil, err
		}
		mu.Lock()
		retryIdx := make([]int, 0, len(failed))
		for _, f := range failed {
			retryIdx = append(retryIdx, f.I)
		}
		mu.Unlock()
		// 先发事件再清空：事件如实带上待补翻段（failed 计数与编号），
		// 不闪「失败 0」的假事件
		emitProgress(true)
		mu.Lock()
		failed = nil // attemptSegment 对仍失败的段会重新登记，避免重复条目
		mu.Unlock()
		for _, i := range retryIdx {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			frozen := freezeForTranslation(chunks[i])
			zh, ok := attemptSegment(i, frozen, sweepAttempts)
			if !ok {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			reportCheckpoint(acceptSegment(i, frozen, zh, chunks, progress, &mu, results, okSet))
			logf("收尾补翻：第 %d 段已救回", i+1)
			emitProgress(true)
		}
		mu.Lock()
		nFail := len(failed)
		mu.Unlock()
		if nFail > 0 {
			logf("收尾补翻后仍有 %d 段失败，保留英文原文待人工处理", nFail)
		} else {
			logf("收尾补翻：失败段全部救回")
		}
		emitProgress(true)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if total > nRefs && len(okSet) == nRefs {
		var first *SegmentFailure
		for i := range failed {
			if first == nil || failed[i].I < first.I {
				first = &failed[i]
			}
		}
		if first != nil && first.Reasons != "" {
			return nil, fmt.Errorf("所有应翻正文均未翻译成功（第 %d 段：%s），未生成新译文", first.I+1, first.Reasons)
		}
		return nil, fmt.Errorf("所有应翻正文均未翻译成功，未生成新译文")
	}

	// 组装：完成段用译文，失败段保留英文原文，分片超长表在此无损合并
	transSlice := make([]string, total)
	okSlice := make([]bool, total)
	mu.Lock()
	for i := 0; i < total; i++ {
		transSlice[i] = results[i]
		okSlice[i] = okSet[i]
	}
	mu.Unlock()
	finalMD := assembleTranslatedChunks(chunks, transSlice, refFlags, okSlice, opts.Bilingual) + "\n"

	if dir := filepath.Dir(absPath(opts.OutPath)); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.WriteFile(opts.OutPath, []byte(finalMD), 0o644); err != nil {
		return nil, err
	}

	warnings := ValidateFinal(finalMD)
	if len(warnings) > 0 {
		logf("成品校验警告：%s", strings.Join(warnings, "；"))
	}

	mu.Lock()
	defer mu.Unlock()
	// Failed/Warnings 保证非 nil：结果契约要求列表，JSON 不得出现 null
	failedOut := make([]SegmentFailure, 0, len(failed))
	failedOut = append(failedOut, failed...)
	if warnings == nil {
		warnings = []string{}
	}
	return &TranslateResult{
		Total:          total,
		Done:           total - len(failed),
		Failed:         failedOut,
		KeptReferences: nRefs,
		Warnings:       warnings,
		OutPath:        opts.OutPath,
	}, nil
}

// acceptSegment 回填占位符、落断点、登记成功。
func acceptSegment(i int, frozen Frozen, zhRaw string, chunks []string, progress *Progress,
	mu *sync.Mutex, results map[int]string, okSet map[int]bool) error {
	zh := Unfreeze(zhRaw, frozen.Mapping)
	err := progress.Record(i, chunks[i], zh)
	mu.Lock()
	results[i] = zh
	okSet[i] = true
	mu.Unlock()
	return err
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}
