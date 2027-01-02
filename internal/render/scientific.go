package render

import (
	"regexp"
	"strings"
)

// This is a small grammar, not macro execution. Keep the frozen original for
// literal fallback. An invalid command must not be partially expanded.
var scientificCmd = regexp.MustCompile(`\\(?:ce|pu|SIrange|qtyrange|SI|si|num|qty|unit|ang|dv|pdv)\b`)

func expandScientific(tex string) (string, bool, bool) {
	if !strings.ContainsRune(tex, '\\') || !scientificCmd.MatchString(tex) {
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
	case "pu":
		return physicalUnitMacro(a), end
	case "si", "unit":
		return unitExpression(a), end
	case "num":
		return scientificNumber(a), end
	case "ang":
		return angleExpression(a), end
	}
	j := skipSpaceAndComments(tex, end)
	next := matchBrace(tex, j)
	if next < 0 || next-j > 1024 {
		return "", 0
	}
	b := strings.TrimSpace(tex[j+1 : next-1])
	if name == "SIrange" || name == "qtyrange" {
		k := skipSpaceAndComments(tex, next)
		third := matchBrace(tex, k)
		if third < 0 || third-k > 1024 {
			return "", 0
		}
		c := strings.TrimSpace(tex[k+1 : third-1])
		n1, n2, u := scientificNumber(a), scientificNumber(b), unitExpression(c)
		if n1 == "" || n2 == "" || u == "" {
			return "", 0
		}
		return n1 + `\text{--}` + n2 + `\,` + u, third
	}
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

var (
	derivativeAtom = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9]{0,7}|\\(?:alpha|beta|gamma|delta|epsilon|zeta|eta|theta|iota|kappa|lambda|mu|nu|xi|pi|rho|sigma|tau|upsilon|phi|chi|psi|omega|Gamma|Delta|Theta|Lambda|Xi|Pi|Sigma|Phi|Psi|Omega))(?:_(?:[0-9a-zA-Z]|\{[0-9a-zA-Z]{1,8}\}))?$`)
	decimalNumber  = regexp.MustCompile(`^([+-]?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)(?:\([0-9]+\))?)(?:[eE]([+-]?[0-9]+))?$`)
	angDecimalRe   = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)$`)
	puSplitRe      = regexp.MustCompile(`^([+-]?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)(?:\([0-9]+\))?(?:[eE][+-]?[0-9]+)?)\s+(.+)$`)
)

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

// angleExpression 解析 siunitx 的 \ang{d;m;s} 角度表达式为度分秒上标记号。
func angleExpression(s string) string {
	if s == "" {
		return ""
	}
	if !strings.ContainsRune(s, ';') {
		if !angDecimalRe.MatchString(s) {
			return ""
		}
		return s + `{}^{\circ}`
	}
	parts := strings.Split(s, ";")
	if len(parts) > 3 {
		return ""
	}
	suffixes := [3]string{`{}^{\circ}`, `{}^{\prime}`, `{}^{\prime\prime}`}
	var b strings.Builder
	nonEmpty := 0
	for idx, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !angDecimalRe.MatchString(p) {
			return ""
		}
		b.WriteString(p)
		b.WriteString(suffixes[idx])
		nonEmpty++
	}
	if nonEmpty == 0 {
		return ""
	}
	return b.String()
}

// physicalUnitMacro 解析 mhchem 的 \pu{数值 单位}（如 \pu{123 kJ mol-1}、\pu{25 °C}、\pu{1.2e-3 M}）。
func physicalUnitMacro(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if m := puSplitRe.FindStringSubmatch(s); m != nil {
		n := scientificNumber(m[1])
		u := literalUnitExpression(m[2])
		if n == "" || u == "" {
			return ""
		}
		return n + `\,` + u
	}
	return literalUnitExpression(s)
}

