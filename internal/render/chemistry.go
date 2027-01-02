package render

import (
	"regexp"
	"strings"
)

// Element symbols are case-sensitive: Co and CO must never be conflated.
const elements = " H He Li Be B C N O F Ne Na Mg Al Si P S Cl Ar K Ca Sc Ti V Cr Mn Fe Co Ni Cu Zn Ga Ge As Se Br Kr Rb Sr Y Zr Nb Mo Tc Ru Rh Pd Ag Cd In Sn Sb Te I Xe Cs Ba La Ce Pr Nd Pm Sm Eu Gd Tb Dy Ho Er Tm Yb Lu Hf Ta W Re Os Ir Pt Au Hg Tl Pb Bi Po At Rn Fr Ra Ac Th Pa U Np Pu Am Cm Bk Cf Es Fm Md No Lr Rf Db Sg Bh Hs Mt Ds Rg Cn Nh Fl Mc Lv Ts Og "

var (
	chemTermSep   = regexp.MustCompile(`\s+\+\s+`)
	chemArrow     = regexp.MustCompile(`<=>|->|<-`)
	chemCharge    = regexp.MustCompile(`\^(?:\{([1-9][0-9]?[+-]|[+-])\}|([1-9][0-9]?[+-]|[+-]))$`)
	chemCount     = regexp.MustCompile(`^[1-9][0-9]{0,3}`)
	chemElement   = regexp.MustCompile(`^[A-Z][a-z]?`)
	chemIsoScript = regexp.MustCompile(`^([\^_])(?:\{([0-9]{1,3})\}|([0-9]{1,3}))`)
	chemPlainNote = regexp.MustCompile(`^[A-Za-z0-9.,°+\- ]{1,24}$`)
)

// Only literal compositions and a single (optionally safely annotated) arrow.
// The parser formats the supplied coefficients, never balances or infers a reaction.
func chemicalEquation(s string) string {
	arrows := chemArrow.FindAllStringIndex(s, 2)
	if len(arrows) == 0 {
		return chemicalSide(s)
	}
	if len(arrows) != 1 {
		return ""
	}
	i, j := arrows[0][0], arrows[0][1]
	op := s[i:j]
	rest := s[j:]
	topRaw, botRaw, after, ok := parseArrowAnnotations(rest)
	if !ok {
		return ""
	}
	left, right := chemicalSide(s[:i]), chemicalSide(after)
	if left == "" || right == "" {
		return ""
	}
	arrow := formatChemicalArrow(op, topRaw, botRaw)
	if arrow == "" {
		return ""
	}
	return left + " " + arrow + " " + right
}

// parseArrowAnnotations 解析紧随箭头之后的 0/1/2 个平衡方括号标注 [top][bot]。
// 未闭合方括号返回 ok=false 保守拒绝；不含前导 '[' 时原样返回 rest。
func parseArrowAnnotations(rest string) (top, bot, after string, ok bool) {
	readBracket := func(s string) (content, tail string, found, valid bool) {
		if len(s) == 0 || s[0] != '[' {
			return "", s, false, true
		}
		depth := 0
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					return strings.TrimSpace(s[1:i]), s[i+1:], true, true
				}
			}
		}
		return "", s, true, false
	}
	var found bool
	top, after, found, ok = readBracket(rest)
	if !ok {
		return "", "", "", false
	}
	if !found {
		return "", "", rest, true
	}
	bot, after, _, ok = readBracket(after)
	if !ok {
		return "", "", "", false
	}
	return top, bot, after, true
}

// formatArrowLabel 格式化反应箭头上方/下方的条件标注（热/光标志、化学式或纯文本备注）。
func formatArrowLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	switch raw {
	case `\Delta`:
		return `\Delta`
	case `h\nu`, `h \nu`:
		return `h\nu`
	}
	if chem := chemicalSide(raw); chem != "" {
		return chem
	}
	if chemPlainNote.MatchString(raw) {
		return `\text{` + raw + `}`
	}
	return ""
}

// formatChemicalArrow 将 <-/->/<=> 连同可选上下条件转换为标准化 LaTeX 反应箭头。
func formatChemicalArrow(op, topRaw, botRaw string) string {
	if topRaw == "" && botRaw == "" {
		return map[string]string{"->": `\rightarrow`, "<-": `\leftarrow`, "<=>": `\rightleftharpoons`}[op]
	}
	cmd := map[string]string{"->": `\xrightarrow`, "<-": `\xleftarrow`, "<=>": `\xrightleftharpoons`}[op]
	if cmd == "" {
		return ""
	}
	top := formatArrowLabel(topRaw)
	if topRaw != "" && top == "" {
		return ""
	}
	bot := formatArrowLabel(botRaw)
	if botRaw != "" && bot == "" {
		return ""
	}
	if bot != "" {
		if strings.ContainsAny(bot, "[]") {
			bot = "{" + bot + "}"
		}
		return cmd + "[" + bot + "]{" + top + "}"
	}
	return cmd + "{" + top + "}"
}

func chemicalSide(s string) string {
	var terms []string
	for _, term := range chemTermSep.Split(strings.TrimSpace(s), -1) {
		t := chemicalTerm(term)
		if t == "" {
			return ""
		}
		terms = append(terms, t)
	}
	return strings.Join(terms, " + ")
}

// chemicalTerm 支持系数、水合物点号（. 或 *）、同位素前上下标（^{14}C / ^{235}_{92}U）、
// 配合物方括号（[Fe(CN)6]^{4-}）、括号基团、显式电荷与相态。
func chemicalTerm(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// 水合物点号（如 CuSO4.5H2O / CuSO4*5H2O）：仅在顶层非括号内切分
	if parts, ok := splitChemHydrate(s); ok && len(parts) > 1 {
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			t := chemicalSingleTerm(part)
			if t == "" {
				return ""
			}
			out = append(out, t)
		}
		return strings.Join(out, `\cdot `)
	}
	return chemicalSingleTerm(s)
}

