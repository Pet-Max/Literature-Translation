// Package config 管理Literature Translation 的持久化配置。
// 配置文件位于 %APPDATA%\Literature Translation\config.json，CLI 与 GUI 共用。
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Term 是一条术语对照。
type Term struct {
	En string `json:"en"`
	Zh string `json:"zh"`
}

// MinerU 配置解析服务。
type MinerU struct {
	Token        string `json:"token"`         // mineru.net「API 管理」页自建的 Token
	ModelVersion string `json:"model_version"` // "vlm"（精准，默认）或 "pipeline"（快速）
}

// LLM 配置翻译模型，任意 OpenAI 兼容接口。
type LLM struct {
	BaseURL     string `json:"base_url"` // 如 https://open.bigmodel.cn/api/paas/v4
	APIKey      string `json:"api_key"`
	Model       string `json:"model"`       // 如 deepseek-flash
	Concurrency int    `json:"concurrency"` // 并发段数，默认 3
}

// DefaultRules 系统默认翻译规则（与内置引擎规则保持一致，
// 引擎侧现值为 engine.IronRules；一致性由 engine 包的
// TestDefaultRulesMatchesEngine 锁定）。
// 作为「物理」预设的初始文案（出厂生效），也是「物理」预设「恢复本条默认」
// 的还原源（其余 8 套内置学科预设各自还原对应学科默认，自定义与新建预设以 GeneralRules 为基线）。
// 约束：DefaultRules 逐字节参与 BuildCacheKey 任务指纹计算，变更须与
// engine.IronRules 同步，并按需将旧版摘要登记至 legacyPhysicsRuleHashes。
const DefaultRules = "你是物理学学术文献翻译助手。把用户发来的 Markdown 英文文献准确译成自然严谨的简体中文，严格遵守下面 8 条规则：\n\n" +
	sharedRuleClause1 +
	"2. 逐句完整翻译，不漏译不概括也不添油加醋。遇双栏或图表把句子截断时，只按当前片段如实译出，不跨段补全。按中文科研论文习惯拆顺英语长句，" + sharedRuleClause2AntiAI + "，但不能丢掉原句逻辑和限定条件。" + sharedRuleClause2Abbr + "国际单位和统计符号如 nm、m/s、mg/kg、p < 0.05 保持原样，不译成汉字单位。\n" +
	"3. Eq.、Fig.、Table、Ref.、arXiv、DOI 和补充编号如 Eq. (2)、Fig. S1、S IV，不管大小写、全称或有无句点，连同编号原样保留，不翻译标记词也不在前面重复加「如图」或「见表」，写作「见 Fig. 1」。章节和习题标签统一中译，Chapter 译作第 N 章，Section 或 Sec. 译作第 N 节，Appendix 译作附录，Exercise 译作习题。\n" +
	sharedRuleClause4Formula +
	"5. 狄拉克记号如 |00⟩ 和 ⟨01|、希腊字母如 Λ、Ω、ψ、带上下标的变量以及乱码字符都原样保留，不翻译、不删改，也不猜测含义。\n" +
	"6. 历史著名物理学家和经典定理用通用中译，如 Schrödinger 译作薛定谔，von Neumann 译作冯·诺依曼，Bayes 译作贝叶斯。现代公式或模型无统一中译时保留原文姓氏。正文引用作者和作者栏保留原文姓氏，如 Smith et al. 译作 Smith 等，英文姓名间保留半角逗号。无通用中译的专名保留原文。" + sharedRuleClause6Tail +
	sharedRuleClause7Head + "未列出的术语按物理学规范中文译名翻译，全篇一致，不前后换说法或中途夹杂英文。\n" +
	sharedRuleClause8

// GeneralRules 「通用学术」预设的初始文案：面向所有专业学科的通用规则基线，
// 亦为自定义命名预设「恢复本条默认」的还原源与新建预设的初始底稿。
const GeneralRules = "你是通用学术文献翻译助手，面向理工、医农、经管社科和人文等所有学科。把用户发来的 Markdown 英文文献准确译成自然严谨的简体中文，严格遵守下面 8 条规则：\n\n" +
	sharedRuleClause1 +
	"2. 逐句完整翻译，不漏译不概括也不添油加醋。遇双栏、图表或插页截断句子时按当前片段如实译出，不跨段补全。按中文学术习惯拆顺长句，" + sharedRuleClause2AntiAI + "，守住逻辑与限定条件。" + sharedRuleClause2Abbr + "国际单位、统计指标、不确定度和货币金额如 nm、mg/kg、p < 0.05、95% CI、1.54(3) 和 \\$5 保持原符号和精度，不译成汉字单位。\n" +
	"3. Eq.、Fig.、Table、Alg.、Scheme、Panel、Ref.、arXiv、DOI 和补充编号如 Fig. S1、S IV，不管大小写、全称或有无句点，连同编号原样保留，不翻译标记词也不重复加「如图」或「见表」，写作「见 Fig. 1」。脚注上标和正文页码夹注保留原位。章节与结构标签统一中译，Chapter 译作第 N 章，Section 或 Sec. 译作第 N 节，Appendix 译作附录，Exercise 译作习题，Remark 译作注，常见定理引理和证明按规范中译。\n" +
	sharedRuleClause4Formula +
	"5. 未被软件替换的正文代码标识符、文件路径、模型专名和数理记号如 |00⟩ 与希腊字母原样保留。化学式和晶面如 H<sub>2</sub>O、(111) 严守大小写如 Co 与 CO，拉丁学名和基因名斜体如 *E. coli*、*BRCA1*，蛋白名正体。回归星号与括号标准误如 (0.082)、-0.284***，转义货币符号 \\$，外语例句原词和音标以及乱码均原样保留。\n" +
	"6. 历史著名学者、思想家和经典定理用通用中译，如 Schrödinger 译作薛定谔，von Neumann 译作冯·诺依曼，Bayes 译作贝叶斯。现代定理无统一中译时保留原文姓氏。正文引用作者和作者栏保留原文姓氏，如 Smith et al. 译作 Smith 等，英文姓名间保留半角逗号。书名作品名加书名号《》。" + sharedRuleClause6Tail +
	sharedRuleClause7Head + "未列出的专业术语采用对应学科规范中文译名，全篇一致不混用。\n" +
	sharedRuleClause8