var unitSymbols = map[string]string{
	"meter": "m", "metre": "m", "second": "s", "gram": "g", "kilogram": "kg", "ampere": "A", "kelvin": "K", "mole": "mol", "candela": "cd",
	"hertz": "Hz", "newton": "N", "pascal": "Pa", "joule": "J", "watt": "W", "coulomb": "C", "volt": "V", "farad": "F", "ohm": `\Omega`, "siemens": "S",
	"weber": "Wb", "tesla": "T", "henry": "H", "lumen": "lm", "lux": "lx", "becquerel": "Bq", "gray": "Gy", "sievert": "Sv", "katal": "kat",
	"radian": "rad", "steradian": "sr", "liter": "L", "litre": "L", "electronvolt": "eV", "minute": "min", "hour": "h", "day": "d",
	"degreeCelsius": `{}^{\circ}\mathrm{C}`, "percent": `\%`,
	// 常用补充单位命令（化学/工程/物理/天文）
	"angstrom": `\text{\AA}`, "decibel": "dB", "bel": "B", "bar": "bar", "atm": "atm",
	"molar": "M", "Molar": "M", "degree": `{}^{\circ}`, "arcminute": `{}^{\prime}`, "arcsecond": `{}^{\prime\prime}`,
	"tonne": "t", "dalton": "Da", "barn": "b", "calorie": "cal",
}

var unitPrefixes = map[string]string{
	"femto": "f", "pico": "p", "nano": "n", "micro": `\mu`, "milli": "m", "centi": "c", "deci": "d", "deca": "da", "hecto": "h", "kilo": "k", "mega": "M", "giga": "G", "tera": "T", "peta": "P",
}

