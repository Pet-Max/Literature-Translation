package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Protect standalone measurements, statistical expressions, crystallographic
// uncertainties, and unambiguous specimen/nuclide IDs, never running prose.
// Any cell containing ordinary natural-language words remains unfrozen for LLM translation.

const (
	// 单个数字（支持前导正负号/Unicode 减号、千分位/小数点、前导小数点 .086、
	// 科学计数法、括号不确定度 0.0093(4)、百分/千分/度及紧随显著性星标 *†‡§¶#）
	numCore = `[+−–-]?(?:[0-9]+(?:[.,][0-9]+)*|\.[0-9]+)(?:[eE][+−–-]?[0-9]+)?(?:\([0-9]+\))?(?: ?[%‰°])?`
	sigMark = `[*†‡§¶#]{0,4}`
	numAtom = numCore + sigMark
	// 严格受控的纯理化/工程/医学/模型规模常用符号单位白名单（禁止泛化匹配普通英文词）
	unitToken = `(?:Å3|Å2|Å|°C|°F|°|eV|keV|MeV|GeV|TeV|nm|µm|μm|um|mm-1|mm|cm-1|cm3|cm2|cm|km|Hz|kHz|MHz|GHz|THz|Pa|kPa|MPa|GPa|mV|kV|MV|V|µA|μA|mA|kA|A|mW|kW|MW|GW|W|kJ|MJ|J|mol|mmol|µmol|μmol|kg|mg|µg|μg|ng|g|mL|µL|μL|L|ms|µs|μs|ns|ps|fs|dBm|dBi|dB|ppm|ppb|rpm|kWh|MWh|mM|µM|μM|nM|pM|wt%|at%|vol%|bar|atm|p\.u\.|Mg/m3|g/cm3|g/cm³|m/s2|m/s|km/h|mg/kg|mL/min|GB/s|TB/s|ms/step|FLOPs|tokens/s|/(?:min|s|h|cm|m)|[KMBT]|×)`
)

var (
	// 1. 现有兼容：单数值（含显著性星标/双标 p 值粘连如 0.027*0.002†）或纯大写编号（如 ID002）
	tableNumOrIDRe = regexp.MustCompile(`^(?:` + numAtom + `(?:` + numAtom + `)?|[A-Z][A-Z0-9._-]*[0-9][A-Z0-9._-]*)$`)
	// 2. 括号/方括号包裹的标准误或统计值：(0.082)、[0.014]、(-0.284)***
	tableParenNumRe = regexp.MustCompile(`^(?:\(\s*` + numAtom + `\s*\)|\[\s*` + numAtom + `\s*\])` + sigMark + `$`)
	// 3. 均值 ± 标准差 / 纯数值区间：48.7 ± 8.9、0.70–0.96、25.6 to 36.6
	tablePMOrRangeRe = regexp.MustCompile(`^` + numAtom + `\s*(?:±|\+/-|[–—-]|to)\s*` + numAtom + `$`)
	// 4. 数值 + 括号内单数/±/区间（覆盖回归系数+标准误 -0.284(0.272)、计数比例 2 (3.9)、
	//    消融表 7.54 (7.72±0.16)、临床 IQR/CI 31.5 [25.6 to 36.6] 与 0.82 (0.70–0.96)）
	tableNumWithBracketRe = regexp.MustCompile(`^` + numAtom + `\s*(?:\(\s*` + numAtom + `(?:\s*(?:±|\+/-|[–—,-]|to)\s*` + numAtom + `)?\s*\)|\[\s*` + numAtom + `(?:\s*(?:±|\+/-|[–—,-]|to)\s*` + numAtom + `)?\s*\])` + sigMark + `$`)
	// 5. 纯数值分数/多段比值/倒数区间：6/6、12/45、1014 / 0 / 61、52.0/28.0/44.5、1/(449-128)
	tableFractionRe = regexp.MustCompile(`^(?:` + numCore + `(?:\s*/\s*` + numCore + `){1,5}|` + numCore + `\s*/\s*\(\s*` + numCore + `\s*[–—-]\s*` + numCore + `\s*\))$`)
	// 6. 统计检验量、短符号等式与独立比较式：p < 0.001、\< 0.001、G = 175、K/n = 0.001、R2 = 0.89
	tableStatExprRe = regexp.MustCompile(`^(?:(?:(?:[a-zA-ZαβγδεζηθικλμνξπρστυφχψωΔΣΩ](?:/[a-zA-Z])?|R2|R²|df|HR|OR|RR|SE|SD|CI)\s*(?:\\?[<>]|[=≤≥≠]|<=|>=))|(?:\\?[<>]|[≤≥≠]|<=|>=))\s*` + numAtom + `$`)
	// 7. 数值 + 严格白名单科学/规模/速率单位：100(2) K、125.0M、7B、1/min、780.5(3) Å3、2.980 Mg/m3
	tableNumWithUnitRe = regexp.MustCompile(`^` + numAtom + `(?:\s*(?:±|[–—-])\s*` + numAtom + `)?\s*` + unitToken + `$`)
	// 7b. 带空格的独立精密时间物理量（须含小数/科学记数/不确定度或±，放过 "5 h" / "20s" 等可读时长）
	tablePrecTimeRe = regexp.MustCompile(`^` + numAtom + `(?:\s*(?:±|[–—-])\s*` + numAtom + `)?\s+(?:min|s|h)$`)
	// 8. 精确大小写核素/周期表编码（如 3Li、19K、13C），仅认 118 种 IUPAC 元素符号，不误伤 1st/2nd/3rd/4th
	tableNuclideRe = regexp.MustCompile(`^[0-9]{1,3}([A-Z][a-z]?)$`)
	// 9. 纯数值逗号/空格多列元组（如 XRD 衍射峰 7.52, 10.56 与多列拼格 4.63 176.12 26.289；空格序列须含小数/正负号/指数，零自然语言词）
	tableNumListRe  = regexp.MustCompile(`^` + numAtom + `(?:\s*,\s*` + numAtom + `){1,24}$`)
	tableNumTupleRe = regexp.MustCompile(`^` + numAtom + `(?:\s+` + numAtom + `){1,15}$`)
)