// stockRulesVersion 标记出厂规则自动升版与多学科追加的已完成代数，确保一次性迁移：
//   - 1：历史物理/通用学术原稿一次性升版；
//   - 2：升级未改写的「物理」与「通用学术」并无损追加 7 套具体学科预设（绝不复活已删旧预设）；
//   - 3：升级全部 9 套未改写的出厂学科预设至现行共享条款（仅 v0/v1 补齐 7 套具体学科，v2→v3 绝不复活已删预设）。
const stockRulesVersion = 3

// 历史各发行版未编辑原稿的 SHA-256 摘要（CRLF 归一为 LF 后计算），
// 用于一次性自动升级未自定义的旧预设正文，避免覆盖用户自编辑规则。
var (
	legacyPhysicsRuleHashes = map[string]bool{
		"5e890899100a410986cd8639786897db01c00a474c9604df228011b90fe60321": true, // v1.0.0–v1.0.5
		"9b1f974c8d9f83f4190ac325bac091b7c4ba81ac802d6a844aa7ea97c4b8ab68": true, // v1.1.0–v1.2.4
		"eda43fff16754df4233f391b45f0f5a7c3ba2626f21caa59149650f65935dff3": true, // v1.2.5–v1.4.1
		"658f7d8406ff4ad5d43fe9168328ed610dfc52cee280d0cd82f4efc825cad6f4": true, // v1.4.2–v1.6.1
		"abdbd40f44d24b54f2ce86392d30bcf4fde8c54ff61512715dce9a62b0924426": true, // v1.6.2
	}
	legacyGeneralRuleHashes = map[string]bool{
		"6a93c334014c8fca0ba79a7ecb7fe9d169ee6f4a8840d4e555df4d148781da15": true, // v1.2.1–v1.2.4
		"5320532a65d39c03f3d5847ad2cdf53578e389b13a291a856933c0a6fd69b7e1": true, // v1.2.5–v1.4.1
		"e802112d8daa2b8db24341ec40c1cb06de22a6c2dad7a14a241e73adffc4c182": true, // v1.4.2–v1.6.1
		"c47033cb8f89476584dd42340492e3f9356db7ccef5bc02134722f92c2dce1d7": true, // v1.6.2
	}
	legacyDisciplineRuleHashes = map[string]map[string]bool{
		"计算机":  {"541b5686173d6313bd51d8f98c4e1f0c523afacfb1a2bae208030290c48704d9": true}, // v1.6.2
		"生物医学": {"20abad3b72ce21a13cdb32305f7459952ee380623f0900fa382c0e7e138fdced": true}, // v1.6.2
		"化学材料": {"112a2c73662a31aa31a05bd3eb55d53aeab91347752d8fba61d574cf0fd85229": true}, // v1.6.2
		"数学统计": {"eaa727ffa226d50f00089db8420d6b17d1b2c25ac84ffc2b9f67770cd6109b57": true}, // v1.6.2
		"工程技术": {"2eb849fa4c6c03e84aadf7608ab332f33781905e56e9196b82c7cd07e0da447e": true}, // v1.6.2
		"经管社科": {"6df04446929bb466d21ebe0bc5ea7bcbe7b57a1c6f8e43e2cb9dc41b09622d75": true}, // v1.6.2
		"人文语言": {"27fcf3853f80d3bccb2437dcca0728b92de6da4115289fabef3ec6823742cc07": true}, // v1.6.2
	}
)

// ruleTextHash 将换行归一为 LF 后计算 SHA-256 十六进制摘要，消除平台换行差异。
func ruleTextHash(text string) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// isLegacyPhysicsStock 判断正文是否严格匹配历史发行版内置物理原稿。
func isLegacyPhysicsStock(text string) bool {
	return legacyPhysicsRuleHashes[ruleTextHash(text)]
}

// isLegacyGeneralStock 判断正文是否严格匹配历史发行版内置通用学术原稿。
func isLegacyGeneralStock(text string) bool {
	return legacyGeneralRuleHashes[ruleTextHash(text)]
}

// isLegacyDisciplineStock 判断正文是否严格匹配对应学科历史发行版内置原稿。
func isLegacyDisciplineStock(name, text string) bool {
	hashes := legacyDisciplineRuleHashes[name]
	if len(hashes) == 0 {
		return false
	}
	return hashes[ruleTextHash(text)]
}

// RulePreset 一套可切换的翻译规则预设（正文为发给模型的完整规则）。
type RulePreset struct {
	Name      string  `json:"name"`
	Text      string  `json:"text"`
	DraftText *string `json:"draft_text,omitempty"`
}

// Rules 翻译规则。多套预设可切换，正文整体可编辑；旧版 user_global 仅用于迁移。
type Rules struct {
	Active       string       `json:"active"`                  // 当前生效预设名
	Presets      []RulePreset `json:"presets"`                 // 预设列表，至少一套
	UserGlobal   string       `json:"user_global"`             // 旧版补充规则，Normalize 迁移后清空
	StockVersion int          `json:"stock_version,omitempty"` // 出厂规则自动升版标记（一次性迁移）
}

// ActiveText 返回当前生效预设的规则正文（异常时兜底系统默认）。
func (r Rules) ActiveText() string {
	for _, p := range r.Presets {
		if p.Name == r.Active && strings.TrimSpace(p.Text) != "" {
			return p.Text
		}
	}
	if len(r.Presets) > 0 && strings.TrimSpace(r.Presets[0].Text) != "" {
		return r.Presets[0].Text
	}
	return DefaultRules
}

