// source_damage.go — 导出前检测上游 PDF 解析与公式清洗遗留的可见损伤（U+FFFD、PUA、C0/DEL/C1 控制符与损坏公式），
// 仅输出节/表/行等隐私安全位置线索与结构化诊断计数，绝不泄漏原文正文内容或本地路径。
package export

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

type sourceDamageSummary struct {
	ReplacementCount int
	PUACount         int
	CtrlCount        int
	ProseGlyphCount  int
	MathGlyphCount   int
	CoordSamples     []string
	CoordRunes       map[rune]bool
}

var safeEqTagRe = regexp.MustCompile(`\\tag\*?\s*\{\s*([A-Za-z0-9._-]{1,16})\s*\}`)

func isPUARune(r rune) bool {
	return (r >= 0xE000 && r <= 0xF8FF) ||
		(r >= 0xF0000 && r <= 0xFFFFD) ||
		(r >= 0x100000 && r <= 0x10FFFD)
}

type mdLineTracker struct {
	lineStarts []int
	secAtLine  []int
	tblAtLine  []int
}

func buildMDLineTracker(md string) mdLineTracker {
	tr := mdLineTracker{}
	lines := strings.SplitAfter(md, "\n")
	if len(lines) == 0 {
		return tr
	}
	tr.lineStarts = make([]int, len(lines))
	tr.secAtLine = make([]int, len(lines))
	tr.tblAtLine = make([]int, len(lines))

	offset := 0
	secIdx := 0
	tblIdx := 0
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	inTable := false

	for i, rawLine := range lines {
		tr.lineStarts[i] = offset
		offset += len(rawLine)
		trimmed := strings.TrimSpace(rawLine)

		// 围栏识别：不统计围栏内的 # 注释标题或管道符
		if !inFence {
			if fc, fl, ok := matchFenceOpen(trimmed); ok {
				inFence = true
				fenceChar = fc
				fenceLen = fl
				inTable = false
				tr.secAtLine[i] = secIdx
				continue
			}
		} else {
			if matchFenceClose(trimmed, fenceChar, fenceLen) {
				inFence = false
			}
			tr.secAtLine[i] = secIdx
			continue
		}

		if strings.HasPrefix(trimmed, "#") && isATXHeadingLine(trimmed) {
			secIdx++
			inTable = false
		}
		if strings.HasPrefix(trimmed, "|") && strings.Contains(trimmed[1:], "|") {
			if !inTable {
				tblIdx++
				inTable = true
			}
			tr.tblAtLine[i] = tblIdx
		} else {
			inTable = false
		}
		tr.secAtLine[i] = secIdx
	}
	return tr
}

func matchFenceOpen(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, false
	}
	fc := trimmed[0]
	n := 0
	for n < len(trimmed) && trimmed[n] == fc {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if fc == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return fc, n, true
}

