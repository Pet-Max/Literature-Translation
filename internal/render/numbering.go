package render

import (
	"regexp"
	"strconv"
	"strings"
)

// Only active, complete tags count. Never look inside verbatim/raw arguments,
// macro definitions or the unused branch of TextOrMath.
type equationTag struct {
	start, end int
	value      string
	starred    bool
}

func equationTags(tex string) []equationTag {
	if !strings.Contains(tex, `\tag`) {
		return nil
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return nil
	}
	var tags []equationTag
	malformed := false
	walkActiveTexTokens(tex, toks, func(tk texTok) int {
		if tk.kind != tokCmd || tex[tk.s:tk.e] != `\tag` {
			return 0
		}
		j := skipSpaceAndComments(tex, tk.e)
		star := j < len(tex) && tex[j] == '*'
		if star {
			j = skipSpaceAndComments(tex, j+1)
		}
		end := matchBrace(tex, j)
		if end < 0 {
			malformed = true
			return 0
		}
		tags = append(tags, equationTag{tk.s, end, tex[j+1 : end-1], star})
		return end
	})
	if malformed {
		return nil
	}
	return tags
}

// An adjacent semantically identical duplicate (e.g. "\tag {5.9}\tag{5.9}") is
// redundant. Different numbers, star mismatch, separate rows and different
// environments are never silently discarded.
func deduplicateTags(tex string, stats TexFixStats) string {
	tags := equationTags(tex)
	var edits []texEdit
	for i := 1; i < len(tags); i++ {
		a, b := tags[i-1], tags[i]
		if strings.TrimSpace(tex[a.end:b.start]) == "" &&
			a.starred == b.starred &&
			strings.TrimSpace(a.value) == strings.TrimSpace(b.value) {
			edits = append(edits, texEdit{b.start, b.end, ""})
		}
	}
	if len(edits) == 0 {
		return tex
	}
	stats["合并相邻相同公式编号"]++
	return applyTexEdits(tex, edits)
}

var (
	// 支持三类常见递增方程编号及可选单字母子方程后缀：
	// 章节号 (5.9 / 2.1.3 / 5.9a)、附录号 (A24 / B.12 / A14a)、纯多位整数 (16 / 43 / 14a)
	seqEquationNumber = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)*\.|[A-Za-z]+\.?|)([1-9][0-9]{0,7})([a-z]?)$`)
	truncatedPrefixRe = regexp.MustCompile(`^(?:[0-9]+|[A-Za-z]+)$`)
)

// 断裂的 OCR 编号后缀常体现为短前缀后紧跟完整编号
// （如 "\tag{1}\tag{16}"、"\tag{A}\tag{A24}"、"\tag{5}\tag{5.9}"、
// "\tag{1}\tag{14a}" 或重复前缀 "\tag{4}\tag{4}\tag{45}"）。
// 先预折叠相邻重复标签，避免重复前缀或邻接项阻碍消歧；
// 通常要求前后相邻公式同属递增序列，仅在显式章节/附录切换边界放行（前式匹配 n-1 且后式在新前缀下从 1 重新起编）。
func resolveNumbering(spans []string) map[string]string {
	if len(spans) < 3 {
		return nil
	}
	tags := make([][]equationTag, len(spans))
	foldedBodies := make([]string, len(spans))
	for i, raw := range spans {
		if !strings.HasPrefix(raw, "$$") && !strings.HasPrefix(raw, `\[`) {
			continue
		}
		body := deduplicateTags(raw[2:len(raw)-2], TexFixStats{})
		foldedBodies[i] = body
		tt := equationTags(body)
		if len(tt) > 0 && strings.TrimSpace(body[tt[len(tt)-1].end:]) == "" {
			tags[i] = tt
		}
	}
	singleTagVal := func(i int) (string, bool) {
		if i < 0 || i >= len(tags) || len(tags[i]) != 1 || tags[i][0].starred {
			return "", false
		}
		return strings.TrimSpace(tags[i][0].value), true
	}
	matchesPrev := func(i int, prefix string, n int, suffix string) bool {
		val, ok := singleTagVal(i)
		if !ok {
			return false
		}
		if suffix != "" && suffix > "a" {
			// 子方程 (14b) 的前驱为 (14a)
			if val == prefix+strconv.Itoa(n)+string(suffix[0]-1) {
				return true
			}
		}
		prevBase := prefix + strconv.Itoa(n-1)
		if val == prevBase {
			return true
		}
		// 前驱也可能是同一整数序列的子方程末项（如 (13b) → (14a)）
		if pm := seqEquationNumber.FindStringSubmatch(val); pm != nil && pm[1] == prefix && pm[2] == strconv.Itoa(n-1) && pm[3] != "" {
			return true
		}
		return false
	}
	matchesNext := func(i int, prefix string, n int, suffix string) bool {
		val, ok := singleTagVal(i)
		if !ok {
			return false
		}
		if suffix != "" && suffix < "z" {
			// 子方程 (14a) 的后继可以是 (14b) 或 (15)
			if val == prefix+strconv.Itoa(n)+string(suffix[0]+1) {
				return true
			}
		}
		nextBase := prefix + strconv.Itoa(n+1)
		if val == nextBase {
			return true
		}
		if nm := seqEquationNumber.FindStringSubmatch(val); nm != nil && nm[1] == prefix && nm[2] == strconv.Itoa(n+1) && nm[3] == "a" {
			return true
		}
		return false
	}
	isSectionReset := func(i int, curPrefix string) bool {
		val, ok := singleTagVal(i)
		if !ok {
			return false
		}
		nm := seqEquationNumber.FindStringSubmatch(val)
		if nm == nil {
			return false
		}
		// 下一条公式进入新章节/新附录且编号重置为 1（如 5.12 → 6.1、A12 → B1、45 → A1）
		return nm[1] != curPrefix && nm[2] == "1"
	}

	var fixes map[string]string
	for i := 1; i < len(spans)-1; i++ {
		if len(tags[i]) != 2 {
			continue
		}
		a, b := tags[i][0], tags[i][1]
		aVal, bVal := strings.TrimSpace(a.value), strings.TrimSpace(b.value)
		body := foldedBodies[i]
		if a.starred || b.starred || aVal == "" || aVal == bVal ||
			!truncatedPrefixRe.MatchString(aVal) || !strings.HasPrefix(bVal, aVal) ||
			strings.TrimSpace(body[a.end:b.start]) != "" {
			continue
		}
		m := seqEquationNumber.FindStringSubmatch(bVal)
		if m == nil {
			continue
		}
		prefix, numStr, suffix := m[1], m[2], m[3]
		n, _ := strconv.Atoi(numStr)
		if n < 2 && (suffix == "" || suffix == "a") {
			continue
		}
		if !matchesPrev(i-1, prefix, n, suffix) {
			continue
		}
		if !matchesNext(i+1, prefix, n, suffix) && !isSectionReset(i+1, prefix) {
			continue
		}
		raw := spans[i]
		openDelim, closeDelim := raw[:2], raw[len(raw)-2:]
		fixedBody := body[:a.start] + body[a.end:]
		if fixes == nil {
			fixes = make(map[string]string)
		}
		fixes[raw] = openDelim + fixedBody + closeDelim
	}
	return fixes
}