// migrateLegacyDefaultPreset 双预设升级迁移（Load/Save 均经 Normalize 触发，
// 按「默认」预设签名触发、天然幂等、不复活已删除的出厂预设）：
//   - 旧版「默认」预设且正文与历史或当前内置物理原稿一致（CRLF 容差）→ 改名
//     「物理」，Active 随迁，并补挂「通用学术」（随后由 migrateStockRulePresets 统一升版）；
//   - 「默认」预设被用户编辑过 → 原名原样保留、Active 不变，仅补挂
//     「通用学术」（自定义文本不得误标为物理原版）；
//   - 无「默认」预设（已迁移或用户自管/删除过）→ 整体不动。
func migrateLegacyDefaultPreset(r *Rules) {
	hasPhysics, hasGeneral, hasDefault, legacyStock := false, false, false, false
	for _, p := range r.Presets {
		switch p.Name {
		case "物理":
			hasPhysics = true
		case "通用学术":
			hasGeneral = true
		case "默认":
			hasDefault = true
			norm := strings.ReplaceAll(p.Text, "\r\n", "\n")
			if norm == DefaultRules || isLegacyPhysicsStock(norm) {
				legacyStock = true
			}
		}
	}
	if hasGeneral || !hasDefault {
		return // 已迁移/用户自管形态：无签名即不动，删除过的出厂预设不复活
	}
	if legacyStock && !hasPhysics {
		for i := range r.Presets {
			if r.Presets[i].Name == "默认" {
				r.Presets[i].Name = "物理"
				break
			}
		}
		if r.Active == "默认" {
			r.Active = "物理"
		}
	}
	r.Presets = append(r.Presets, RulePreset{Name: "通用学术", Text: GeneralRules})
}

// migrateStockRulePresets 执行一次性出厂规则迁移：
// 当 StockVersion < stockRulesVersion 时，将出厂原名且内容严格匹配历史原稿的内置学科预设
// 升级至现行文案；仅当 StockVersion < 2 时无损追加尚无同名项的 7 套具体学科预设（绝不覆盖
// 用户同名自定义、绝不改 Active/DraftText，也绝不复活老用户主动删除的预设）。迁移完成后
// 置位 StockVersion，天然幂等。
func migrateStockRulePresets(r *Rules) {
	if r.StockVersion >= stockRulesVersion {
		return
	}
	needAppendExtra := r.StockVersion < 2
	existing := make(map[string]bool, len(r.Presets))
	for i := range r.Presets {
		existing[r.Presets[i].Name] = true
		switch {
		case (r.Presets[i].Name == "物理" || r.Presets[i].Name == "默认") && isLegacyPhysicsStock(r.Presets[i].Text):
			r.Presets[i].Text = DefaultRules
		case r.Presets[i].Name == "通用学术" && isLegacyGeneralStock(r.Presets[i].Text):
			r.Presets[i].Text = GeneralRules
		case isLegacyDisciplineStock(r.Presets[i].Name, r.Presets[i].Text):
			if stockText, ok := StockRuleText(r.Presets[i].Name); ok {
				r.Presets[i].Text = stockText
			}
		}
	}
	if needAppendExtra {
		for _, extra := range extraDisciplinePresets() {
			if !existing[extra.Name] {
				r.Presets = append(r.Presets, extra)
				existing[extra.Name] = true
			}
		}
	}
	r.StockVersion = stockRulesVersion
}

// UserFont 用户导入的字体（文件存于 %APPDATA%\Literature Translation\fonts）。
type UserFont struct {
	InternalName string `json:"internal_name"` // CSS 引用名，如 UserFont-1
	DisplayName  string `json:"display_name"`  // 字体 name 表里的真实名字
	FileName     string `json:"file_name"`     // 字体库目录内的文件名
}

// Export 导出选项。
type Export struct {
	Engine               string `json:"engine,omitempty"`            // 空/webview2=WebView2 分段导出（默认），typst=内置自研导出，legacy=原浏览器兼容路线；不静默回退
	Bilingual            bool   `json:"bilingual"`                   // 译文段后附原文（引用块）
	EnBg                 string `json:"enbg"`                        // 英文引用块配色预设键：paper|cool|teal|warm|none，空=paper（默认米白）
	ZhBg                 string `json:"zhbg"`                        // 中文正文纸色/墨色预设键：paper|cream|cool|teal|warm，空=paper（默认白底黑字）
	TOC                  bool   `json:"toc"`                         // 按标题层级生成目录
	TypstFormulaFallback bool   `json:"typst_formula_fallback"`      // 仅对 Typst 不支持的单条公式保留源码，默认中止。
	TwoColumn            bool   `json:"two_column"`                  // 双栏排版（WebView2/兼容路线生效，自研路线恒按单栏导出且不修改本字段）
	FontPreset           string `json:"font_preset"`                 // WebView2/浏览器槽位：lxgw | songti | heiti | custom（导入字体）
	Font                 string `json:"font"`                        // WebView2/浏览器正文字体栈（中西文配对，含跨平台回退；custom 时作基础栈）
	UserFont             string `json:"user_font"`                   // WebView2/浏览器选中的用户字体内部名，空=不用
	FontPresetTypst      string `json:"font_preset_typst,omitempty"` // 自研（Typst）槽位：songti（默认）| heiti | custom
	UserFontTypst        string `json:"user_font_typst,omitempty"`   // 自研选中的用户字体内部名，空=不用
	OutputDir            string `json:"output_dir"`                  // 归档根目录；GUI 留空由配置归一化为默认归档目录，CLI 无归档模式回退源文件同目录
}