// splitChemHydrate 仅在圆/方/花括号之外切分水合物连接符（. 或 *），防止误拆配体内部基团。
func splitChemHydrate(s string) ([]string, bool) {
	depth := 0
	brace := 0
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[':
			depth++
		case ')', ']':
			if depth == 0 {
				return nil, false
			}
			depth--
		case '{':
			brace++
		case '}':
			if brace == 0 {
				return nil, false
			}
			brace--
		case '.', '*':
			if depth == 0 && brace == 0 {
				seg := strings.TrimSpace(s[start:i])
				if seg == "" {
					return nil, false
				}
				parts = append(parts, seg)
				start = i + 1
			}
		}
	}
	if depth != 0 || brace != 0 {
		return nil, false
	}
	if len(parts) == 0 {
		return nil, true
	}
	tail := strings.TrimSpace(s[start:])
	if tail == "" {
		return nil, false
	}
	parts = append(parts, tail)
	return parts, true
}

// chemicalSingleTerm 解析单个化学物种（可选前导系数、相态、显式电荷、同位素前上下标及最多两层括号基团）。
func chemicalSingleTerm(s string) string {
	coef := chemCount.FindString(s)
	s = strings.TrimSpace(s[len(coef):])
	phase, charge := "", ""
	for _, p := range []string{"(s)", "(l)", "(g)", "(aq)"} {
		if v, ok := strings.CutSuffix(s, p); ok {
			phase = `\mathrm{` + p + "}"
			s = strings.TrimSpace(v)
			break
		}
	}
	if m := chemCharge.FindStringSubmatch(s); m != nil {
		charge = "^{" + m[1] + m[2] + "}"
		s = s[:len(s)-len(m[0])]
	} else if len(s) > 1 && (s[len(s)-1] == '+' || s[len(s)-1] == '-') {
		// A trailing digit before a bare sign can mean either charge or
		// atom count. Require explicit caret notation in that case.
		if b := s[len(s)-2]; b >= '0' && b <= '9' {
			return ""
		}
		charge = "^{" + s[len(s)-1:] + "}"
		s = s[:len(s)-1]
	}
	var b strings.Builder
	if coef != "" {
		b.WriteString(coef + `\,`)
	}
	// 可选同位素前上下标（最多 1 个 ^ 与 1 个 _，例如 ^{14}C、^{235}_{92}U）
	isoSup, isoSub := "", ""
	for len(s) > 0 && (s[0] == '^' || s[0] == '_') {
		m := chemIsoScript.FindStringSubmatch(s)
		if m == nil {
			return ""
		}
		val := m[2] + m[3]
		if m[1] == "^" {
			if isoSup != "" {
				return ""
			}
			isoSup = val
		} else {
			if isoSub != "" {
				return ""
			}
			isoSub = val
		}
		s = s[len(m[0]):]
	}
	if isoSup != "" || isoSub != "" {
		b.WriteString("{}")
		if isoSup != "" {
			b.WriteString("^{" + isoSup + "}")
		}
		if isoSub != "" {
			b.WriteString("_{" + isoSub + "}")
		}
	}

	var stack []byte
	atoms := 0
	for s != "" {
		switch s[0] {
		case '(', '[':
			if len(stack) >= 2 {
				return ""
			}
			open := s[0]
			stack = append(stack, open)
			b.WriteByte(open)
			s = s[1:]
			if s == "" || (!chemElement.MatchString(s) && s[0] != '(' && s[0] != '[') {
				return ""
			}
			continue
		case ')', ']':
			wantOpen := byte('(')
			if s[0] == ']' {
				wantOpen = '['
			}
			if len(stack) == 0 || stack[len(stack)-1] != wantOpen {
				return ""
			}
			stack = stack[:len(stack)-1]
			b.WriteByte(s[0])
			s = s[1:]
		case '^':
			// 物种内部元素的同位素前上下标（须质量数上标 ^ 在前、可选原子序数下标 _Z 在后，如 H^13CN、CH3^13CHO、H^{13}_6CN）；
			// 以 `_` 开头时不按前下标处理，避免将 H_2^13CO 中的氢下标 _2 错接为 C 的前下标。
			isoSupIn, isoSubIn := "", ""
			rem := s
			for len(rem) > 0 && (rem[0] == '^' || rem[0] == '_') {
				m := chemIsoScript.FindStringSubmatch(rem)
				if m == nil {
					return ""
				}
				val := m[2] + m[3]
				if m[1] == "^" {
					if isoSupIn != "" {
						return ""
					}
					isoSupIn = val
				} else {
					if isoSubIn != "" {
						return ""
					}
					isoSubIn = val
				}
				rem = rem[len(m[0]):]
			}
			if isoSupIn == "" {
				return ""
			}
			el := chemElement.FindString(rem)
			if el == "" || !strings.Contains(elements, " "+el+" ") {
				return ""
			}
			b.WriteString("{}")
			b.WriteString("^{" + isoSupIn + "}")
			if isoSubIn != "" {
				b.WriteString("_{" + isoSubIn + "}")
			}
			s = rem
			continue
		default:
			el := chemElement.FindString(s)
			if el == "" || !strings.Contains(elements, " "+el+" ") {
				return ""
			}
			atoms++
			b.WriteString(`\mathrm{` + el + "}")
			s = s[len(el):]
		}
		if n := chemCount.FindString(s); n != "" {
			b.WriteString("_{" + n + "}")
			s = s[len(n):]
		}
	}
	if len(stack) != 0 || atoms == 0 {
		return ""
	}
	return b.String() + charge + phase
}
