package render

import (
	"context"
	"fmt"
	"io"
	"strings"
	"unicode"

	"literature-translation/internal/markdownmeta"

	xhtml "golang.org/x/net/html"
)

// Limits apply to the unexpanded HTML body, not UTF-8 Markdown byte offsets.
// Parse the entire Markdown first: reference-style images, heading IDs and math
// placeholders must retain their document-wide meaning across chunk boundaries.
type PrintLimits struct{ TargetBytes, MaxBlockBytes, MaxParts int }

func DefaultPrintLimits() PrintLimits { return PrintLimits{128 << 10, 256 << 10, 64} }

type PrintPart struct {
	HTML                        string
	BodyBytes, Formulas, Images int
	Oversize                    bool
}
type PrintPlan struct {
	Parts    []PrintPart
	Stats    BuildStats
	Warnings []string
}
type printBlock struct{ raw, kind string }

func BuildPrintPlan(ctx context.Context, md string, opt Options, limits PrintLimits) (PrintPlan, error) {
	var plan PrintPlan
	if limits.TargetBytes <= 0 || limits.MaxBlockBytes < limits.TargetBytes || limits.MaxParts < 1 {
		return plan, fmt.Errorf("无效安全分段限制")
	}
	if err := ctx.Err(); err != nil {
		return plan, err
	}
	full, stats := BuildWithStats(md, opt)
	plan.Stats = stats
	plan.Warnings = append(plan.Warnings, stats.FigureWarnings...)
	plan.Warnings = append(plan.Warnings, stats.Scientific.Warnings()...)
	for _, w := range stats.TableAudit.AllWarnings() {
		if stats.TableAudit.Incomplete {
			return plan, fmt.Errorf("%s", stats.TableAudit.Warning())
		}
		plan.Warnings = append(plan.Warnings, w)
	}
	const opening = "<article class=\"content\">\n"
	start := strings.Index(full, opening)
	end := strings.LastIndex(full, "\n</article>")
	if start < 0 || end < start {
		return plan, fmt.Errorf("未找到排版正文边界")
	}
	start += len(opening)
	prefix, body, suffix := full[:start], full[start:end], full[end:]
	blocks, err := printBlocks(ctx, body)
	if err != nil {
		return plan, err
	}
	// 新生成的双语稿以显式范围保护多块译文。无标记旧稿只做有界识别，
	// 不能从文首无限积累；无法确认的长配对会提示兼容边界。
	var groups []string
	pairEnd := make(map[int]int)
	explicitStart, legacyStart := -1, 0
	legacyUsed := false
	for i, b := range blocks {
		switch b.kind {
		case "bilingual-start":
			if explicitStart >= 0 {
				return plan, fmt.Errorf("双语范围标记嵌套，拒绝切段")
			}
			explicitStart = i
		case "bilingual-end":
			if explicitStart < 0 {
				return plan, fmt.Errorf("双语范围缺少开始标记，拒绝切段")
			}
			pairEnd[explicitStart] = i
			explicitStart, legacyStart = -1, i+1
		default:
			if explicitStart >= 0 {
				continue
			}
			if isHeading(b.kind) {
				legacyStart = i + 1
			} else if b.kind == "blockquote" {
				if isOriginalQuote(b.raw) {
					start, bytes, chinese := i, len(b.raw), false
					// 旧稿最多回看16个顶层块；超长待定区间不组合为一个大块。
					for j := i - 1; j >= legacyStart && i-j <= 16; j-- {
						if bytes+len(blocks[j].raw) > limits.MaxBlockBytes {
							break
						}
						bytes += len(blocks[j].raw)
						start = j
						chinese = chinese || containsChinese(visibleText(blocks[j].raw))
					}
					if start < i && chinese {
						pairEnd[start] = i
						legacyUsed = true
					}
				}
				legacyStart = i + 1
			}
		}
	}
	if explicitStart >= 0 {
		return plan, fmt.Errorf("双语范围缺少结束标记，拒绝切段")
	}
	if legacyUsed {
		plan.Warnings = append(plan.Warnings, "无显式范围标记的旧双语稿采用有界识别；超出16个内容块的配对需检查分段边界")
	}
	// 1. 先以完整语义单元闭合 [图组/子标 + 显式图注] 与 [显式表注 + 表格]（不跨越双语对边界），
	//    超过单段上限时按安全块边界拆段并告警；再挂载前置标题。
	unitEnd, unitWarnings := buildKeepUnits(blocks, pairEnd, limits.MaxBlockBytes)
	plan.Warnings = append(plan.Warnings, unitWarnings...)
	plan.Stats.FigureWarnings = append(plan.Stats.FigureWarnings, unitWarnings...)

	for i := len(blocks) - 2; i >= 0; i-- {
		if !isHeading(blocks[i].kind) {
			continue
		}
		if end, ok := pairEnd[i+1]; ok {
			if sumBlockBytes(blocks, i, end) <= limits.MaxBlockBytes {
				pairEnd[i] = end
				delete(pairEnd, i+1)
			}
			continue
		}
		if end, ok := unitEnd[i+1]; ok {
			if sumBlockBytes(blocks, i, end) <= limits.MaxBlockBytes {
				unitEnd[i] = end
				delete(unitEnd, i+1)
			}
			continue
		}
		if !blockInRanges(i+1, pairEnd) && !blockInRanges(i+1, unitEnd) {
			if len(blocks[i].raw)+len(blocks[i+1].raw) <= limits.MaxBlockBytes {
				unitEnd[i] = i + 1
			}
		}
	}
	for i := 0; i < len(blocks); i++ {
		raw := blocks[i].raw
		if end, ok := pairEnd[i]; ok {
			raw = joinBlockRange(blocks, i, end)
			i = end
		} else if end, ok := unitEnd[i]; ok {
			raw = joinBlockRange(blocks, i, end)
			i = end
		}
		if len(raw) > limits.MaxBlockBytes {
			return plan, fmt.Errorf("完整内容块过大（%d B，上限%d B）；为保护公式、图片、表格和双语段落，拒绝硬切", len(raw), limits.MaxBlockBytes)
		}
		groups = append(groups, raw)
	}
	var bodies []string
	var current strings.Builder
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return plan, err
		}
		if current.Len() > 0 && current.Len()+len(group) > limits.TargetBytes {
			bodies = append(bodies, current.String())
			current.Reset()
		}
		current.WriteString(group)
	}
	if current.Len() > 0 || len(bodies) == 0 {
		bodies = append(bodies, current.String())
	}
	if len(bodies) > limits.MaxParts {
		return plan, fmt.Errorf("安全分段需要%d段，超过%d段上限；不会丢弃尾部内容", len(bodies), limits.MaxParts)
	}
	if strings.Join(bodies, "") != body {
		return plan, fmt.Errorf("分段内容回拼校验失败")
	}
	// Only the first part gets the document title and TOC. Headings and IDs in
	// the body were already generated once, and remain unchanged.
	headEnd := strings.Index(prefix, "<body>\n")
	if headEnd < 0 {
		return plan, fmt.Errorf("缺少页面主体")
	}
	continuation := prefix[:headEnd+len("<body>\n")] + opening
	for i, b := range bodies {
		p := prefix
		if i > 0 {
			p = continuation
		}
		plan.Parts = append(plan.Parts, PrintPart{HTML: p + b + suffix, BodyBytes: len(b), Formulas: strings.Count(b, `class="ktx"`) + strings.Count(b, `class="ktx-disp"`), Images: strings.Count(b, "<img "), Oversize: len(b) > limits.TargetBytes})
	}
	return plan, nil
}

