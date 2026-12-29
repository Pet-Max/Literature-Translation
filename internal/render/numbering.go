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

var dottedNumber = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)*\.)([1-9][0-9]{0,7})$`)
var truncatedNumber = regexp.MustCompile(`^[0-9]+$`)

// A broken OCR suffix may contain a short numeric prefix followed by a full
// chapter number. Require both neighbours in sequence. Exact repeated copies
// of the same formula (e.g. overlapping pages) share this evidence. Preserve
// the actual frozen span for diagnostics and literal fallback.
func resolveNumbering(spans []string) map[string]string {
	if len(spans) < 3 {
		return nil
	}
	tags := make([][]equationTag, len(spans))
	for i, raw := range spans {
		if !strings.HasPrefix(raw, "$$") && !strings.HasPrefix(raw, `\[`) {
			continue
		}
		body := raw[2 : len(raw)-2]
		tt := equationTags(body)
		if len(tt) > 0 && strings.TrimSpace(body[tt[len(tt)-1].end:]) == "" {
			tags[i] = tt
		}
	}
	matches := func(i int, num string) bool {
		return len(tags[i]) == 1 && !tags[i][0].starred && tags[i][0].value == num
	}
	var fixes map[string]string
	for i := 1; i+1 < len(spans); i++ {
		if len(tags[i]) != 2 {
			continue
		}
		a, b := tags[i][0], tags[i][1]
		raw := spans[i]
		if a.starred || b.starred || !truncatedNumber.MatchString(a.value) || !strings.HasPrefix(b.value, a.value) || strings.TrimSpace(raw[2+a.end:2+b.start]) != "" {
			continue
		}
		m := dottedNumber.FindStringSubmatch(b.value)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if !matches(i-1, m[1]+strconv.Itoa(n-1)) || !matches(i+1, m[1]+strconv.Itoa(n+1)) {
			continue
		}
		if fixes == nil {
			fixes = make(map[string]string)
		}
		fixes[raw] = raw[:2+a.start] + raw[2+a.end:]
	}
	return fixes
}
