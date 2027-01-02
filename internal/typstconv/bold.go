package typstconv

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
	"golang.org/x/image/font/sfnt"
)

// FontDecision 记录字体堆栈里某个字体族的粗体能力核查结果，供诊断与报告使用。
type FontDecision struct {
	Family          string `json:"family"`
	IdentityMatched bool   `json:"identity_matched"`
	HasBold         bool   `json:"has_bold"`
	BoldVerified    bool   `json:"bold_verified"`
	EngineVerified  bool   `json:"engine_verified"`
	EngineBold      bool   `json:"engine_bold,omitempty"`
	EngineEvidence  string `json:"engine_evidence,omitempty"`
	Weight          int    `json:"weight,omitempty"`
	VariableWght    string `json:"variable_wght,omitempty"`
	Reason          string `json:"reason"`
}

// FontFace 描述 Typst 字体堆栈里的单个字体族及其常规体/粗体字形覆盖、身份匹配与引擎核验证据。
type FontFace struct {
	Family            string
	CandidateFamilies []string // 从 SFNT name 表读出的候选族名（typographic family / family）
	IdentityMatched   bool
	HasBold           bool
	BoldVerified      bool // SFNT 元数据已核验（静态字重或可变轴范围）
	EngineVerified    bool // Typst 引擎（typst fonts --variants）已核验实际可见字重
	EngineBold        bool // Typst 引擎确认存在可用的 Normal Weight >= 700 变体
	EngineEvidence    string
	Weight            int
	WghtMin           float64
	WghtMax           float64
	HasVarWght        bool
	Reason            string
	CoversRegular     func(r rune) bool // 常规体字形覆盖（用于正文缺字统计及确定由哪一族承载该字素）
	CoversBold        func(r rune) bool // 粗体字形覆盖（仅在真粗体存在时用于校验粗体文件是否缺字）
	Covers            func(r rune) bool // 兼容旧测试的覆盖钩子；未单独设置 CoversRegular/CoversBold 时回退使用
}

func (f FontFace) coversRegular(r rune) bool {
	if isPUARune(r) {
		return false
	}
	if f.CoversRegular != nil {
		return f.CoversRegular(r)
	}
	if f.Covers != nil {
		return f.Covers(r)
	}
	return false
}

func (f FontFace) coversBold(r rune) bool {
	if isPUARune(r) {
		return false
	}
	if f.CoversBold != nil {
		return f.CoversBold(r)
	}
	if f.Covers != nil {
		return f.Covers(r)
	}
	return false
}

// ApplyEngineEvidence 结合 Typst 引擎实际列举出的变体信息修正粗体判定结论。
func (f *FontFace) ApplyEngineEvidence(engineBold bool, evidence string) {
	if f == nil {
		return
	}
	f.EngineVerified = true
	f.EngineBold = engineBold
	f.EngineEvidence = evidence
	if !f.IdentityMatched {
		return
	}
	if f.HasBold && !engineBold {
		f.HasBold = false
		f.BoldVerified = true
		f.Reason = fmt.Sprintf("SFNT 声明含粗体但引擎未提供可用粗体变体（%s），启用描边模拟", evidence)
	} else if f.HasBold && engineBold {
		f.BoldVerified = true
		if evidence != "" {
			f.Reason = fmt.Sprintf("%s；引擎核验：%s", f.Reason, evidence)
		}
	}
}

// FontStack 是按优先级排列的 Typst 字体堆栈。
type FontStack struct {
	Faces []FontFace
}

// Families 返回用于 Typst #set text(font: (...)) 的字体族名列表。
func (s *FontStack) Families() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.Faces))
	for _, f := range s.Faces {
		if f.Family != "" {
			out = append(out, f.Family)
		}
	}
	return out
}

// Decisions 返回该字体堆栈中各字体族的粗体核查结论。
func (s *FontStack) Decisions() []FontDecision {
	if s == nil {
		return nil
	}
	out := make([]FontDecision, 0, len(s.Faces))
	for _, f := range s.Faces {
		varWght := ""
		if f.HasVarWght {
			varWght = fmt.Sprintf("%.0f..%.0f", f.WghtMin, f.WghtMax)
		}
		out = append(out, FontDecision{
			Family:          f.Family,
			IdentityMatched: f.IdentityMatched,
			HasBold:         f.HasBold,
			BoldVerified:    f.BoldVerified,
			EngineVerified:  f.EngineVerified,
			EngineBold:      f.EngineBold,
			EngineEvidence:  f.EngineEvidence,
			Weight:          f.Weight,
			VariableWght:    varWght,
			Reason:          f.Reason,
		})
	}
	return out
}