func isHeading(s string) bool {
	return s == "h1" || s == "h2" || s == "h3" || s == "h4" || s == "h5" || s == "h6"
}
func visibleText(raw string) string {
	z := xhtml.NewTokenizer(strings.NewReader(raw))
	var text strings.Builder
	for {
		t := z.Next()
		if t == xhtml.ErrorToken {
			break
		}
		if t == xhtml.TextToken {
			text.Write(z.Text())
		}
	}
	return strings.TrimSpace(text.String())
}
func containsChinese(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
func isOriginalQuote(raw string) bool {
	text := visibleText(raw)
	return !containsChinese(text) && (text != "" || strings.Contains(raw, `class="ktx`))
}
func isCaption(raw string) bool {
	s := visibleText(raw)
	return IsFigureCaptionText(s) || IsTableCaptionText(s)
}

func sumBlockBytes(blocks []printBlock, start, end int) int {
	total := 0
	for j := start; j <= end && j < len(blocks); j++ {
		total += len(blocks[j].raw)
	}
	return total
}

func joinBlockRange(blocks []printBlock, start, end int) string {
	var b strings.Builder
	for j := start; j <= end && j < len(blocks); j++ {
		b.WriteString(blocks[j].raw)
	}
	return b.String()
}

func blockInRanges(idx int, ranges map[int]int) bool {
	for s, e := range ranges {
		if idx >= s && idx <= e {
			return true
		}
	}
	return false
}

// hasOuterKeepNext 检查块首首个 HTML 元素（跳过 printBlocks 附带的前导空白与 HTML 注释，
// 如 <!-- raw HTML omitted -->）的 class 属性是否包含 lit-keep-next。
func hasOuterKeepNext(raw string) bool {
	z := xhtml.NewTokenizer(strings.NewReader(raw))
	for {
		t := z.Next()
		switch t {
		case xhtml.ErrorToken:
			return false
		case xhtml.CommentToken:
			continue
		case xhtml.TextToken:
			if strings.TrimSpace(string(z.Text())) == "" {
				continue
			}
			return false
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			for {
				k, v, more := z.TagAttr()
				if string(k) == "class" {
					for _, cls := range strings.Fields(string(v)) {
						if cls == "lit-keep-next" {
							return true
						}
					}
				}
				if !more {
					break
				}
			}
			return false
		default:
			return false
		}
	}
}

func buildKeepUnits(blocks []printBlock, pairEnd map[int]int, maxBytes int) (map[int]int, []string) {
	unitEnd := make(map[int]int)
	var warns []string
	for i := 0; i < len(blocks); i++ {
		if end, isPair := pairEnd[i]; isPair {
			i = end
			continue
		}
		startsKeep := hasOuterKeepNext(blocks[i].raw) ||
			(i+1 < len(blocks) && !blockInRanges(i+1, pairEnd) && blocks[i].kind != "pre" && strings.Contains(blocks[i].raw, "<img ") && isCaption(blocks[i+1].raw))
		if !startsKeep {
			continue
		}
		chainEnd := i
		steps := 0
		const maxKeepChainSteps = 64
		for chainEnd+1 < len(blocks) && steps < maxKeepChainSteps {
			if _, nextIsPair := pairEnd[chainEnd+1]; nextIsPair {
				break
			}
			next := blocks[chainEnd+1]
			chainEnd++
			steps++
			if !hasOuterKeepNext(next.raw) {
				break
			}
		}
		if steps >= maxKeepChainSteps && chainEnd+1 < len(blocks) && hasOuterKeepNext(blocks[chainEnd].raw) {
			warns = append(warns, fmt.Sprintf("连续防拆散图文块超过单组步长上限（>%d 块），已按安全块边界拆段", maxKeepChainSteps))
		}
		if chainEnd <= i {
			continue
		}
		totalBytes := sumBlockBytes(blocks, i, chainEnd)
		if totalBytes <= maxBytes {
			unitEnd[i] = chainEnd
			i = chainEnd
			continue
		}
		warns = append(warns, fmt.Sprintf("图文或表注组合体超过单段上限（%d B > %d B），已按安全块边界拆段并保留全部内容", totalBytes, maxBytes))
		// 从尾部优先保住末图与图注/表注，再对其余超限前置块在 maxBytes 内分组。
		tailStart := chainEnd
		tailBytes := len(blocks[tailStart].raw)
		for tailStart > i && tailBytes+len(blocks[tailStart-1].raw) <= maxBytes {
			tailStart--
			tailBytes += len(blocks[tailStart].raw)
			if strings.Contains(blocks[tailStart].raw, "<img ") && tailStart == chainEnd-1 {
				break
			}
		}
		if tailStart < chainEnd {
			unitEnd[tailStart] = chainEnd
		}
		pos := i
		for pos < tailStart {
			subEnd := pos
			subBytes := len(blocks[pos].raw)
			for subEnd+1 < tailStart && subBytes+len(blocks[subEnd+1].raw) <= maxBytes {
				subEnd++
				subBytes += len(blocks[subEnd].raw)
			}
			if subEnd > pos {
				unitEnd[pos] = subEnd
			}
			pos = subEnd + 1
		}
		i = chainEnd
	}
	return unitEnd, warns
}

func printBlocks(ctx context.Context, body string) ([]printBlock, error) {
	z := xhtml.NewTokenizer(strings.NewReader(body))
	depth, offset, start := 0, 0, 0
	kind := ""
	var blocks []printBlock
	void := map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t := z.Next()
		raw := z.Raw()
		offset += len(raw)
		if t == xhtml.ErrorToken {
			if z.Err() != io.EOF {
				return nil, z.Err()
			}
			break
		}
		switch t {
		case xhtml.CommentToken:
			if depth == 0 {
				switch "<!--" + strings.TrimSpace(string(z.Text())) + "-->" {
				case markdownmeta.BilingualStart:
					kind = "bilingual-start"
				case markdownmeta.BilingualEnd:
					kind = "bilingual-end"
				}
			}
		case xhtml.StartTagToken:
			tag, _ := z.TagName()
			name := string(tag)
			if depth == 0 {
				kind = name
			}
			if !void[name] {
				depth++
			}
		case xhtml.SelfClosingTagToken:
			if depth == 0 {
				tag, _ := z.TagName()
				kind = string(tag)
			}
		case xhtml.EndTagToken:
			depth--
			if depth < 0 {
				return nil, fmt.Errorf("排版HTML标签不平衡")
			}
		}
		if depth == 0 && kind != "" {
			blocks = append(blocks, printBlock{body[start:offset], kind})
			start = offset
			kind = ""
		}
	}
	if depth != 0 {
		return nil, fmt.Errorf("排版HTML未闭合，拒绝切段")
	}
	if start < len(body) {
		if len(blocks) == 0 {
			blocks = append(blocks, printBlock{body[start:], "text"})
		} else {
			blocks[len(blocks)-1].raw += body[start:]
		}
	}
	return blocks, nil
}