const iupacElements = " H He Li Be B C N O F Ne Na Mg Al Si P S Cl Ar K Ca Sc Ti V Cr Mn Fe Co Ni Cu Zn Ga Ge As Se Br Kr Rb Sr Y Zr Nb Mo Tc Ru Rh Pd Ag Cd In Sn Sb Te I Xe Cs Ba La Ce Pr Nd Pm Sm Eu Gd Tb Dy Ho Er Tm Yb Lu Hf Ta W Re Os Ir Pt Au Hg Tl Pb Bi Po At Rn Fr Ra Ac Th Pa U Np Pu Am Cm Bk Cf Es Fm Md No Lr Rf Db Sg Bh Hs Mt Ds Rg Cn Nh Fl Mc Lv Ts Og "

func isProtectedTableLiteral(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	if tableNumListRe.MatchString(s) {
		return true
	}
	if tableNumTupleRe.MatchString(s) && strings.ContainsAny(s, ".eE+−–-±%‰°(") {
		return true
	}
	if len(s) > 64 {
		return false
	}
	if tableNumOrIDRe.MatchString(s) ||
		tableParenNumRe.MatchString(s) ||
		tablePMOrRangeRe.MatchString(s) ||
		tableNumWithBracketRe.MatchString(s) ||
		tableFractionRe.MatchString(s) ||
		tableStatExprRe.MatchString(s) ||
		tableNumWithUnitRe.MatchString(s) ||
		(tablePrecTimeRe.MatchString(s) && strings.ContainsAny(s, ".eE±(")) {
		return true
	}
	if m := tableNuclideRe.FindStringSubmatch(s); m != nil {
		return strings.Contains(iupacElements, " "+m[1]+" ")
	}
	return false
}

// visibleTableSegments 按占位符（冻结态）或已保护区间（恢复态）切分单元格内的可见文本段，
// 避免公式/占位符两侧空格微调触发误拒，同时在冻结态与恢复态一致捕获数值篡改。
func visibleTableSegments(cell string) []string {
	var segs []string
	appendTrimmed := func(s string) {
		if t := strings.TrimSpace(s); t != "" {
			segs = append(segs, t)
		}
	}
	if strings.Contains(cell, "⟦F") {
		last := 0
		for _, loc := range PlaceholderRE.FindAllStringIndex(cell, -1) {
			appendTrimmed(cell[last:loc[0]])
			last = loc[1]
		}
		appendTrimmed(cell[last:])
		return segs
	}
	if strings.ContainsAny(cell, "$\\\x60!<[") {
		last := 0
		for _, r := range regions(cell) {
			if r.start > last {
				appendTrimmed(cell[last:r.start])
			}
			if r.end > last {
				last = r.end
			}
		}
		appendTrimmed(cell[last:])
		return segs
	}
	appendTrimmed(cell)
	return segs
}

// Preserve byte offsets so row markers never hide an empty cell or get
// mistaken for the measurement inside that cell.
func visibleTableText(cell string) string {
	return strings.Join(visibleTableSegments(cell), " ")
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
			freezeSeg := func(segStart, segEnd int) {
				rawSeg := cell[segStart:segEnd]
				lit := strings.TrimSpace(rawSeg)
				if !isProtectedTableLiteral(lit) {
					return
				}
				rel := strings.Index(rawSeg, lit)
				if rel < 0 {
					return
				}
				start := offset + segStart + rel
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
			segPos := 0
			for _, loc := range PlaceholderRE.FindAllStringIndex(cell, -1) {
				freezeSeg(segPos, loc[0])
				segPos = loc[1]
			}
			freezeSeg(segPos, len(cell))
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
	segsA, segsB := visibleTableSegments(a), visibleTableSegments(b)
	if len(segsA) == 0 && len(segsB) == 0 {
		return false
	}
	if (len(segsA) == 0) != (len(segsB) == 0) {
		return true
	}
	if len(segsA) != len(segsB) {
		for _, s := range segsA {
			if isProtectedTableLiteral(s) {
				return true
			}
		}
		for _, s := range segsB {
			if isProtectedTableLiteral(s) {
				return true
			}
		}
		return false
	}
	for i := range segsA {
		if segsA[i] != segsB[i] && (isProtectedTableLiteral(segsA[i]) || isProtectedTableLiteral(segsB[i])) {
			return true
		}
	}
	return false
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