// HasVerifiedCoverage 报告字体堆栈是否至少包含一个已完成常规体字形覆盖核查的字体。
func (s *FontStack) HasVerifiedCoverage() bool {
	if s == nil {
		return false
	}
	for _, f := range s.Faces {
		if f.BoldVerified && (f.CoversRegular != nil || f.Covers != nil) {
			return true
		}
	}
	return false
}

// CoversRune 检查堆栈里任一已完成覆盖分析的常规体字体是否覆盖指定码点（私用区码点恒返回 false）。
func (s *FontStack) CoversRune(r rune) bool {
	if s == nil || isPUARune(r) {
		return false
	}
	for _, f := range s.Faces {
		if f.CoversRegular != nil || f.Covers != nil {
			if f.coversRegular(r) {
				return true
			}
		}
	}
	return false
}

type sfntMeta struct {
	family       string
	typFamily    string
	subfamily    string
	typSubfamily string
	weight       int
	macBold      bool
	os2Bold      bool
	hasVarWght   bool
	wghtMin      float64
	wghtMax      float64
	font         *sfnt.Font
}

func (m sfntMeta) matchFamily(target string) bool {
	if target == "" {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(target))
	return strings.ToLower(m.family) == t || strings.ToLower(m.typFamily) == t
}

// providesBold 依据 SFNT 可变轴 wght 或 OS/2、head 字重标志判定单个字体面是否提供真粗体（>= 700）。
func (m sfntMeta) providesBold() (bool, string) {
	if m.hasVarWght {
		if m.wghtMin <= 700 && m.wghtMax >= 700 {
			return true, fmt.Sprintf("可变字体 wght 轴 %.0f..%.0f 覆盖粗体(700)", m.wghtMin, m.wghtMax)
		}
		return false, fmt.Sprintf("可变字体 wght 轴仅 %.0f..%.0f，未覆盖粗体(700)", m.wghtMin, m.wghtMax)
	}
	sub := strings.ToLower(m.typSubfamily + " " + m.subfamily)
	if m.weight >= 700 || (m.weight == 0 && (m.os2Bold || m.macBold)) || strings.Contains(sub, "bold") {
		if m.weight >= 700 || m.os2Bold || m.macBold {
			return true, fmt.Sprintf("字体含粗体字重(%d)", m.weight)
		}
	}
	return false, fmt.Sprintf("仅常规字重(%d)，无真粗体", m.weight)
}

// InspectFontFiles 检查同一字体族的一组字体文件（如常规体与粗体，或单个导入字体文件），
// 核对家族名、子族名、OS/2 字重与可变轴 wght 范围，返回可供加粗描边判定的 FontFace。
func InspectFontFiles(targetFamily string, paths ...string) (FontFace, error) {
	var all []sfntMeta
	for _, p := range paths {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		metas, err := parseFontMetas(data)
		if err != nil {
			continue
		}
		all = append(all, metas...)
	}
	if len(all) == 0 {
		return FontFace{
			Family:       targetFamily,
			HasBold:      false,
			BoldVerified: false,
			Reason:       "未读到可用的字体文件，无法核验粗体能力",
		}, fmt.Errorf("未读到字体文件 %v", paths)
	}
	return buildFaceFromMetas(targetFamily, all), nil
}

// InspectFontBytes 从内存字节解析单个字体文件（TTF/OTF/TTC）的家族、粗体能力与字形覆盖。
func InspectFontBytes(targetFamily string, data []byte) (FontFace, error) {
	metas, err := parseFontMetas(data)
	if err != nil || len(metas) == 0 {
		if err == nil {
			err = fmt.Errorf("字体文件未包含可用字体")
		}
		return FontFace{
			Family:       targetFamily,
			HasBold:      false,
			BoldVerified: false,
			Reason:       "字体文件解析失败，无法核验粗体能力",
		}, err
	}
	return buildFaceFromMetas(targetFamily, metas), nil
}