// FontPresetDef 描述一条正文字体预设的权威定义（两条导出路线共用）。
type FontPresetDef struct {
	Key           string   `json:"key"`
	Label         string   `json:"label"`
	CSSStack      string   `json:"css_stack"`
	TypstFamilies []string `json:"typst_families,omitempty"`
	AllowWebView2 bool     `json:"allow_webview2"`
	AllowTypst    bool     `json:"allow_typst"`
}

// FontSelection 描述某个导出引擎下实际生效的完整字体选择。
type FontSelection struct {
	Engine        string
	Preset        string
	CSSStack      string    // WebView2 / 浏览器基础字体栈（custom 时保留槽位基础栈）
	FullCSSStack  string    // WebView2 / 浏览器注入 body 的完整字体栈（已前置 UserFont 内部名）
	TypstFamilies []string  // Typst 使用的回退族链（预设为完整链，custom 时为 [Times New Roman, SimSun]）
	UserFont      string    // custom 预设下的导入字体内部名
	UserFontInfo  *UserFont // 命中的导入字体记录（含 FileName、DisplayName）
}

const legacyDefaultFontStack = `"LXGW WenKai", "Microsoft YaHei", sans-serif`

const typstCustomFallbackCSSStack = `"Times New Roman", "SimSun", serif`

var typstCustomFallbackFamilies = []string{"Times New Roman", "SimSun"}

var fontPresets = []FontPresetDef{
	{
		Key:           "lxgw",
		Label:         "霞鹜文楷",
		CSSStack:      `"Times New Roman", "LXGW WenKai", "Microsoft YaHei", serif`,
		AllowWebView2: true,
		AllowTypst:    false,
	},
	{
		Key:           "songti",
		Label:         "宋体",
		CSSStack:      `"Times New Roman", "SimSun", "Songti SC", "STSong", serif`,
		TypstFamilies: []string{"Times New Roman", "SimSun"},
		AllowWebView2: true,
		AllowTypst:    true,
	},
	{
		Key:           "heiti",
		Label:         "黑体",
		CSSStack:      `"Arial", "SimHei", "Heiti SC", sans-serif`,
		TypstFamilies: []string{"Arial", "SimHei"},
		AllowWebView2: true,
		AllowTypst:    true,
	},
}

// FontPresets 返回系统字体预设表的副本（顺序固定：lxgw、songti、heiti）。
func FontPresets() []FontPresetDef {
	out := make([]FontPresetDef, len(fontPresets))
	for i, p := range fontPresets {
		p.TypstFamilies = append([]string(nil), p.TypstFamilies...)
		out[i] = p
	}
	return out
}

// LookupFontPreset 按预设键查找权威定义（不含已废弃的 yahei 与 custom）。
func LookupFontPreset(key string) (FontPresetDef, bool) {
	for _, p := range fontPresets {
		if p.Key == key {
			p.TypstFamilies = append([]string(nil), p.TypstFamilies...)
			return p, true
		}
	}
	return FontPresetDef{}, false
}

func mustFontPreset(key string) FontPresetDef {
	if p, ok := LookupFontPreset(key); ok {
		return p
	}
	return fontPresets[0]
}

// isKnownYaheiStack 仅匹配历史 yahei 预设的精确栈（四个族名与顺序列一致），
// 不误伤含 Microsoft YaHei 回退的霞鹜文楷默认栈、空栈兜底或自定义字体栈。
func isKnownYaheiStack(stack string) bool {
	parts := strings.Split(stack, ",")
	if len(parts) != 4 {
		return false
	}
	want := [4]string{"Arial", "Microsoft YaHei", "PingFang SC", "sans-serif"}
	for i, raw := range parts {
		clean := strings.TrimSpace(raw)
		clean = strings.Trim(clean, `"'`)
		if clean != want[i] {
			return false
		}
	}
	return true
}

func findUserFontIn(list []UserFont, internal string) *UserFont {
	if internal == "" {
		return nil
	}
	for i := range list {
		if list[i].InternalName == internal {
			return &list[i]
		}
	}
	return nil
}

func isBuiltinOrLegacyStack(stack string) bool {
	s := strings.TrimSpace(stack)
	if s == "" || s == legacyDefaultFontStack || isKnownYaheiStack(s) {
		return true
	}
	for _, p := range fontPresets {
		if s == p.CSSStack {
			return true
		}
	}
	return false
}

