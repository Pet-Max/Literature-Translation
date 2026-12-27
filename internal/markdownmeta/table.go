package markdownmeta

import "bytes"

// TableInterrupt reports whether a nonblank line (with any leading blockquote
// `>` markers already stripped by the caller) opens a new Markdown block
// instead of continuing the current GFM table. A row need not contain '|'.
func TableInterrupt(inner []byte) bool {
	sp := 0
	for sp < len(inner) && sp < 3 && inner[sp] == ' ' {
		sp++
	}
	if sp < len(inner) && (inner[sp] == ' ' || inner[sp] == '\t') {
		return false
	}
	if _, _, isF := FenceLine(inner); isF {
		return true
	}
	s := inner[sp:]
	if len(s) == 0 {
		return true
	}
	if s[0] == '#' {
		k := 0
		for k < len(s) && k < 6 && s[k] == '#' {
			k++
		}
		if k == len(s) || s[k] == ' ' || s[k] == '\t' {
			return true
		}
	}
	if s[0] == '*' || s[0] == '-' || s[0] == '_' {
		ch := s[0]
		cnt := 0
		allValid := true
		for _, b := range s {
			if b == ch {
				cnt++
			} else if b != ' ' && b != '\t' {
				allValid = false
				break
			}
		}
		if allValid && cnt >= 3 {
			return true
		}
	}
	if (s[0] == '-' || s[0] == '*' || s[0] == '+') && (len(s) == 1 || s[1] == ' ' || s[1] == '\t') {
		return true
	}
	if s[0] >= '0' && s[0] <= '9' {
		k := 0
		for k < len(s) && k < 9 && s[k] >= '0' && s[k] <= '9' {
			k++
		}
		if k < len(s) && (s[k] == '.' || s[k] == ')') && (k+1 == len(s) || s[k+1] == ' ' || s[k+1] == '\t') {
			return true
		}
	}
	if bytes.HasPrefix(s, []byte("<!--")) {
		return true
	}
	if s[0] == '<' && !bytes.ContainsRune(s, '|') && hasHTMLBlockTagPrefix(s) {
		return true
	}
	return false
}

func hasHTMLBlockTagPrefix(s []byte) bool {
	if len(s) < 2 || s[0] != '<' {
		return false
	}
	i := 1
	if i < len(s) && s[i] == '/' {
		i++
	}
	start := i
	for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	if i == start {
		return false
	}
	if i < len(s) && s[i] != '>' && s[i] != '/' && s[i] != ' ' && s[i] != '\t' {
		return false
	}
	switch string(bytes.ToLower(s[start:i])) {
	case "table", "div", "p", "pre", "blockquote", "ul", "ol", "hr",
		"section", "article", "header", "footer", "figure", "script", "style",
		"h1", "h2", "h3", "h4", "h5", "h6":
		return true
	default:
		return false
	}
}

// FenceLine identifies a CommonMark opening/closing fence and its length.
// Callers must strip leading blockquote markers first; lines indented by
// >= 4 spaces or a leading tab are not valid fences and return ok=false.
func FenceLine(inner []byte) (fenceChar byte, fenceLen int, ok bool) {
	sp := 0
	for sp < len(inner) && sp < 3 && inner[sp] == ' ' {
		sp++
	}
	if sp < len(inner) && (inner[sp] == ' ' || inner[sp] == '\t') {
		return 0, 0, false
	}
	s := inner[sp:]
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return 0, 0, false
	}
	ch := s[0]
	k := 0
	for k < len(s) && s[k] == ch {
		k++
	}
	if k < 3 {
		return 0, 0, false
	}
	if ch == '`' && bytes.ContainsRune(s[k:], '`') {
		return 0, 0, false
	}
	return ch, k, true
}