// buildFaceFromMetas 按目标字体族筛选 SFNT 元数据，汇总候选族名、常规/粗体字形覆盖闭包与粗体能力。
func buildFaceFromMetas(targetFamily string, all []sfntMeta) FontFace {
	target := strings.TrimSpace(targetFamily)
	var matched []sfntMeta
	family := target
	if target != "" {
		for _, m := range all {
			if m.matchFamily(target) {
				matched = append(matched, m)
			}
		}
		if len(matched) == 0 {
			// 目标字体族未在给定文件中出现时，禁止借用其他族的结果作为已核验结论。
			return FontFace{
				Family:          target,
				IdentityMatched: false,
				HasBold:         false,
				BoldVerified:    false,
				Reason:          fmt.Sprintf("字体文件中未找到目标字体族「%s」，无法核验粗体与字形覆盖", target),
			}
		}
	} else {
		family = all[0].typFamily
		if family == "" {
			family = all[0].family
		}
		if family != "" {
			for _, m := range all {
				if m.matchFamily(family) {
					matched = append(matched, m)
				}
			}
		}
		if len(matched) == 0 {
			matched = all
		}
	}

	candSet := make(map[string]bool)
	var candidates []string
	addCand := func(name string) {
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		low := strings.ToLower(n)
		if !candSet[low] {
			candSet[low] = true
			candidates = append(candidates, n)
		}
	}
	addCand(family)
	for _, m := range matched {
		addCand(m.typFamily)
		addCand(m.family)
	}

	var regularFonts []*sfnt.Font
	var boldFonts []*sfnt.Font
	maxWeight := 0
	var hasVar bool
	var wMin, wMax float64
	bestReason := ""
	hasTrueBold := false

	for _, m := range matched {
		if m.weight > maxWeight {
			maxWeight = m.weight
		}
		if m.hasVarWght {
			hasVar = true
			wMin, wMax = m.wghtMin, m.wghtMax
		}
		okBold, reason := m.providesBold()
		if okBold {
			hasTrueBold = true
			boldFonts = append(boldFonts, m.font)
			if m.hasVarWght {
				// 可变字体同时提供常规字重（400）与粗体字重，计入常规体覆盖检查集合。
				regularFonts = append(regularFonts, m.font)
			}
			bestReason = reason
		} else {
			regularFonts = append(regularFonts, m.font)
			if bestReason == "" {
				bestReason = reason
			}
		}
	}
	if len(regularFonts) == 0 {
		regularFonts = boldFonts
	}
	checkFonts := func(list []*sfnt.Font) func(rune) bool {
		if len(list) == 0 {
			return nil
		}
		return func(r rune) bool {
			for _, f := range list {
				var buf sfnt.Buffer
				if idx, err := f.GlyphIndex(&buf, r); err == nil && idx != 0 {
					return true
				}
			}
			return false
		}
	}
	coversRegular := checkFonts(regularFonts)
	coversBold := checkFonts(boldFonts)
	if hasTrueBold && coversBold == nil {
		hasTrueBold = false
	}
	if bestReason == "" {
		bestReason = "仅常规字重，启用描边模拟"
	} else if !hasTrueBold {
		bestReason += "，启用描边模拟"
	}

	return FontFace{
		Family:            family,
		CandidateFamilies: candidates,
		IdentityMatched:   true,
		HasBold:           hasTrueBold,
		BoldVerified:      true,
		Weight:            maxWeight,
		WghtMin:           wMin,
		WghtMax:           wMax,
		HasVarWght:        hasVar,
		Reason:            bestReason,
		CoversRegular:     coversRegular,
		CoversBold:        coversBold,
		Covers:            coversRegular,
	}
}

func parseFontMetas(data []byte) ([]sfntMeta, error) {
	if len(data) < 12 {
		return nil, fmt.Errorf("字体数据过短")
	}
	if string(data[0:4]) == "ttcf" {
		col, err := sfnt.ParseCollection(data)
		if err != nil {
			return nil, err
		}
		n := col.NumFonts()
		out := make([]sfntMeta, 0, n)
		for i := 0; i < n; i++ {
			f, err := col.Font(i)
			if err != nil {
				continue
			}
			off := int(binary.BigEndian.Uint32(data[12+i*4 : 16+i*4]))
			meta := extractSFNTMeta(data, off, f)
			out = append(out, meta)
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("TTC 字体集合中未包含可用字体")
		}
		return out, nil
	}
	f, err := sfnt.Parse(data)
	if err != nil {
		return nil, err
	}
	return []sfntMeta{extractSFNTMeta(data, 0, f)}, nil
}