// FontFor 按导出引擎返回完整的生效字体选择：
// webview2 与 legacy 共用原槽位并保留自定义基础 CSS 栈；typst 读取独立自研槽位且只认识 songti|heiti|custom。
func (e Export) FontFor(engine string, userFonts []UserFont) FontSelection {
	eng := strings.TrimSpace(engine)
	if eng == "" {
		eng = strings.TrimSpace(e.Engine)
	}
	if eng == "" {
		eng = "webview2"
	}
	if eng == "typst" {
		switch strings.TrimSpace(e.FontPresetTypst) {
		case "heiti":
			def := mustFontPreset("heiti")
			return FontSelection{
				Engine:        "typst",
				Preset:        "heiti",
				CSSStack:      def.CSSStack,
				FullCSSStack:  def.CSSStack,
				TypstFamilies: append([]string(nil), def.TypstFamilies...),
			}
		case "custom":
			if uf := findUserFontIn(userFonts, strings.TrimSpace(e.UserFontTypst)); uf != nil {
				uCopy := *uf
				return FontSelection{
					Engine:        "typst",
					Preset:        "custom",
					CSSStack:      typstCustomFallbackCSSStack,
					FullCSSStack:  fmt.Sprintf(`"%s", %s`, uf.InternalName, typstCustomFallbackCSSStack),
					TypstFamilies: append([]string(nil), typstCustomFallbackFamilies...),
					UserFont:      uf.InternalName,
					UserFontInfo:  &uCopy,
				}
			}
		}
		def := mustFontPreset("songti")
		return FontSelection{
			Engine:        "typst",
			Preset:        "songti",
			CSSStack:      def.CSSStack,
			FullCSSStack:  def.CSSStack,
			TypstFamilies: append([]string(nil), def.TypstFamilies...),
		}
	}

	// webview2 与 legacy 共用原槽位；保留合法的自定义基础栈，内置预设缺失或不匹配时回落预设表定义。
	lxgw := mustFontPreset("lxgw")
	rawBase := strings.TrimSpace(e.Font)
	if rawBase == legacyDefaultFontStack {
		rawBase = lxgw.CSSStack
	}
	userName := strings.TrimSpace(e.UserFont)
	if uf := findUserFontIn(userFonts, userName); uf != nil {
		base := rawBase
		if base == "" {
			base = lxgw.CSSStack
		}
		uCopy := *uf
		return FontSelection{
			Engine:       eng,
			Preset:       "custom",
			CSSStack:     base,
			FullCSSStack: fmt.Sprintf(`"%s", %s`, uf.InternalName, base),
			UserFont:     uf.InternalName,
			UserFontInfo: &uCopy,
		}
	}

	preset := strings.TrimSpace(e.FontPreset)
	switch preset {
	case "yahei", "heiti":
		heiti := mustFontPreset("heiti")
		stack := rawBase
		if stack == "" || isBuiltinOrLegacyStack(stack) {
			stack = heiti.CSSStack
		}
		return FontSelection{Engine: eng, Preset: "heiti", CSSStack: stack, FullCSSStack: stack}
	case "songti":
		songti := mustFontPreset("songti")
		stack := rawBase
		if stack == "" || isBuiltinOrLegacyStack(stack) {
			stack = songti.CSSStack
		}
		return FontSelection{Engine: eng, Preset: "songti", CSSStack: stack, FullCSSStack: stack}
	case "lxgw":
		stack := rawBase
		if stack == "" || isBuiltinOrLegacyStack(stack) {
			stack = lxgw.CSSStack
		}
		return FontSelection{Engine: eng, Preset: "lxgw", CSSStack: stack, FullCSSStack: stack}
	case "custom":
		// 悬空 custom 回退默认 lxgw
		return FontSelection{Engine: eng, Preset: "lxgw", CSSStack: lxgw.CSSStack, FullCSSStack: lxgw.CSSStack}
	default:
		if isKnownYaheiStack(rawBase) {
			heiti := mustFontPreset("heiti")
			return FontSelection{Engine: eng, Preset: "heiti", CSSStack: heiti.CSSStack, FullCSSStack: heiti.CSSStack}
		}
		if strings.Contains(rawBase, "SimSun") {
			return FontSelection{Engine: eng, Preset: "songti", CSSStack: rawBase, FullCSSStack: rawBase}
		}
		stack := rawBase
		if stack == "" {
			stack = lxgw.CSSStack
		}
		return FontSelection{Engine: eng, Preset: "lxgw", CSSStack: stack, FullCSSStack: stack}
	}
}

// FontFor 返回配置在指定引擎下实际生效的完整字体选择。
func (c *Config) FontFor(engine string) FontSelection {
	if c == nil {
		d := Default()
		return d.Export.FontFor(engine, d.UserFonts)
	}
	return c.Export.FontFor(engine, c.UserFonts)
}

// TwoColumnFor 返回指定引擎下实际生效的双栏开关及提示信息。
// 自研（Typst）恒按单栏导出，但不修改配置字段本身。
func (e Export) TwoColumnFor(engine string) (bool, string) {
	eng := strings.TrimSpace(engine)
	if eng == "" {
		eng = strings.TrimSpace(e.Engine)
	}
	if eng == "typst" {
		if e.TwoColumn {
			return false, "自研（Typst）暂不支持双栏，本次按单栏导出"
		}
		return false, ""
	}
	return e.TwoColumn, ""
}

// TwoColumnFor 返回配置在指定引擎下实际生效的双栏开关及提示信息。
func (c *Config) TwoColumnFor(engine string) (bool, string) {
	if c == nil {
		return false, ""
	}
	return c.Export.TwoColumnFor(engine)
}

// Repair 解析后处理选项。
type Repair struct {
	Spelling bool `json:"spelling"` // 用原 PDF 词表校准 OCR 拼写损伤（推荐开启）
	Symbols  bool `json:"symbols"`  // 修复 |00⟩、公式箭头等符号级损伤（推荐开启）
}

// Translate 翻译策略。
type Translate struct {
	SkipReferences bool `json:"skip_references"` // 参考文献条目保留原文不翻译（含编号条目与参考节引文列表）
}

// currentGlossaryVersion 标记出厂默认术语表一次性迁移代数（默认术语表为空，前端以占位提示示例呈现）。
const currentGlossaryVersion = 1

// Config 根配置。
type Config struct {
	envToken        string
	envKey          string
	MinerU          MinerU     `json:"mineru"`
	LLM             LLM        `json:"llm"`
	Glossary        []Term     `json:"glossary"`
	GlossaryRows    *[]Term    `json:"glossary_rows,omitempty"`
	GlossaryVersion int        `json:"glossary_version,omitempty"`
	Rules           Rules      `json:"rules"`
	Export          Export     `json:"export"`
	Repair          Repair     `json:"repair"`
	Translate       Translate  `json:"translate"`
	UserFonts       []UserFont `json:"user_fonts"`
}

// FindUserFont 按内部名查找用户字体。
func (c *Config) FindUserFont(internal string) *UserFont {
	for i := range c.UserFonts {
		if c.UserFonts[i].InternalName == internal {
			return &c.UserFonts[i]
		}
	}
	return nil
}

// DataDirName 本应用的用户数据目录名（%APPDATA% 下）。
const DataDirName = "Literature Translation"

