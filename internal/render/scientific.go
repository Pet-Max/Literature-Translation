package render

import (
	"regexp"
	"strings"
)

// This is a small grammar, not macro execution. Keep the frozen original for
// literal fallback. An invalid command must not be partially expanded.
var scientificCmd = regexp.MustCompile(`\\(?:ce|SI|si|num|qty|unit|dv|pdv)\b`)

func expandScientific(tex string) (string, bool, bool) {
	if !scientificCmd.MatchString(tex) {
		return tex, false, false
	}
	if len(tex) > 65536 {
		return tex, false, true
	}
	toks := scanTexTokens(tex)
	if hasMacroDef(tex, toks) {
		return tex, false, true
	}
	var b strings.Builder
	last := 0
	unsupported := false
	walkTeXModes(tex, toks, func(t texTok, inText bool, _ int) int {
		if inText || t.kind != tokCmd || scientificCmd.FindString(tex[t.s:t.e]) != tex[t.s:t.e] {
			return 0
		}
		v, end := scientificValue(tex, tex[t.s+1:t.e], t.e)
		if v == "" {
			unsupported = true
			return len(tex)
		}
		b.WriteString(tex[last:t.s])
		b.WriteByte('{')
		b.WriteString(v)
		b.WriteByte('}')
		last = end
		return end
	})
	if unsupported || last == 0 {
		return tex, false, unsupported
	}
	b.WriteString(tex[last:])
	return b.String(), true, false
}

func scientificValue(tex, name string, i int) (string, int) {
	i = skipSpaceAndComments(tex, i)
	derivative := name == "dv" || name == "pdv"
	order := ""
	if derivative && i+3 <= len(tex) && tex[i] == '[' && tex[i+1] >= '1' && tex[i+1] <= '9' && tex[i+2] == ']' {
		order = "^{" + tex[i+1:i+2] + "}"
		i = skipSpaceAndComments(tex, i+3)
	}
	end := matchBrace(tex, i)
	if end < 0 || end-i > 4096 {
		return "", 0
	}
	a := strings.TrimSpace(tex[i+1 : end-1])
	switch name {
	case "ce":
		return chemicalEquation(a), end
	case "si", "unit":
		return unitExpression(a), end
	case "num":
		return scientificNumber(a), end
	}
	j := skipSpaceAndComments(tex, end)
	next := matchBrace(tex, j)
	if next < 0 || next-j > 1024 {
		return "", 0
	}
	b := strings.TrimSpace(tex[j+1 : next-1])
	if derivative {
		// Mixed partials, products, custom orders and grouped expressions
		// are deliberately not inferred from the two-argument syntax.
		if k := skipSpaceAndComments(tex, next); k < len(tex) && tex[k] == '{' {
			return "", 0
		}
		if !derivativeAtom.MatchString(a) || !derivativeAtom.MatchString(b) {
			return "", 0
		}
		d := `\mathrm{d}`
		if name == "pdv" {
			d = `\partial`
		}
		return `\frac{` + d + order + "{" + a + "}}{" + d + "{" + b + "}" + order + "}", next
	}
	n, u := scientificNumber(a), unitExpression(b)
	if n == "" || u == "" {
		return "", 0
	}
	return n + `\,` + u, next
}

var derivativeAtom = regexp.MustCompile(`^(?:[A-Za-z]|\\(?:alpha|beta|gamma|theta|phi|psi|rho|sigma|tau|omega|Psi|Phi))(?:_(?:[0-9a-zA-Z]|\{[0-9a-zA-Z]{1,8}\}))?$`)
var decimalNumber = regexp.MustCompile(`^([+-]?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+))(?:[eE]([+-]?[0-9]+))?$`)

func scientificNumber(s string) string {
	m := decimalNumber.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	if m[2] == "" {
		return m[1]
	}
	return m[1] + `\times 10^{` + m[2] + "}"
}

var unitSymbols = map[string]string{
	"meter": "m", "metre": "m", "second": "s", "gram": "g", "kilogram": "kg", "ampere": "A", "kelvin": "K", "mole": "mol", "candela": "cd",
	"hertz": "Hz", "newton": "N", "pascal": "Pa", "joule": "J", "watt": "W", "coulomb": "C", "volt": "V", "farad": "F", "ohm": `\Omega`, "siemens": "S",
	"weber": "Wb", "tesla": "T", "henry": "H", "lumen": "lm", "lux": "lx", "becquerel": "Bq", "gray": "Gy", "sievert": "Sv", "katal": "kat",
	"radian": "rad", "steradian": "sr", "liter": "L", "litre": "L", "electronvolt": "eV", "minute": "min", "hour": "h", "day": "d",
	"degreeCelsius": `{}^{\circ}\mathrm{C}`, "percent": `\%`,
}
var unitPrefixes = map[string]string{
	"femto": "f", "pico": "p", "nano": "n", "micro": `\mu`, "milli": "m", "centi": "c", "deci": "d", "deca": "da", "hecto": "h", "kilo": "k", "mega": "M", "giga": "G", "tera": "T", "peta": "P",
}

// Parse command units with explicit per, squared and cubed. Do not accept
// a literal unit string or invent an implicit denominator for later factors.
func unitExpression(s string) string {
	var parts []string
	prefix := ""
	per, negative, hasDenom := false, false, false
	for len(s) > 0 {
		if s[0] != '\\' {
			return ""
		}
		j := 1
		for j < len(s) && isASCIILetterByte(s[j]) {
			j++
		}
		name := s[1:j]
		s = strings.TrimLeft(s[j:], " \r\n\t")
		if name == "per" {
			if per || prefix != "" {
				return ""
			}
			per = true
			continue
		}
		if p := unitPrefixes[name]; p != "" {
			if prefix != "" {
				return ""
			}
			prefix = p
			continue
		}
		u := unitSymbols[name]
		if u == "" || hasDenom && !per {
			return ""
		}
		if prefix != "" && (name == "kilogram" || name == "percent" || name == "degreeCelsius") {
			return ""
		}
		negative, per = per, false
		hasDenom = hasDenom || negative
		if u[0] != '\\' && u[0] != '{' {
			u = `\mathrm{` + u + "}"
		}
		if prefix != "" && prefix[0] != '\\' {
			prefix = `\mathrm{` + prefix + "}"
		}
		u = prefix + u
		prefix = ""
		power := "1"
		for _, op := range []struct{ cmd, exp string }{{`\squared`, "2"}, {`\cubed`, "3"}} {
			if strings.HasPrefix(s, op.cmd) && (len(s) == len(op.cmd) || !isASCIILetterByte(s[len(op.cmd)])) {
				power = op.exp
				s = strings.TrimLeft(s[len(op.cmd):], " \r\n\t")
				break
			}
		}
		if negative {
			power = "-" + power
		}
		if power != "1" {
			u = "{" + u + "}^{" + power + "}"
		}
		parts = append(parts, u)
	}
	if per || prefix != "" {
		return ""
	}
	return strings.Join(parts, `\,`)
}