func extractSFNTMeta(data []byte, headerOffset int, f *sfnt.Font) sfntMeta {
	var m sfntMeta
	m.font = f
	var buf sfnt.Buffer
	m.family, _ = f.Name(&buf, sfnt.NameIDFamily)
	m.subfamily, _ = f.Name(&buf, sfnt.NameIDSubfamily)
	// Typographic family/subfamily: NameID 16 & 17
	m.typFamily, _ = f.Name(&buf, sfnt.NameID(16))
	m.typSubfamily, _ = f.Name(&buf, sfnt.NameID(17))
	m.family = strings.TrimSpace(m.family)
	m.subfamily = strings.TrimSpace(m.subfamily)
	m.typFamily = strings.TrimSpace(m.typFamily)
	m.typSubfamily = strings.TrimSpace(m.typSubfamily)

	if headerOffset < 0 || headerOffset+12 > len(data) {
		return m
	}
	numTables := int(binary.BigEndian.Uint16(data[headerOffset+4 : headerOffset+6]))
	recBase := headerOffset + 12
	for i := 0; i < numTables; i++ {
		rec := recBase + i*16
		if rec+16 > len(data) {
			break
		}
		tag := string(data[rec : rec+4])
		off := int(binary.BigEndian.Uint32(data[rec+8 : rec+12]))
		length := int(binary.BigEndian.Uint32(data[rec+12 : rec+16]))
		if off < 0 || length < 0 || off+length > len(data) {
			continue
		}
		tbl := data[off : off+length]
		switch tag {
		case "OS/2":
			if len(tbl) >= 6 {
				m.weight = int(binary.BigEndian.Uint16(tbl[4:6]))
			}
			if len(tbl) >= 64 {
				fsSel := binary.BigEndian.Uint16(tbl[62:64])
				m.os2Bold = (fsSel & (1 << 5)) != 0
			}
		case "head":
			if len(tbl) >= 46 {
				macStyle := binary.BigEndian.Uint16(tbl[44:46])
				m.macBold = (macStyle & 1) != 0
			}
		case "fvar":
			if len(tbl) >= 12 {
				axesOff := int(binary.BigEndian.Uint16(tbl[4:6]))
				axisCount := int(binary.BigEndian.Uint16(tbl[8:10]))
				axisSize := int(binary.BigEndian.Uint16(tbl[10:12]))
				if axisSize >= 16 {
					for a := 0; a < axisCount; a++ {
						pos := axesOff + a*axisSize
						if pos+16 > len(tbl) {
							break
						}
						if string(tbl[pos:pos+4]) == "wght" {
							m.hasVarWght = true
							m.wghtMin = float64(int32(binary.BigEndian.Uint32(tbl[pos+4:pos+8]))) / 65536.0
							m.wghtMax = float64(int32(binary.BigEndian.Uint32(tbl[pos+12:pos+16]))) / 65536.0
						}
					}
				}
			}
		}
	}
	return m
}

// DefaultFontStack 根据预设键与可选的导入字体文件构建并核查 Typst 字体堆栈。
func DefaultFontStack(preset, customFamily, customFilePath string) *FontStack {
	faces := make([]FontFace, 0, 3)
	if preset == "custom" && customFamily != "" {
		if customFilePath != "" {
			if f, err := InspectFontFiles(customFamily, customFilePath); err == nil {
				faces = append(faces, f)
			} else {
				faces = append(faces, FontFace{
					Family:       customFamily,
					HasBold:      false,
					BoldVerified: false,
					Reason:       "导入字体文件未读到，无法核验粗体与字形覆盖",
				})
			}
		} else {
			faces = append(faces, FontFace{
				Family:       customFamily,
				HasBold:      false,
				BoldVerified: false,
				Reason:       "未提供导入字体文件路径，无法核验粗体与字形覆盖",
			})
		}
	}
	if preset == "heiti" {
		faces = append(faces, inspectSystemFamily("Arial", "arial.ttf", "arialbd.ttf", "ariali.ttf", "arialbi.ttf"))
		faces = append(faces, inspectSystemFamily("SimHei", "simhei.ttf"))
		faces = appendMathSymbolFallbacks(faces)
		return &FontStack{Faces: faces}
	}
	faces = append(faces, inspectSystemFamily("Times New Roman", "times.ttf", "timesbd.ttf", "timesi.ttf", "timesbi.ttf"))
	faces = append(faces, inspectSystemFamily("SimSun", "simsun.ttc"))
	faces = appendMathSymbolFallbacks(faces)
	return &FontStack{Faces: faces}
}

// appendMathSymbolFallbacks 在中英文字体栈末尾追加系统数学符号回退字体（仅在磁盘可读到对应字体文件时加入），
// 覆盖 ⟦ ⟧ ⟨ ⟩ ⌈ ⌉ ▷ ⪯ ⩽ 等常见数学/逻辑 Unicode 字符，不影响正常中英文排版。
func appendMathSymbolFallbacks(faces []FontFace) []FontFace {
	for _, spec := range []struct {
		family string
		files  []string
	}{
		{"Cambria Math", []string{"cambria.ttc"}},
		{"Segoe UI Symbol", []string{"seguisym.ttf"}},
	} {
		f := inspectSystemFamily(spec.family, spec.files...)
		if f.CoversRegular != nil {
			faces = append(faces, f)
		}
	}
	return faces
}

