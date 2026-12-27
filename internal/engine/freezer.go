// Translation and export share the same Markdown/TeX boundaries. Byte ranges are
// converted to rune offsets only at the segmenter API.
package engine

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"literature-translation/internal/repair"
)

// PlaceholderRE 匹配 ⟦F数字⟧ 占位符。
var PlaceholderRE = regexp.MustCompile(`⟦F(\d+)⟧`)

var assetPatterns = []*regexp.Regexp{
	// HTML 表格整体（MinerU 输出的表格是 HTML）
	regexp.MustCompile(`(?si)<table\b.*?</table\s*>`),
	// 结构还原附带的表格合并/分片/行锚点/告警元数据注释（保持整体冻结，避免译文改坏坐标或交换行序）
	regexp.MustCompile(`<!--\s*lit-(?:table(?:-part)?|row):[^\n]*?-->`),
	// HTML img 标签
	regexp.MustCompile(`(?i)<img\b[^>]*>`),
	// Markdown 图片 ![alt](url)
	regexp.MustCompile(`!\[[^\]]*\]\([^)\s]*(?:\s+"[^"]*")?\)`),
}

// 按优先级选择完整源跨度（注意 repair.CodeSpan 同时覆盖围栏代码块、缩进代码块与行内反引号），
// 防止嵌套资产或公式产出孤立占位符编号。
type region struct{ start, end, priority int }

func regions(text string) []region {
	var all []region
	var codeSpans []repair.MDSpan
	var mathSpans []repair.MDSpan
	var masked string
	for _, s := range repair.MarkdownSpans(text) {
		priority := 5
		switch s.Kind {
		case repair.CodeSpan:
			priority = 0
			codeSpans = append(codeSpans, s)
		case repair.DisplayMath:
			priority = 1
			mathSpans = append(mathSpans, s)
		case repair.InlineMath:
			mathSpans = append(mathSpans, s)
		}
		all = append(all, region{s.Start, s.End, priority})
	}
	scanText := text
	if len(codeSpans) > 0 {
		buf := []byte(text)
		for _, cs := range codeSpans {
			for k := cs.Start; k < cs.End && k < len(buf); k++ {
				buf[k] = ' '
			}
		}
		masked = string(buf)
		scanText = masked
	}
	crossesMathBoundary := func(start, end int) bool {
		for _, ms := range mathSpans {
			if end <= ms.Start || start >= ms.End {
				continue
			}
			// Allow complete math expressions nested strictly inside a <table>...</table> block,
			// while rejecting regex matches that start or end inside math.
			if !(start <= ms.Start && ms.End <= end) {
				return true
			}
		}
		return false
	}
	for i, re := range assetPatterns {
		for _, loc := range re.FindAllStringIndex(scanText, -1) {
			if crossesMathBoundary(loc[0], loc[1]) {
				continue
			}
			all = append(all, region{loc[0], loc[1], i + 2})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].start == all[j].start {
			return all[i].end > all[j].end
		}
		return all[i].start < all[j].start
	})
	merged := all[:0]
	for _, r := range all {
		if n := len(merged); n > 0 && r.start < merged[n-1].end {
			merged[n-1].end = max(merged[n-1].end, r.end)
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// Frozen 是 Freeze 的结果：Text 为冻结后文本（喂给模型），Mapping 为
// 占位符编号 → 原始内容。
type Frozen struct {
	Text    string
	Mapping map[int]string
}

// span 是 rune 坐标下的半开区间 [Start, End)。
type span struct{ Start, End int }

// ProtectedSpans returns non-overlapping rune ranges without re-counting prefixes.
func ProtectedSpans(text string) []span {
	var spans []span
	pos, offset := 0, 0
	for _, r := range regions(text) {
		start := offset + utf8.RuneCountInString(text[pos:r.start])
		offset = start + utf8.RuneCountInString(text[r.start:r.end])
		pos = r.end
		spans = append(spans, span{start, offset})
	}
	return spans
}

// Freeze assigns IDs by class, then substitutes in original source order.
func Freeze(text string, start int) Frozen {
	ranges := regions(text)
	ids := make([]string, len(ranges))
	mapping := make(map[int]string, len(ranges))
	hasLiteral := strings.Contains(text, "⟦F")
	for priority := 0; priority <= 5; priority++ {
		for i, r := range ranges {
			if r.priority != priority {
				continue
			}
			ph := fmt.Sprintf("⟦F%d⟧", start)
			for hasLiteral && strings.Contains(text, ph) {
				start++
				ph = fmt.Sprintf("⟦F%d⟧", start)
			}
			ids[i] = ph
			mapping[start] = text[r.start:r.end]
			start++
		}
	}
	var b strings.Builder
	last := 0
	for i, r := range ranges {
		b.WriteString(text[last:r.start])
		b.WriteString(ids[i])
		last = r.end
	}
	b.WriteString(text[last:])
	return Frozen{Text: b.String(), Mapping: mapping}
}

// Unfreeze 把占位符回填为原始内容。未知编号原样保留（validator 会抓住）。
func Unfreeze(text string, mapping map[int]string) string {
	return PlaceholderRE.ReplaceAllStringFunc(text, func(m string) string {
		groups := PlaceholderRE.FindStringSubmatch(m)
		num, err := strconv.Atoi(groups[1])
		if err != nil {
			return m
		}
		if v, ok := mapping[num]; ok {
			return v
		}
		return m
	})
}

// Placeholders 按出现顺序列出文本中的占位符编号。
func Placeholders(text string) []int {
	groups := PlaceholderRE.FindAllStringSubmatch(text, -1)
	out := make([]int, 0, len(groups))
	for _, g := range groups {
		n, _ := strconv.Atoi(g[1])
		out = append(out, n)
	}
	return out
}
