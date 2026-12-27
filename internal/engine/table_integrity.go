package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Protect standalone measurements and unambiguous specimen IDs, not words in
// running prose. A translated unit or description may contain ordinary digits.
var tableLiteral = regexp.MustCompile(`^(?:[+−-]?(?:[0-9]+(?:[.,][0-9]+)*|[.][0-9]+)(?:[eE][+−-]?[0-9]+)?[%‰]?|[A-Z][A-Z0-9._-]*[0-9][A-Z0-9._-]*)$`)

// Preserve byte offsets so row markers never hide an empty cell or get
// mistaken for the measurement inside that cell.
func visibleTableText(cell string) string {
	if !strings.Contains(cell, "⟦F") {
		return strings.TrimSpace(cell)
	}
	return strings.TrimSpace(PlaceholderRE.ReplaceAllStringFunc(cell, func(s string) string { return strings.Repeat(" ", len(s)) }))
}

// Used only at the LLM boundary. Keep the general Freeze API and the source
// chunk (including its hash, row anchors and marker numbering) unchanged.
func freezeForTranslation(text string) Frozen {
	f := Freeze(text, 1)
	if !strings.Contains(f.Text, "|") {
		return f
	}
	// splitLines omits newlines. Restore each exact terminator via source offsets.
	lines := splitLines(f.Text)
	pos := 0
	for i, line := range lines {
		end := pos + len(line)
		if end < len(f.Text) {
			if f.Text[end] == '\r' && end+1 < len(f.Text) && f.Text[end+1] == '\n' {
				end += 2
			} else {
				end++
			}
		}
		lines[i] = f.Text[pos:end]
		pos = end
	}
	reserved := intCounter(Placeholders(text))
	next := len(f.Mapping) + 1
	for _, r := range extractValidatedTableRows(f.Text) {
		if r.isSep || r.line >= len(lines) {
			continue
		}
		line := lines[r.line]
		idx := strings.Index(line, r.raw)
		if idx < 0 {
			continue
		}
		cells, lead, _ := splitGFMRowCells(r.raw)
		offset := idx + len(r.raw) - len(strings.TrimLeftFunc(r.raw, unicode.IsSpace))
		if lead {
			offset++
		}
		var b strings.Builder
		last := 0
		for _, cell := range cells {
			lit := visibleTableText(cell)
			if tableLiteral.MatchString(lit) {
				// Find the token outside (possibly numeric) placeholder IDs.
				pos := 0
				for _, loc := range PlaceholderRE.FindAllStringIndex(cell, -1) {
					if strings.TrimSpace(cell[pos:loc[0]]) != "" {
						break
					}
					pos = loc[1]
				}
				if off := strings.Index(cell[pos:], lit); off >= 0 {
					start := offset + pos + off
					for {
						if _, exists := f.Mapping[next]; !exists && reserved[next] == 0 {
							break
						}
						next++
					}
					b.WriteString(line[last:start])
					fmt.Fprintf(&b, "⟦F%d⟧", next)
					last = start + len(lit)
					f.Mapping[next] = lit
					next++
				}
			}
			offset += len(cell) + 1
		}
		if last > 0 {
			b.WriteString(line[last:])
			lines[r.line] = b.String()
		}
	}
	f.Text = strings.Join(lines, "")
	return f
}

// After Unfreeze (including saved checkpoints) compare the actual protected
// objects in order. Frozen responses are checked by ordered placeholder IDs.
func tableAssets(s string) []string {
	if !strings.ContainsAny(s, "$\\\x60!<[") {
		return nil
	}
	var out []string
	for _, r := range regions(s) {
		out = append(out, s[r.start:r.end])
	}
	return out
}

func tableCellChanged(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return false
	}
	if !slices.Equal(Placeholders(a), Placeholders(b)) || !slices.Equal(tableAssets(a), tableAssets(b)) {
		return true
	}
	// Anchors were already compared as protected assets. They are not data.
	if strings.Contains(a, "lit-row:") {
		a = litRowAnchorRe.ReplaceAllString(a, "")
		b = litRowAnchorRe.ReplaceAllString(b, "")
	}
	x, y := visibleTableText(a), visibleTableText(b)
	if (x == "") != (y == "") {
		return true
	}
	return x != y && (tableLiteral.MatchString(x) || tableLiteral.MatchString(y))
}

func validRestoredTable(src, dst string) bool {
	if !strings.Contains(src, "|") && !strings.Contains(dst, "|") {
		return true
	}
	if !slices.Equal(litTableMetaAnyRe.FindAllString(src, -1), litTableMetaAnyRe.FindAllString(dst, -1)) || !slices.Equal(litTablePartRe.FindAllString(src, -1), litTablePartRe.FindAllString(dst, -1)) {
		return false
	}
	return len(validateTableRowIntegrity(src, dst)) == 0
}