func inspectSystemFamily(family string, fileNames ...string) FontFace {
	if runtime.GOOS == "windows" {
		winDir := os.Getenv("WINDIR")
		if winDir == "" {
			winDir = `C:\Windows`
		}
		fontsDir := filepath.Join(winDir, "Fonts")
		var paths []string
		for _, fn := range fileNames {
			p := filepath.Join(fontsDir, fn)
			if _, err := os.Stat(p); err == nil {
				paths = append(paths, p)
			}
		}
		if len(paths) > 0 {
			if f, err := InspectFontFiles(family, paths...); err == nil {
				return f
			}
		}
	}
	return FontFace{
		Family:       family,
		HasBold:      false,
		BoldVerified: false,
		Reason:       "未在本机读到该系统字体文件，无法核验粗体与字形覆盖",
	}
}

type boldRunKind uint8

const (
	boldRunTrue      boldRunKind = iota // 由已核验真粗体的字体显示
	boldRunStroke                       // 由已核验无真粗体的配置字体显示，需描边
	boldRunUncovered                    // 未被配置字体堆栈覆盖（或字体未核验），不描边并计数
)

type boldRun struct {
	kind       boldRunKind
	text       string
	uncoveredN int
}

// splitBoldRuns 按字素边界切分文本，再把字体粗体与描边策略相同的连续字素合并成一个片段，
// 禁止逐字（逐码点或逐字素）发射描边。
func splitBoldRuns(text string, stack *FontStack) []boldRun {
	if text == "" {
		return nil
	}
	var runs []boldRun
	var leadWS strings.Builder
	gr := uniseg.NewGraphemes(text)
	for gr.Next() {
		cluster := gr.Str()
		if len(runs) == 0 && isClusterSpace(cluster) {
			leadWS.WriteString(cluster)
			continue
		}
		kind, uncoveredCount := classifyCluster(cluster, stack, len(runs), runs)
		if leadWS.Len() > 0 {
			cluster = leadWS.String() + cluster
			leadWS.Reset()
		}
		if n := len(runs); n > 0 && runs[n-1].kind == kind {
			runs[n-1].text += cluster
			runs[n-1].uncoveredN += uncoveredCount
			continue
		}
		runs = append(runs, boldRun{kind: kind, text: cluster, uncoveredN: uncoveredCount})
	}
	if leadWS.Len() > 0 {
		runs = append(runs, boldRun{kind: boldRunTrue, text: leadWS.String()})
	}
	return runs
}

func isClusterSpace(cluster string) bool {
	for _, r := range cluster {
		if !unicode.IsSpace(r) && r != '\u200B' {
			return false
		}
	}
	return cluster != ""
}

func classifyCluster(cluster string, stack *FontStack, nRuns int, runs []boldRun) (boldRunKind, int) {
	if isClusterSpace(cluster) {
		if nRuns > 0 {
			return runs[nRuns-1].kind, 0
		}
		return boldRunTrue, 0
	}
	if stack == nil || len(stack.Faces) == 0 {
		return boldRunUncovered, 1
	}
	// 取字素内需要主字形的码点（跳过组合重音与变体选择符）判定由哪一个字体族显示。
	var required []rune
	for _, r := range cluster {
		if unicode.Is(unicode.Mn, r) || (r >= 0xFE00 && r <= 0xFE0F) || r == 0x200D {
			continue
		}
		required = append(required, r)
	}
	if len(required) == 0 {
		for _, r := range cluster {
			required = append(required, r)
		}
	}
	for _, face := range stack.Faces {
		if face.CoversRegular == nil && face.Covers == nil {
			continue
		}
		regOK := true
		for _, r := range required {
			if !face.coversRegular(r) {
				regOK = false
				break
			}
		}
		if !regOK {
			continue
		}
		if !face.BoldVerified {
			return boldRunUncovered, 1
		}
		// 可变字体声明的 wght>=700 需由引擎实际核验才认定为真粗体，未核验时不直接按真粗体处理。
		if face.HasVarWght && face.HasBold && !face.EngineVerified {
			return boldRunUncovered, 1
		}
		if face.HasBold {
			boldOK := true
			for _, r := range required {
				if !face.coversBold(r) {
					boldOK = false
					break
				}
			}
			if boldOK {
				return boldRunTrue, 0
			}
			// 常规体有字形但粗体文件缺该字形时，用描边补足加粗视觉。
			return boldRunStroke, 0
		}
		return boldRunStroke, 0
	}
	return boldRunUncovered, 1
}