// 受控字面单位白名单：仅收录明确无歧义的国际/工程/理化单位符号，绝不接受任意未知单字母（如 \qty{1}{x}）。
var literalUnits = map[string]string{
	"m": `\mathrm{m}`, "km": `\mathrm{km}`, "cm": `\mathrm{cm}`, "mm": `\mathrm{mm}`, "um": `\mu\mathrm{m}`, "µm": `\mu\mathrm{m}`, "μm": `\mu\mathrm{m}`, "nm": `\mathrm{nm}`, "pm": `\mathrm{pm}`, "fm": `\mathrm{fm}`,
	"Å": `\text{\AA}`, "A": `\mathrm{A}`, "mA": `\mathrm{mA}`, "uA": `\mu\mathrm{A}`, "µA": `\mu\mathrm{A}`, "μA": `\mu\mathrm{A}`, "nA": `\mathrm{nA}`, "kA": `\mathrm{kA}`,
	"s": `\mathrm{s}`, "ms": `\mathrm{ms}`, "us": `\mu\mathrm{s}`, "µs": `\mu\mathrm{s}`, "μs": `\mu\mathrm{s}`, "ns": `\mathrm{ns}`, "ps": `\mathrm{ps}`, "fs": `\mathrm{fs}`, "min": `\mathrm{min}`, "h": `\mathrm{h}`,
	"g": `\mathrm{g}`, "kg": `\mathrm{kg}`, "mg": `\mathrm{mg}`, "ug": `\mu\mathrm{g}`, "µg": `\mu\mathrm{g}`, "μg": `\mu\mathrm{g}`, "ng": `\mathrm{ng}`, "Mg": `\mathrm{Mg}`,
	"L": `\mathrm{L}`, "mL": `\mathrm{mL}`, "uL": `\mu\mathrm{L}`, "µL": `\mu\mathrm{L}`, "μL": `\mu\mathrm{L}`,
	"mol": `\mathrm{mol}`, "mmol": `\mathrm{mmol}`, "umol": `\mu\mathrm{mol}`, "µmol": `\mu\mathrm{mol}`, "μmol": `\mu\mathrm{mol}`,
	"M": `\mathrm{M}`, "mM": `\mathrm{mM}`, "uM": `\mu\mathrm{M}`, "µM": `\mu\mathrm{M}`, "μM": `\mu\mathrm{M}`, "nM": `\mathrm{nM}`, "pM": `\mathrm{pM}`,
	"K": `\mathrm{K}`, "°C": `{}^{\circ}\mathrm{C}`, "°F": `{}^{\circ}\mathrm{F}`, "°": `{}^{\circ}`,
	"Hz": `\mathrm{Hz}`, "kHz": `\mathrm{kHz}`, "MHz": `\mathrm{MHz}`, "GHz": `\mathrm{GHz}`, "THz": `\mathrm{THz}`,
	"N": `\mathrm{N}`, "kN": `\mathrm{kN}`, "Pa": `\mathrm{Pa}`, "kPa": `\mathrm{kPa}`, "MPa": `\mathrm{MPa}`, "GPa": `\mathrm{GPa}`, "bar": `\mathrm{bar}`, "atm": `\mathrm{atm}`,
	"J": `\mathrm{J}`, "kJ": `\mathrm{kJ}`, "MJ": `\mathrm{MJ}`, "eV": `\mathrm{eV}`, "meV": `\mathrm{meV}`, "keV": `\mathrm{keV}`, "MeV": `\mathrm{MeV}`, "GeV": `\mathrm{GeV}`, "TeV": `\mathrm{TeV}`,
	"W": `\mathrm{W}`, "mW": `\mathrm{mW}`, "kW": `\mathrm{kW}`, "MW": `\mathrm{MW}`, "GW": `\mathrm{GW}`, "Wh": `\mathrm{Wh}`, "kWh": `\mathrm{kWh}`, "MWh": `\mathrm{MWh}`,
	"V": `\mathrm{V}`, "mV": `\mathrm{mV}`, "kV": `\mathrm{kV}`, "MV": `\mathrm{MV}`, "VA": `\mathrm{VA}`, "kVA": `\mathrm{kVA}`, "MVA": `\mathrm{MVA}`,
	"F": `\mathrm{F}`, "mF": `\mathrm{mF}`, "uF": `\mu\mathrm{F}`, "nF": `\mathrm{nF}`, "pF": `\mathrm{pF}`,
	"H": `\mathrm{H}`, "mH": `\mathrm{mH}`, "uH": `\mu\mathrm{H}`, "T": `\mathrm{T}`, "mT": `\mathrm{mT}`, "G": `\mathrm{G}`,
	"C": `\mathrm{C}`, "S": `\mathrm{S}`, "mS": `\mathrm{mS}`, "rad": `\mathrm{rad}`, "sr": `\mathrm{sr}`,
	"dB": `\mathrm{dB}`, "dBm": `\mathrm{dBm}`, "dBi": `\mathrm{dBi}`, "rpm": `\mathrm{rpm}`, "ppm": `\mathrm{ppm}`, "ppb": `\mathrm{ppb}`,
	"%": `\%`, "wt%": `\mathrm{wt}\%`, "at%": `\mathrm{at}\%`, "vol%": `\mathrm{vol}\%`, "p.u.": `\mathrm{p.u.}`,
	"Da": `\mathrm{Da}`, "kDa": `\mathrm{kDa}`, "Ω": `\Omega`, "kΩ": `\mathrm{k}\Omega`, "MΩ": `\mathrm{M}\Omega`,
	"GB": `\mathrm{GB}`, "MB": `\mathrm{MB}`, "KB": `\mathrm{KB}`, "TB": `\mathrm{TB}`, "FLOPs": `\mathrm{FLOPs}`,
}

// prefixableLiteralUnits 允许与 SI 前缀命令（如 \micro、\milli）组合的无前缀基础字面单位白名单；
// 严格排除已带前缀单位（km、mm、kg、MHz 等）与不可加前缀单位（%、°C、Å、dB 等）。
var prefixableLiteralUnits = map[string]string{
	"m": `\mathrm{m}`, "A": `\mathrm{A}`, "s": `\mathrm{s}`, "g": `\mathrm{g}`,
	"L": `\mathrm{L}`, "mol": `\mathrm{mol}`, "M": `\mathrm{M}`, "K": `\mathrm{K}`,
	"Hz": `\mathrm{Hz}`, "N": `\mathrm{N}`, "Pa": `\mathrm{Pa}`, "bar": `\mathrm{bar}`,
	"J": `\mathrm{J}`, "eV": `\mathrm{eV}`, "W": `\mathrm{W}`, "Wh": `\mathrm{Wh}`,
	"V": `\mathrm{V}`, "VA": `\mathrm{VA}`, "F": `\mathrm{F}`, "H": `\mathrm{H}`,
	"T": `\mathrm{T}`, "G": `\mathrm{G}`, "C": `\mathrm{C}`, "S": `\mathrm{S}`,
	"rad": `\mathrm{rad}`, "sr": `\mathrm{sr}`, "Da": `\mathrm{Da}`, "Ω": `\Omega`,
	"B": `\mathrm{B}`,
}