// legacyDataDirNames 旧版数据目录名（按迁移优先级）；首次运行新版时整体搬移一次。
var legacyDataDirNames = []string{"Literature-Translation", "fanyi"}

// DataDir 返回 %APPDATA%\Literature Translation。若存在历史数据目录且新目录
// 尚未创建，则按优先级整体改名搬移（一次性迁移，幂等；失败不阻塞）。
func DataDir() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return "", fmt.Errorf("环境变量 APPDATA 不存在")
	}
	dir := filepath.Join(appData, DataDirName)
	if _, err := os.Stat(dir); err != nil {
		for _, name := range legacyDataDirNames {
			legacy := filepath.Join(appData, name)
			if _, err := os.Stat(legacy); err == nil {
				if os.Rename(legacy, dir) == nil {
					break
				}
			}
		}
	}
	return dir, nil
}

// Path 返回配置文件绝对路径。
func Path() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

// WebviewDataDir 返回 WebView2 内核数据目录：%LOCALAPPDATA%\Literature
// Translation\WebView2。不设置时 go-webview2 会回退到 %APPDATA%\{exe 完整
// 文件名}（生成带 .exe 后缀的迷惑性文件夹，且与安装版/便携版共享）。
// 内核缓存属机器本地数据，放 LOCALAPPDATA 使 Roaming 只保留 config.json。
// 环境变量缺失时返回空串，走库默认行为，不致启动失败。
func WebviewDataDir() string {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return ""
	}
	return filepath.Join(localAppData, DataDirName, "WebView2")
}

// LegacyWebviewDataDir 返回早期版本遗留的 WebView2 默认数据目录
// （%APPDATA%\Literature-Translation.exe），供启动时一次性清理（纯缓存）。
func LegacyWebviewDataDir() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "Literature-Translation.exe")
}

// Default 返回带默认值的空配置（首次使用）。
func Default() *Config {
	return &Config{
		MinerU: MinerU{ModelVersion: "vlm"},
		LLM:    LLM{Concurrency: 3},
		// 出厂术语表默认为空（避免非物理学科被默认注入物理术语）；前端空态以灰色 placeholder 展示填写示例。
		Glossary: []Term{},
		// 9 套学科预设出厂：「物理」排第一并默认生效（与 ActiveText 的
		// Presets[0] 兜底链一致），其余 8 套覆盖通用学术及 7 大专业学科。
		// StockVersion 刻意保持零值（不设为 stockRulesVersion），确保 decodeConfig
		// 载入不含 stock_version 字段的历史配置后可由 Normalize 触发一次性升版并置位。
		Rules: Rules{Active: "物理", Presets: StockRulePresets()},
		Export: Export{
			Engine: "webview2",
			// 出厂默认关闭：纯译文为主，需要对照的用户在设置里自行打开
			Bilingual:  false,
			EnBg:       "paper",
			ZhBg:       "paper",
			TOC:        false,
			TwoColumn:  false,
			FontPreset: "lxgw",
			// 中西文配对：西文/数字/希腊字母统一 Times，中文落霞鹜文楷
			Font:            `"Times New Roman", "LXGW WenKai", "Microsoft YaHei", serif`,
			FontPresetTypst: "songti",
		},
		Repair:    Repair{Spelling: true, Symbols: true},
		Translate: Translate{SkipReferences: true},
		// 空切片而非 nil：nil 经 JSON 序列化成 null，前端拿到会崩
		UserFonts: []UserFont{},
	}
}

// Load 读取配置；文件不存在时返回默认配置（不落盘，首次 Save 时才创建）。
// 凭据由环境变量优先提供（注入值未改变时不落盘），支持以下变量：
//
//	MinerU Token: MINERU_TOKEN / MINERU-TOKEN / MINERU_API_TOKEN
//	LLM Key:      LLM_API_KEY / OPENAI_API_KEY
//	LLM 地址:      LLM_BASE_URL / OPENAI_BASE_URL
//	LLM 模型:      LLM_MODEL / OPENAI_MODEL
func Load() (*Config, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取配置失败: %w", err)
	}
	if err == nil && len(data) == 0 {
		return nil, fmt.Errorf("配置文件为空，请先恢复")
	}
	cfg, err := decodeConfig(data)
	if err != nil {
		return nil, fmt.Errorf("配置文件损坏，请先恢复配置: %w", err)
	}
	applyEnv(cfg)
	cfg.Normalize()
	return cfg, nil
}