func matchFenceClose(trimmed string, fc byte, minLen int) bool {
	if len(trimmed) < minLen || trimmed[0] != fc {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == fc {
		n++
	}
	return n >= minLen && strings.TrimSpace(trimmed[n:]) == ""
}

func isATXHeadingLine(trimmed string) bool {
	i := 0
	for i < len(trimmed) && trimmed[i] == '#' {
		i++
	}
	return i >= 1 && i <= 6 && i < len(trimmed) && (trimmed[i] == ' ' || trimmed[i] == '\t')
}

func (tr mdLineTracker) coordAtOffset(off int) string {
	if len(tr.lineStarts) == 0 {
		return "行 1"
	}
	lo, hi := 0, len(tr.lineStarts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if tr.lineStarts[mid] <= off {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	lineNo := lo + 1
	sec := tr.secAtLine[lo]
	tbl := tr.tblAtLine[lo]
	switch {
	case tbl > 0 && sec > 0:
		return fmt.Sprintf("第 %d 节/表 %d 行 %d", sec, tbl, lineNo)
	case tbl > 0:
		return fmt.Sprintf("表 %d 行 %d", tbl, lineNo)
	case sec > 0:
		return fmt.Sprintf("第 %d 节 行 %d", sec, lineNo)
	default:
		return fmt.Sprintf("行 %d", lineNo)
	}
}

// isControlDamageRune 报告码点是否为异常控制符（非空白 C0、DEL 0x7F 或 C1 0x80–0x9F），
// 与 repair.controlchars 的清理范围保持一致。
func isControlDamageRune(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n' && r != '\r') ||
		r == 0x7F ||
		(r >= 0x80 && r <= 0x9F)
}

// hasPotentialSourceDamage 零分配快路径：全篇不含 U+FFFD、异常控制符（非空白 C0/DEL/C1）或 PUA 私用区码位时直接跳过完整扫描。
func hasPotentialSourceDamage(md string) bool {
	for i := 0; i < len(md); {
		b := md[i]
		if b < 0x80 {
			if (b < 0x20 && b != '\t' && b != '\n' && b != '\r') || b == 0x7F {
				return true
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(md[i:])
		if r == '\uFFFD' ||
			isControlDamageRune(r) ||
			(r >= 0xE000 && r <= 0xF8FF) ||
			(r >= 0xF0000 && r <= 0xFFFFD) ||
			(r >= 0x100000 && r <= 0x10FFFD) {
			return true
		}
		i += sz
	}
	return false
}

// inspectUpstreamSourceDamage 扫描 Markdown 中的上游 PDF/OCR 损伤（U+FFFD、PUA、残余 C0/DEL/C1 控制符），
// 仅产出隐私安全的结构化坐标（节号/表号/行号与码位），绝不记录原文句子、路径或 URL；
// 同时区分正文与数学区字形损伤，供自研引擎与字形覆盖核对联动去重与补缺。
func inspectUpstreamSourceDamage(md string) sourceDamageSummary {
	var out sourceDamageSummary
	if md == "" || !hasPotentialSourceDamage(md) {
		return out
	}
	tr := buildMDLineTracker(md)
	seenCoords := map[string]bool{}
	addSample := func(off int, r rune, trackGlyph bool, label string) {
		if len(out.CoordSamples) >= 6 {
			return
		}
		key := fmt.Sprintf("%s:%s", label, tr.coordAtOffset(off))
		if seenCoords[key] {
			return
		}
		seenCoords[key] = true
		out.CoordSamples = append(out.CoordSamples, fmt.Sprintf("%s(%s)", tr.coordAtOffset(off), label))
		if trackGlyph {
			if out.CoordRunes == nil {
				out.CoordRunes = map[rune]bool{}
			}
			out.CoordRunes[r] = true
		}
	}

	// 跳过所有代码块（含围栏代码与行内反引号），防止正常代码常量被误报；同时记录数学区间。
	spans := repair.MarkdownSpans(md)
	codeRanges := make([][2]int, 0, 8)
	mathRanges := make([][2]int, 0, 8)
	for _, sp := range spans {
		switch sp.Kind {
		case repair.CodeSpan:
			codeRanges = append(codeRanges, [2]int{sp.Start, sp.End})
		case repair.InlineMath, repair.DisplayMath:
			mathRanges = append(mathRanges, [2]int{sp.Start, sp.End})
		}
	}
	ci, mi := 0, 0
	inMathAt := func(pos int) bool {
		for mi < len(mathRanges) && pos >= mathRanges[mi][1] {
			mi++
		}
		return mi < len(mathRanges) && pos >= mathRanges[mi][0] && pos < mathRanges[mi][1]
	}
	for off := 0; off < len(md); {
		for ci < len(codeRanges) && off >= codeRanges[ci][1] {
			ci++
		}
		if ci < len(codeRanges) && off >= codeRanges[ci][0] && off < codeRanges[ci][1] {
			off = codeRanges[ci][1]
			continue
		}
		r, sz := utf8.DecodeRuneInString(md[off:])
		switch {
		case r == utf8.RuneError && sz == 1:
			// 非法 UTF-8 字节亦按替换符损伤计入
			out.ReplacementCount++
			if inMathAt(off) {
				out.MathGlyphCount++
			} else {
				out.ProseGlyphCount++
			}
			addSample(off, '\uFFFD', true, "非法字节")
		case r == '\uFFFD':
			out.ReplacementCount++
			if inMathAt(off) {
				out.MathGlyphCount++
			} else {
				out.ProseGlyphCount++
			}
			addSample(off, r, true, "U+FFFD")
		case isPUARune(r):
			out.PUACount++
			if inMathAt(off) {
				out.MathGlyphCount++
			} else {
				out.ProseGlyphCount++
			}
			addSample(off, r, true, fmt.Sprintf("PUA U+%04X", r))
		case isControlDamageRune(r):
			out.CtrlCount++
			addSample(off, r, false, fmt.Sprintf("控制符 U+%04X", r))
		}
		off += sz
	}
	return out
}

// applySourceDamageDiagnostics 检查并将来源字形/控制符坐标写入日志与诊断报告，并返回摘要供自研导出收尾联动。
func applySourceDamageDiagnostics(md string, report *ExportReport, warn func(string)) sourceDamageSummary {
	dmg := inspectUpstreamSourceDamage(md)
	totalGlyph := dmg.ReplacementCount + dmg.PUACount
	if totalGlyph+dmg.CtrlCount == 0 {
		return dmg
	}
	var parts []string
	if dmg.ReplacementCount > 0 {
		parts = append(parts, fmt.Sprintf("字符缺失 U+FFFD ×%d", dmg.ReplacementCount))
	}
	if dmg.PUACount > 0 {
		parts = append(parts, fmt.Sprintf("私用区字符 ×%d", dmg.PUACount))
	}
	if dmg.CtrlCount > 0 {
		parts = append(parts, fmt.Sprintf("残余控制符 ×%d", dmg.CtrlCount))
	}
	if warn != nil {
		msg := fmt.Sprintf("上游 PDF 解析来源损伤（%s），请对照原 PDF 对应位置：%s",
			strings.Join(parts, "、"), strings.Join(dmg.CoordSamples, "；"))
		warn(msg)
	}
	// 非自研导出在此直接补齐结构化 missing_glyphs 诊断；自研导出延后与字体覆检在 recordTypstPreCompileDiagnostics 中合并。
	if report != nil && report.Engine != EngineTypst && totalGlyph > 0 {
		report.AddDiagnostic(ContentDiagnostic{
			Code:     "missing_glyphs",
			Severity: "warning",
			Count:    totalGlyph,
			Summary:  fmt.Sprintf("发现 %d 处字形缺失", totalGlyph),
		})
	}
	return dmg
}

// findGlyphSampleCoords 在正文 Markdown 中定位缺字样例的首次出现坐标（跳过代码块与数学公式区，
// 与自研排版字体覆盖核对的正文范围保持一致；忽略无效单字节错误与空白，放行合法 3 字节 U+FFFD）。
func findGlyphSampleCoords(md string, samples []string) []string {
	if len(samples) == 0 || md == "" {
		return nil
	}
	var targets []rune
	for _, s := range samples {
		r, sz := utf8.DecodeRuneInString(s)
		if !(r == utf8.RuneError && sz <= 1) && !unicode.IsSpace(r) {
			targets = append(targets, r)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	spans := repair.MarkdownSpans(md)
	skipRanges := make([][2]int, 0, len(spans))
	for _, sp := range spans {
		if sp.Kind == repair.CodeSpan || sp.Kind == repair.InlineMath || sp.Kind == repair.DisplayMath {
			skipRanges = append(skipRanges, [2]int{sp.Start, sp.End})
		}
	}
	tr := buildMDLineTracker(md)
	seen := map[string]bool{}
	var out []string
	si := 0
	for off := 0; off < len(md); {
		for si < len(skipRanges) && off >= skipRanges[si][1] {
			si++
		}
		if si < len(skipRanges) && off >= skipRanges[si][0] && off < skipRanges[si][1] {
			off = skipRanges[si][1]
			continue
		}
		r, sz := utf8.DecodeRuneInString(md[off:])
		for _, tgt := range targets {
			if r != tgt {
				continue
			}
			loc := fmt.Sprintf("%s(U+%04X)", tr.coordAtOffset(off), r)
			if !seen[loc] {
				seen[loc] = true
				out = append(out, loc)
				if len(out) >= 6 {
					return out
				}
			}
			break
		}
		off += sz
	}
	return out
}

// warnFormulaDamageCoords 在存在失败公式时扫描带残余损伤语法的数学公式并输出位置线索。
func warnFormulaDamageCoords(md string, warn func(string)) {
	if warn == nil || md == "" {
		return
	}
	doc := render.Parse(md, render.Options{})
	tr := buildMDLineTracker(md)
	var coords []string
	seen := map[string]bool{}
	for _, sp := range repair.MarkdownSpans(md) {
		raw := md[sp.Start:sp.End]
		if !render.IsMathSpan(raw) {
			continue
		}
		if strings.ContainsRune(raw, '\n') && strings.ContainsRune(raw, '>') {
			raw = stripBlockquoteContinuations(raw)
		}
		_, tex := doc.TeXNoStats(raw)
		if !render.HasResidualFormulaDamage(tex) {
			continue
		}
		loc := tr.coordAtOffset(sp.Start)
		if m := safeEqTagRe.FindStringSubmatch(tex); m != nil {
			loc = fmt.Sprintf("%s(\\tag %s)", loc, m[1])
		}
		if !seen[loc] {
			seen[loc] = true
			coords = append(coords, loc)
			if len(coords) >= 6 {
				break
			}
		}
	}
	if len(coords) > 0 {
		warn(fmt.Sprintf("异常公式位置线索：%s（请对照原 PDF 对应公式）", strings.Join(coords, "；")))
	}
}

// stripBlockquoteContinuations 剥离多行引用块公式续行中的 "> " 前缀，避免影响后续 TeX 语法检查。
func stripBlockquoteContinuations(raw string) string {
	lines := strings.Split(raw, "\n")
	for i := 1; i < len(lines); i++ {
		ln := lines[i]
		j := 0
		for j < len(ln) {
			k := j
			for k < len(ln) && ln[k] == ' ' && k-j < 3 {
				k++
			}
			if k < len(ln) && ln[k] == '>' {
				j = k + 1
				if j < len(ln) && (ln[j] == ' ' || ln[j] == '\t') {
					j++
				}
				continue
			}
			break
		}
		lines[i] = ln[j:]
	}
	return strings.Join(lines, "\n")
}