var literalUnitFactorRe = regexp.MustCompile(`^([A-Za-z°µμÅΩ%.]+)(?:\^(?:\{(-?[1-4])\}|(-?[1-4]))|(-[1-4]|[2-4]))?$`)

// literalUnitExpression 按受控字面单位白名单解析复合单位，最多允许单个 '/' 划分分子与分母，绝不猜测未知单字母。
func literalUnitExpression(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsRune(s, '\\') {
		return ""
	}
	// 支持最多一个 '/' 划分分子与分母（如 m/s、mg/kg、kJ/mol、g/cm^3）
	slashParts := strings.Split(s, "/")
	if len(slashParts) > 2 {
		return ""
	}
	renderGroup := func(grp string, invert bool) ([]string, bool) {
		fields := strings.Fields(strings.ReplaceAll(grp, "·", " "))
		if len(fields) == 0 {
			return nil, false
		}
		out := make([]string, 0, len(fields))
		for _, f := range fields {
			m := literalUnitFactorRe.FindStringSubmatch(f)
			if m == nil {
				return nil, false
			}
			base, ok := literalUnits[m[1]]
			if !ok {
				return nil, false
			}
			exp := m[2]
			if exp == "" {
				exp = m[3]
			}
			if exp == "" {
				exp = m[4]
			}
			if invert {
				if exp == "" {
					exp = "-1"
				} else if strings.HasPrefix(exp, "-") {
					exp = exp[1:]
				} else {
					exp = "-" + exp
				}
			}
			if exp != "" && exp != "1" {
				out = append(out, "{"+base+"}^{"+exp+"}")
			} else {
				out = append(out, base)
			}
		}
		return out, true
	}
	num, ok := renderGroup(slashParts[0], false)
	if !ok {
		return ""
	}
	if len(slashParts) == 2 {
		den, ok := renderGroup(slashParts[1], true)
		if !ok {
			return ""
		}
		num = append(num, den...)
	}
	return strings.Join(num, `\,`)
}

// Parse command units with explicit per, squared and cubed, or strictly
// whitelisted literal units (e.g. MHz, dBm, MPa, kJ/mol). Never guess unknown letters.
func unitExpression(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if s[0] != '\\' {
		return literalUnitExpression(s)
	}
	var parts []string
	prefix := ""
	per, negative, hasDenom := false, false, false
	for len(s) > 0 {
		if s[0] != '\\' {
			// 支持常见「命令前缀 + 无前缀基础字面单位」混写，如 \SI{60}{\micro m}、\SI{10}{\milli s}
			if prefix != "" {
				j := 0
				for j < len(s) && s[j] != ' ' && s[j] != '\t' && s[j] != '\r' && s[j] != '\n' && s[j] != '\\' && s[j] != '/' {
					j++
				}
				litTok := s[:j]
				if lit, ok := prefixableLiteralUnits[litTok]; ok {
					if hasDenom && !per {
						return ""
					}
					s = strings.TrimLeft(s[j:], " \r\n\t")
					negative, per = per, false
					hasDenom = hasDenom || negative
					if prefix[0] != '\\' {
						prefix = `\mathrm{` + prefix + "}"
					}
					u := prefix + lit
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
					continue
				}
			}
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
		if prefix != "" && (name == "kilogram" || name == "percent" || name == "degreeCelsius" || name == "angstrom" || name == "degree") {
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