func decodeConfig(data []byte) (*Config, error) {
	cfg := Default()
	if len(data) != 0 {
		if !strings.HasPrefix(strings.TrimSpace(string(data)), "{") {
			return nil, fmt.Errorf("配置应为 JSON 对象")
		}
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, err
		}
		var raw struct {
			Rules  map[string]json.RawMessage `json:"rules"`
			Export map[string]json.RawMessage `json:"export"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		if _, has := raw.Rules["presets"]; !has && strings.TrimSpace(cfg.Rules.UserGlobal) != "" {
			cfg.Rules.Presets = nil
		}
		// 保留原始 JSON 的字段存在性：避免 Default() 预设值掩盖历史配置里缺失 font_preset / font 的旧形态，
		// 使 Normalize() 能精确执行旧栈迁移与内置预设栈对齐。
		if _, has := raw.Export["font_preset"]; !has {
			cfg.Export.FontPreset = ""
		}
		if _, has := raw.Export["font"]; !has {
			cfg.Export.Font = ""
		}
	}
	return cfg, nil
}

func envAny(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

// applyEnv 凭据字段：环境变量/注册表优先于配置文件（12-factor 惯例），
// 这样 setx 之后无需清理配置文件残留值即可生效。
func applyEnv(cfg *Config) {
	if v := envAny("MINERU_TOKEN", "MINERU-TOKEN", "MINERU_API_TOKEN"); v != "" {
		cfg.MinerU.Token = v
		cfg.envToken = v
	} else if v := regUserEnv("MINERU_TOKEN", "MINERU-TOKEN", "MINERU_API_TOKEN"); v != "" {
		cfg.MinerU.Token = v
		cfg.envToken = v
	}
	if v := envAny("LLM_API_KEY", "OPENAI_API_KEY"); v != "" {
		cfg.LLM.APIKey = v
		cfg.envKey = v
	}
	if v := envAny("LLM_BASE_URL", "OPENAI_BASE_URL"); v != "" {
		cfg.LLM.BaseURL = v
	}
	if v := envAny("LLM_MODEL", "OPENAI_MODEL"); v != "" {
		cfg.LLM.Model = v
	}
}

// regUserEnv 从 HKCU\Environment 读取用户级持久化环境变量（仅 Windows）。
func regUserEnv(names ...string) string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	for _, n := range names {
		if v, _, err := k.GetStringValue(n); err == nil && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Save 写回配置文件（自动创建目录）。
func (c *Config) Save() error {
	_, err := Update(func(next *Config) error { *next = *c.Clone(); return nil })
	return err
}

// Normalize 规范化、修剪并修正越界配置项及遗留字段迁移。
func (c *Config) Normalize() {
	// 未指定导出器时使用默认路线；保留用户明确保存的兼容路线选择。
	if c.Export.Engine == "" {
		c.Export.Engine = "webview2"
	}
	if c.GlossaryRows != nil {
		c.Glossary = []Term{}
		for _, row := range *c.GlossaryRows {
			if strings.TrimSpace(row.En) != "" && strings.TrimSpace(row.Zh) != "" {
				c.Glossary = append(c.Glossary, Term{En: strings.TrimSpace(row.En), Zh: strings.TrimSpace(row.Zh)})
			}
		}
	}
	if c.Glossary == nil {
		c.Glossary = []Term{}
	}
	// 一次性无损迁移：老版本未改过的单条出厂示例术语（Schrödinger equation → 薛定谔方程）
	// 迁为空列表，避免切换非物理学科预设时跨学科污染；用户新增或修改过任何术语时原样保留。
	if c.GlossaryVersion < currentGlossaryVersion {
		nonEmptyTerms := func(list []Term) []Term {
			var out []Term
			for _, t := range list {
				if strings.TrimSpace(t.En) != "" || strings.TrimSpace(t.Zh) != "" {
					out = append(out, t)
				}
			}
			return out
		}
		isLegacySingleStock := func(list []Term) bool {
			clean := nonEmptyTerms(list)
			return len(clean) == 1 && clean[0].En == "Schrödinger equation" && clean[0].Zh == "薛定谔方程"
		}
		if isLegacySingleStock(c.Glossary) && (c.GlossaryRows == nil || isLegacySingleStock(*c.GlossaryRows)) {
			c.Glossary = []Term{}
			if c.GlossaryRows != nil {
				empty := []Term{}
				c.GlossaryRows = &empty
			}
		}
		c.GlossaryVersion = currentGlossaryVersion
	}
	// 旧版默认字体栈迁移到中西文配对版（自定义栈不动）
	if c.Export.Font == legacyDefaultFontStack {
		c.Export.Font = mustFontPreset("lxgw").CSSStack
	}
	c.MinerU.Token = cleanCredential(c.MinerU.Token)
	c.LLM.APIKey = cleanCredential(c.LLM.APIKey)
	c.MinerU.ModelVersion = strings.ToLower(strings.TrimSpace(c.MinerU.ModelVersion))
	if c.MinerU.ModelVersion != "pipeline" {
		c.MinerU.ModelVersion = "vlm"
	}
	c.LLM.Model = strings.TrimSpace(c.LLM.Model)
	c.LLM.BaseURL = strings.TrimRight(strings.TrimSpace(c.LLM.BaseURL), "/")
	if c.LLM.Concurrency < 1 {
		c.LLM.Concurrency = 1
	}
	if c.LLM.Concurrency > 8 {
		c.LLM.Concurrency = 8
	}
	// 规则预设：迁移旧版 user_global → 出厂预设；双预设升级迁移；保证
	// 至少一套、激活项有效、长度钳制
	if len(c.Rules.Presets) == 0 {
		text := DefaultRules
		if ug := strings.TrimSpace(c.Rules.UserGlobal); ug != "" {
			text += "\n\n用户补充规则（与上述规则同等效力，须一并遵守）：\n" + ug
		}
		presets := StockRulePresets()
		presets[0].Text = text
		c.Rules.Presets = presets
	}
	c.Rules.UserGlobal = ""
	for i := range c.Rules.Presets {
		p := &c.Rules.Presets[i]
		p.Name = strings.TrimSpace(strings.ReplaceAll(p.Name, "\n", " "))
		if len([]rune(p.Name)) > 20 {
			p.Name = string([]rune(p.Name)[:20])
		}
		if p.Name == "" {
			p.Name = "预设"
		}
	}
	migrateLegacyDefaultPreset(&c.Rules)
	migrateStockRulePresets(&c.Rules)
	for i := range c.Rules.Presets {
		p := &c.Rules.Presets[i]
		if strings.TrimSpace(p.Text) == "" {
			p.Text, _ = StockRuleText(p.Name)
		}
	}
	activeOK := false
	for _, p := range c.Rules.Presets {
		if p.Name == c.Rules.Active {
			activeOK = true
			break
		}
	}
	if !activeOK {
		c.Rules.Active = c.Rules.Presets[0].Name
	}
	// 归档根目录：空则默认 = 程序本体目录\Literature Library（便携式：程序与产出同在）
	c.Export.OutputDir = strings.TrimSpace(c.Export.OutputDir)
	if c.Export.OutputDir == "" {
		if exe, err := os.Executable(); err == nil {
			c.Export.OutputDir = filepath.Join(filepath.Dir(exe), "Literature Library")
		}
	}
	// 旧版落盘的 "user_fonts": null 载入后是 nil，归一化为空切片：
	// null 发到前端会让 FontList 的 list.map 崩溃，整条初始化链中断；须在校验两槽 UserFont 前完成。
	if c.UserFonts == nil {
		c.UserFonts = []UserFont{}
	}
	// 字体预设与两个槽位：先规范化 WebView2/浏览器槽位，再规范化自研槽位。
	c.normalizeExportFonts()
}

func (c *Config) normalizeExportFonts() {
	lxgw := mustFontPreset("lxgw")
	songti := mustFontPreset("songti")
	heiti := mustFontPreset("heiti")

	c.Export.Font = strings.TrimSpace(c.Export.Font)
	if c.Export.Font == legacyDefaultFontStack {
		c.Export.Font = lxgw.CSSStack
	}
	c.Export.FontPreset = strings.TrimSpace(c.Export.FontPreset)
	c.Export.UserFont = strings.TrimSpace(c.Export.UserFont)

	// 兼容 1.5.x 旧配置：若 WebView2 槽位存在有效已注册的 UserFont，则优先保留其真实生效的 custom 选择，
	// 避免旧配置里残留的内置 font_preset 键在归一化时覆盖用户已选字体。
	if c.Export.UserFont != "" && c.FindUserFont(c.Export.UserFont) != nil {
		origPreset := c.Export.FontPreset
		c.Export.FontPreset = "custom"
		if c.Export.Font == "" || isKnownYaheiStack(c.Export.Font) {
			switch origPreset {
			case "yahei", "heiti":
				c.Export.Font = heiti.CSSStack
			case "songti":
				c.Export.Font = songti.CSSStack
			default:
				if isKnownYaheiStack(c.Export.Font) {
					c.Export.Font = heiti.CSSStack
				} else {
					c.Export.Font = lxgw.CSSStack
				}
			}
		}
	} else {
		// 悬空/无效导入字体引用一律清除，再按内置预设或历史字体栈规则归位。
		c.Export.UserFont = ""
		switch c.Export.FontPreset {
		case "yahei":
			c.Export.FontPreset = "heiti"
			if c.Export.Font == "" || isBuiltinOrLegacyStack(c.Export.Font) {
				log.Printf("config: 迁移字体预设 yahei -> heiti（改写为系统黑体栈）")
				c.Export.Font = heiti.CSSStack
			} else {
				log.Printf("config: 迁移字体预设 yahei -> heiti（保留自定义 CSS 基础栈）")
			}
		case "heiti":
			if isKnownYaheiStack(c.Export.Font) {
				log.Printf("config: 迁移旧版黑体栈 -> 系统黑体栈")
				c.Export.Font = heiti.CSSStack
			} else if c.Export.Font == "" || isBuiltinOrLegacyStack(c.Export.Font) {
				c.Export.Font = heiti.CSSStack
			}
		case "songti":
			if c.Export.Font == "" || isBuiltinOrLegacyStack(c.Export.Font) {
				c.Export.Font = songti.CSSStack
			}
		case "lxgw":
			if c.Export.Font == "" || isBuiltinOrLegacyStack(c.Export.Font) {
				c.Export.Font = lxgw.CSSStack
			}
		case "custom":
			c.Export.FontPreset = "lxgw"
			c.Export.Font = lxgw.CSSStack
		default:
			switch {
			case isKnownYaheiStack(c.Export.Font):
				log.Printf("config: 按精确旧黑体定义迁移配置 -> heiti")
				c.Export.FontPreset = "heiti"
				c.Export.Font = heiti.CSSStack
			case strings.Contains(c.Export.Font, "SimSun"):
				c.Export.FontPreset = "songti"
			default:
				c.Export.FontPreset = "lxgw"
				if c.Export.Font == "" {
					c.Export.Font = lxgw.CSSStack
				}
			}
		}
	}

	c.Export.FontPresetTypst = strings.TrimSpace(c.Export.FontPresetTypst)
	c.Export.UserFontTypst = strings.TrimSpace(c.Export.UserFontTypst)
	switch c.Export.FontPresetTypst {
	case "songti", "heiti":
		c.Export.UserFontTypst = ""
	case "custom":
		if c.Export.UserFontTypst == "" || c.FindUserFont(c.Export.UserFontTypst) == nil {
			c.Export.FontPresetTypst = "songti"
			c.Export.UserFontTypst = ""
		}
	default:
		c.Export.FontPresetTypst = "songti"
		c.Export.UserFontTypst = ""
	}
}

// ValidateAndReport 返回可直接展示给用户的缺失项列表（用于启动自检）。
func (c *Config) ValidateAndReport() []string {
	var missing []string
	if strings.TrimSpace(c.MinerU.Token) == "" {
		missing = append(missing, "MinerU Token 未配置（设置 → 服务连接）")
	}
	return append(missing, c.ValidateLLMAndReport()...)
}

// ValidateLLMAndReport 仅检查翻译模型 API 是否配置完整（供不依赖 MinerU 的纯 MD 翻译使用）。
func (c *Config) ValidateLLMAndReport() []string {
	if strings.TrimSpace(c.LLM.BaseURL) == "" || strings.TrimSpace(c.LLM.APIKey) == "" || strings.TrimSpace(c.LLM.Model) == "" {
		return []string{"模型 API 地址 / API Key / 模型名未配置完整（设置 → 服务连接）"}
	}
	return nil
}

func cleanCredential(s string) string {
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), `"`))
	if len(s) >= 7 && strings.EqualFold(s[:7], "Bearer ") {
		s = s[7:]
	}
	return strings.TrimSpace(s)
}
