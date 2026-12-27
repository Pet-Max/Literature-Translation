package render

import (
	"regexp"
	"strings"
)

// Element symbols are case-sensitive: Co and CO must never be conflated.
const elements = " H He Li Be B C N O F Ne Na Mg Al Si P S Cl Ar K Ca Sc Ti V Cr Mn Fe Co Ni Cu Zn Ga Ge As Se Br Kr Rb Sr Y Zr Nb Mo Tc Ru Rh Pd Ag Cd In Sn Sb Te I Xe Cs Ba La Ce Pr Nd Pm Sm Eu Gd Tb Dy Ho Er Tm Yb Lu Hf Ta W Re Os Ir Pt Au Hg Tl Pb Bi Po At Rn Fr Ra Ac Th Pa U Np Pu Am Cm Bk Cf Es Fm Md No Lr Rf Db Sg Bh Hs Mt Ds Rg Cn Nh Fl Mc Lv Ts Og "

var chemTermSep = regexp.MustCompile(`\s+\+\s+`)
var chemArrow = regexp.MustCompile(`<=>|->|<-`)
var chemCharge = regexp.MustCompile(`\^(?:\{([1-9][0-9]?[+-]|[+-])\}|([1-9][0-9]?[+-]|[+-]))$`)
var chemCount = regexp.MustCompile(`^[1-9][0-9]{0,3}`)
var chemElement = regexp.MustCompile(`^[A-Z][a-z]?`)

// Only literal compositions and a single, unannotated arrow. The parser
// formats the supplied coefficients, never balances or infers a reaction.
func chemicalEquation(s string) string {
	arrows := chemArrow.FindAllStringIndex(s, 2)
	if len(arrows) == 0 {
		return chemicalSide(s)
	}
	if len(arrows) != 1 {
		return ""
	}
	i, j := arrows[0][0], arrows[0][1]
	left, right := chemicalSide(s[:i]), chemicalSide(s[j:])
	if left == "" || right == "" {
		return ""
	}
	arrow := map[string]string{"->": `\rightarrow`, "<-": `\leftarrow`, "<=>": `\rightleftharpoons`}[s[i:j]]
	return left + " " + arrow + " " + right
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

func chemicalTerm(s string) string {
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
	group, atoms := false, 0
	for s != "" {
		switch s[0] {
		case '(':
			if group {
				return ""
			}
			group = true
			b.WriteByte('(')
			s = s[1:]
			if !chemElement.MatchString(s) {
				return ""
			}
			continue
		case ')':
			if !group {
				return ""
			}
			group = false
			b.WriteByte(')')
			s = s[1:]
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
	if group || atoms == 0 {
		return ""
	}
	return b.String() + charge + phase
}
