// rules_migration_test.go — 9 套多学科预设出厂种子与存量无损迁移测试：
// 现行原稿改名迁移不改正文（指纹零影响）、历史未编辑原稿一次性自动升版、
// v0/v1 无损追加 7 套具体学科预设、v2→v3 全 9 套原稿就地升版、绝不复活老用户主动删除的预设、
// 自定义同名预设与未应用草稿完整保留、严格幂等。
package config

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestDefaultSeedNinePresets 出厂种子：9 套预设齐备、物理第一且默认生效、通用学术第二。
func TestDefaultSeedNinePresets(t *testing.T) {
	c := Default()
	if len(c.Rules.Presets) != 9 {
		t.Fatalf("出厂预设数 = %d, 期望 9", len(c.Rules.Presets))
	}
	wantNames := []string{"物理", "通用学术", "计算机", "生物医学", "化学材料", "数学统计", "工程技术", "经管社科", "人文语言"}
	seenText := map[string]string{}
	for i, wantName := range wantNames {
		p := c.Rules.Presets[i]
		if p.Name != wantName {
			t.Fatalf("presets[%d].Name = %q, 期望 %q", i, p.Name, wantName)
		}
		if strings.TrimSpace(p.Text) == "" || !strings.Contains(p.Text, "⟦F1⟧") {
			t.Fatalf("预设 %q 正文为空或缺少占位符铁律", p.Name)
		}
		if prev, dup := seenText[p.Text]; dup {
			t.Fatalf("预设 %q 与 %q 正文完全重复", p.Name, prev)
		}
		seenText[p.Text] = p.Name
	}
	if c.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("第一套预设应为物理/DefaultRules")
	}
	if c.Rules.Presets[1].Text != GeneralRules {
		t.Fatal("第二套预设应为通用学术/GeneralRules")
	}
	if c.Rules.Active != "物理" || c.Rules.ActiveText() != DefaultRules {
		t.Fatalf("出厂 Active = %q, 期望 物理", c.Rules.Active)
	}
}

// TestMigrateLegacyStockPreset 老原版用户：单「默认」(现行内置原文) → 改名
// 「物理」且正文逐字节不变（指纹零影响），补挂「通用学术」并追加 7 套新增学科，Active 随迁。
func TestMigrateLegacyStockPreset(t *testing.T) {
	c := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"active":"默认","presets":[{"name":"默认","text":`+quote(DefaultRules)+`}]}}`), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 9 {
		t.Fatalf("迁移后预设数 = %d, 期望 9", len(c.Rules.Presets))
	}
	if c.Rules.Presets[0].Name != "物理" || c.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("老原版预设应改名物理、正文逐字节不变")
	}
	if c.Rules.Presets[1].Name != "通用学术" || c.Rules.Presets[1].Text != GeneralRules {
		t.Fatal("应补挂通用学术")
	}
	if c.Rules.Active != "物理" {
		t.Fatalf("Active = %q, 期望随迁为 物理", c.Rules.Active)
	}
	// 幂等：再次 Normalize 不得产生重复预设或改动
	c.Normalize()
	if len(c.Rules.Presets) != 9 || c.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("二次 Normalize 破坏了迁移结果")
	}
}

// TestMigrateLegacyEditedPreset 老自定义用户：「默认」正文被编辑过 →
// 原名原样保留、Active 不变，补挂「通用学术」与 7 套新增学科。
func TestMigrateLegacyEditedPreset(t *testing.T) {
	c := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"active":"默认","presets":[{"name":"默认","text":"我的自定义规则"}]}}`), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 9 {
		t.Fatalf("迁移后预设数 = %d, 期望 9", len(c.Rules.Presets))
	}
	if c.Rules.Presets[0].Name != "默认" || c.Rules.Presets[0].Text != "我的自定义规则" {
		t.Fatal("自定义预设被误动")
	}
	if c.Rules.Presets[1].Name != "通用学术" {
		t.Fatal("应补挂通用学术")
	}
	if c.Rules.Active != "默认" || c.Rules.ActiveText() != "我的自定义规则" {
		t.Fatal("Active 应保持不动")
	}
}

// TestMigrateNoResurrectDeletedPreset
//  1. v1 老用户已删掉「通用学术」（只剩物理、stock_version=1）：升 v3 时仅追加 7 套新增具体学科，
//     绝不复活老用户已删的「通用学术」（总数=8）；
//  2. v2 用户主动删掉部分学科预设后升级（stock_version=2）：仅就地升级保留项，绝不复活已删预设；
//  3. v3 用户主动删掉部分学科预设后再次加载（stock_version=3）：绝不复活任何已删预设。
func TestMigrateNoResurrectDeletedPreset(t *testing.T) {
	c := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"active":"物理","stock_version":1,"presets":[{"name":"物理","text":`+quote(DefaultRules)+`}]}}`), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 8 {
		t.Fatalf("v1 升 v3 不应复活已删通用学术，期望 1+7=8 套，实际 %d", len(c.Rules.Presets))
	}
	for _, p := range c.Rules.Presets {
		if p.Name == "通用学术" {
			t.Fatal("已删除的「通用学术」被错误复活")
		}
	}
	if c.Rules.StockVersion != stockRulesVersion {
		t.Fatalf("StockVersion = %d, 期望 %d", c.Rules.StockVersion, stockRulesVersion)
	}

	// v2 用户删除到只剩 1 套「物理」，升 v3 时绝不复活任何已删学科预设
	cV2 := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"active":"物理","stock_version":2,"presets":[{"name":"物理","text":`+quote(DefaultRules)+`}]}}`), cV2); err != nil {
		t.Fatal(err)
	}
	cV2.Normalize()
	if len(cV2.Rules.Presets) != 1 || cV2.Rules.Active != "物理" || cV2.Rules.StockVersion != stockRulesVersion {
		t.Fatalf("v2 升 v3 已删预设被复活：presets=%d ver=%d", len(cV2.Rules.Presets), cV2.Rules.StockVersion)
	}

	// v3 完成后用户删除到只剩 1 套「物理」，重新加载绝不复活任何学科预设
	cV3 := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"active":"物理","stock_version":3,"presets":[{"name":"物理","text":`+quote(DefaultRules)+`}]}}`), cV3); err != nil {
		t.Fatal(err)
	}
	cV3.Normalize()
	if len(cV3.Rules.Presets) != 1 || cV3.Rules.Active != "物理" {
		t.Fatalf("v3 已删预设被复活：presets=%d", len(cV3.Rules.Presets))
	}
}

// TestMigrateV1ToV2PreservesUserSameNameAndDrafts v1 老用户已自建同名「计算机」并带草稿：
// 升级至现行版本（v3）时 100% 保留用户「计算机」正文与草稿，仅追加其余 6 套新学科，且未编辑的 v1.6.1「通用学术」自动升版。
func TestMigrateV1ToV2PreservesUserSameNameAndDrafts(t *testing.T) {
	draft := "我的计算机草稿"
	c := Default()
	raw := `{"rules":{"active":"计算机","stock_version":1,"presets":[` +
		`{"name":"物理","text":` + quote(DefaultRules) + `},` +
		`{"name":"通用学术","text":` + quote(v161GeneralRules) + `},` +
		`{"name":"计算机","text":"用户自建计算机规则","draft_text":` + quote(draft) + `}` +
		`]}}`
	if err := json.Unmarshal([]byte(raw), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 9 {
		t.Fatalf("迁移后预设数 = %d, 期望 9", len(c.Rules.Presets))
	}
	if c.Rules.Active != "计算机" {
		t.Fatalf("Active = %q, 期望保留 计算机", c.Rules.Active)
	}
	if c.Rules.Presets[1].Text != GeneralRules {
		t.Fatal("未编辑的旧版通用学术原稿应自动升版至现行 GeneralRules")
	}
	if c.Rules.Presets[2].Name != "计算机" || c.Rules.Presets[2].Text != "用户自建计算机规则" {
		t.Fatalf("用户同名「计算机」预设被覆盖: %+v", c.Rules.Presets[2])
	}
	if c.Rules.Presets[2].DraftText == nil || *c.Rules.Presets[2].DraftText != draft {
		t.Fatalf("用户草稿丢失: %v", c.Rules.Presets[2].DraftText)
	}
}

// TestMigrateUserGlobalFold 用户补充规则折叠落入「物理」预设，其余 8 套随后。
func TestMigrateUserGlobalFold(t *testing.T) {
	c := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"user_global":"补充一条","active":"","presets":[]}}`), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 9 {
		t.Fatalf("空 presets 种子数 = %d, 期望 9", len(c.Rules.Presets))
	}
	if c.Rules.Presets[0].Name != "物理" ||
		!strings.Contains(c.Rules.Presets[0].Text, "补充一条") ||
		!strings.HasPrefix(c.Rules.Presets[0].Text, DefaultRules) {
		t.Fatal("user_global 应折叠进物理预设")
	}
	if c.Rules.Presets[1].Name != "通用学术" || c.Rules.Active != "物理" {
		t.Fatalf("Active=%q, presets[1]=%q", c.Rules.Active, c.Rules.Presets[1].Name)
	}
}

// TestPhysicsRulesFingerprintStable 现行原稿改名迁移前后生效正文与任务指纹一致性。
func TestPhysicsRulesFingerprintStable(t *testing.T) {
	legacy := Default()
	if err := json.Unmarshal([]byte(`{"rules":{"active":"默认","presets":[{"name":"默认","text":`+quote(DefaultRules)+`}]}}`), legacy); err != nil {
		t.Fatal(err)
	}
	before := legacy.Rules.ActiveText()
	legacy.Normalize()
	after := legacy.Rules.ActiveText()
	if before != after {
		t.Fatalf("迁移改变了生效正文（指纹将作废）")
	}
}

func quote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

const (
	v141PhysicsRules = "你是一名物理学/学术文献翻译引擎。把用户消息中的 Markdown 学术文本翻译成简体中文，严格遵守：\n\n" +
		"1. 只翻译自然语言文字；⟦F1⟧、⟦F2⟧ 这类 ⟦F数字⟧ 占位符（代表公式、代码、图片）必须原样保留：一个不能少、一个不能改、位置不能移动，也不要试图翻译或解读占位符内容。\n" +
		"2. Eq. (5)、Fig. 3、Table 1、Ref. [12]、arXiv:2306.00417、附录编号 S IV 等引用编号保留原样，不要翻译 Eq./Fig. 等标记。\n" +
		"3. Markdown 结构保持不变：标题层级（# 数量）、列表、引用块、加粗斜体、链接、表格与原文一一对应；标题译文务必简短。表格逐行保持竖线 | 与列数不变，只翻译单元格内的文字，单元格内的占位符原样保留。\n" +
		"4. 物理记号原样保留：狄拉克记号（|00⟩、⟨01|）、希腊字母（Λ、Ω、ψ）、上下标变量，以及无法识别的乱码字符——一律不翻译、不删除、不猜测含义、不改写。\n" +
		"5. 专有名词、人名按学界惯例处理：有通用中译的用中译（如 Schrödinger→薛定谔），没有的保留原文。\n" +
		"6. 术语严格按下方术语表统一译名。\n" +
		"7. 只输出译文本身。不要任何解释、前言、结语、代码围栏包裹。"
	v141GeneralRules = "你是一名学术文献翻译引擎。把用户消息中的 Markdown 学术文本翻译成简体中文，严格遵守：\n\n" +
		"1. 只翻译自然语言文字；⟦F1⟧、⟦F2⟧ 这类 ⟦F数字⟧ 占位符（代表公式、代码、图片）必须原样保留：一个不能少、一个不能改、位置不能移动，也不要试图翻译或解读占位符内容。\n" +
		"2. Eq. (5)、Fig. 3、Table 1、Ref. [12]、arXiv:2306.00417、附录编号 S IV 等引用编号保留原样，不要翻译 Eq./Fig. 等标记。\n" +
		"3. Markdown 结构保持不变：标题层级（# 数量）、列表、引用块、加粗斜体、链接、表格与原文一一对应；标题译文务必简短。表格逐行保持竖线 | 与列数不变，只翻译单元格内的文字，单元格内的占位符原样保留。\n" +
		"4. 学科记号原样保留：数学/物理记号（狄拉克记号 |00⟩、⟨01|、希腊字母 Λ、上下标变量）、化学式与上下标（H<sub>2</sub>O 一类）、生物命名法（斜体的拉丁学名 *E. coli*、基因名 *BRCA1* 保持斜体与原文、不译成俗名）、代码标识符（驼峰/下划线命名、API 与文件路径），以及无法识别的乱码字符——一律不翻译、不删除、不猜测含义、不改写。\n" +
		"5. 专有名词、人名按学界惯例处理：有通用中译的用中译（如 Schrödinger→薛定谔），没有的保留原文。\n" +
		"6. 术语严格按下方术语表统一译名。\n" +
		"7. 只输出译文本身。不要任何解释、前言、结语、代码围栏包裹。"
	v161PhysicsRules = "你是一名物理学/学术文献翻译引擎。将用户消息中的 Markdown 学术文本完整、准确地翻译为流畅严谨的简体中文，严格遵守：\n\n" +
		"1. 占位符与公式：⟦F1⟧、⟦F2⟧ 这类 ⟦F数字⟧ 占位符（代表公式、代码块、图片）必须原样保留，不得增删、改写或解读；独立成段的占位符保持原段落位置，行内占位符可随中文语序自然调整但须保持准确对应。不要擅自增删 $ / $$ 公式定界符。\n" +
		"2. 忠实与单位：逐句完整翻译，不遗漏、不概括、不增补；按中文学术习惯合理调整长难句语序。首次出现的「全称（缩写）」保留英文缩写；数值后的国际单位与统计记号（如 nm、m/s、mg/kg、p < 0.05）保持原符号，不译成汉字单位。\n" +
		"3. 引用与结构标签：Eq./Equation、Fig./FIG./Figure、Table/TABLE、Ref.、arXiv/DOI 及附录编号（如 Fig. S1、S IV）等交叉引用标记连同编号保留原样，不翻译标记词，也不在前面重复加「如图/见表」（写作「见 Fig. 1」而非「如图 Fig. 1」）；章节与习题标签统一中译（Chapter→第 N 章、Section/Sec.→第 N 节、Exercise→习题）。\n" +
		"4. Markdown 与表格：保持标题层级（# 数量）、列表、引用块、链接、表格与原文一一对应；标题译文简洁忠实。链接仅译显示文字，URL 保持原样且 ] 与 ( 间不加空格；加粗/斜体紧贴中文引号或括号时将全角标点置于标记外侧。表格逐行保持竖线 |、列数、分隔行及单元格内 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签；<sup>/<sub> 仅用于短角标或化学式，切勿将普通中文词句放入 <sup>/<sub> 内。\n" +
		"5. 物理记号与代码：狄拉克记号（|00⟩、⟨01|）、希腊字母（Λ、Ω、ψ）、上下标变量、行内代码（反引号 `...`），以及无法识别的乱码字符均原样保留，不翻译、不删除、不猜测含义、不改写。\n" +
		"6. 人名与专名：历史著名学者与定名概念统一采用学界通用中译（如 Schrödinger→薛定谔、von Neumann→冯·诺依曼、Bayes→贝叶斯）；正文引用的论文作者与作者栏保留原文姓氏（如 Smith et al.→Smith 等），英文姓名间保留半角逗号；无通用中译的专名保留原文。若遇参考文献条目，保留原文不译。\n" +
		"7. 术语统一：若下方提供术语表，严格按表统一译名（含单复数与大小写变体）；未列出的专业术语采用该学科规范中文译名并保持全篇前后一致，不随意混用不同译法或中途夹杂英文原词。\n" +
		"8. 只输出译文本身。不要任何解释、前言、结语、思考过程或外层代码围栏包裹。"
	v161GeneralRules = "你是一名学术文献翻译引擎。将用户消息中的 Markdown 学术文本完整、准确地翻译为流畅严谨的简体中文，严格遵守：\n\n" +
		"1. 占位符与公式：⟦F1⟧、⟦F2⟧ 这类 ⟦F数字⟧ 占位符（代表公式、代码块、图片）必须原样保留，不得增删、改写或解读；独立成段的占位符保持原段落位置，行内占位符可随中文语序自然调整但须保持准确对应。不要擅自增删 $ / $$ 公式定界符。\n" +
		"2. 忠实与单位：逐句完整翻译，不遗漏、不概括、不增补；按中文学术习惯合理调整长难句语序。首次出现的「全称（缩写）」保留英文缩写；数值后的国际单位与统计记号（如 nm、m/s、mg/kg、p < 0.05）保持原符号，不译成汉字单位。\n" +
		"3. 引用与结构标签：Eq./Equation、Fig./FIG./Figure、Table/TABLE、Ref.、arXiv/DOI 及附录编号（如 Fig. S1、S IV）等交叉引用标记连同编号保留原样，不翻译标记词，也不在前面重复加「如图/见表」（写作「见 Fig. 1」而非「如图 Fig. 1」）；章节与习题标签统一中译（Chapter→第 N 章、Section/Sec.→第 N 节、Exercise→习题）。\n" +
		"4. Markdown 与表格：保持标题层级（# 数量）、列表、引用块、链接、表格与原文一一对应；标题译文简洁忠实。链接仅译显示文字，URL 保持原样且 ] 与 ( 间不加空格；加粗/斜体紧贴中文引号或括号时将全角标点置于标记外侧。表格逐行保持竖线 |、列数、分隔行及单元格内 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签；<sup>/<sub> 仅用于短角标或化学式，切勿将普通中文词句放入 <sup>/<sub> 内。\n" +
		"5. 学科记号与代码：行内代码（反引号 `...`）、代码标识符与文件路径、数学/物理记号（|00⟩、⟨01|、希腊字母、上下标变量）、化学式（H<sub>2</sub>O）、生物拉丁学名与基因名斜体（*E. coli*、*BRCA1*），以及无法识别的乱码字符均原样保留，不翻译、不删除、不猜测含义、不改写。\n" +
		"6. 人名与专名：历史著名学者与定名概念统一采用学界通用中译（如 Schrödinger→薛定谔、von Neumann→冯·诺依曼、Bayes→贝叶斯）；正文引用的论文作者与作者栏保留原文姓氏（如 Smith et al.→Smith 等），英文姓名间保留半角逗号；无通用中译的专名保留原文。若遇参考文献条目，保留原文不译。\n" +
		"7. 术语统一：若下方提供术语表，严格按表统一译名（含单复数与大小写变体）；未列出的专业术语采用该学科规范中文译名并保持全篇前后一致，不随意混用不同译法或中途夹杂英文原词。\n" +
		"8. 只输出译文本身。不要任何解释、前言、结语、思考过程或外层代码围栏包裹。"
)

// TestMigrateStockPresetsAutoUpgrade 精确匹配出厂原名与历史内置原稿的预设一次性自动升级，
// 自定义命名预设、用户修改过任意字符的预设及未应用草稿完整保留；置位后不再被覆盖。
func TestMigrateStockPresetsAutoUpgrade(t *testing.T) {
	c := Default()
	draft := "用户尚未应用的草稿"
	custom := v141PhysicsRules + " "
	crlfPhys := strings.ReplaceAll(v141PhysicsRules, "\n", "\r\n")
	raw := `{"rules":{"active":"通用学术","presets":[` +
		`{"name":"物理","text":` + quote(crlfPhys) + `,"draft_text":` + quote(draft) + `},` +
		`{"name":"通用学术","text":` + quote(v141GeneralRules) + `},` +
		`{"name":"物理旧版备份","text":` + quote(v141PhysicsRules) + `},` +
		`{"name":"物理副本","text":` + quote(custom) + `}` +
		`]}}`
	if err := json.Unmarshal([]byte(raw), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 11 {
		t.Fatalf("预设数 = %d, 期望 4+7=11", len(c.Rules.Presets))
	}
	if c.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("未编辑物理原稿（CRLF）应自动升级为新版 DefaultRules")
	}
	// 同步验证 v1.6.1 物理原稿（stock_version=1）升至现行版本（v3）时同样自动升版为 DefaultRules
	cPhys := Default()
	rawPhys := `{"rules":{"active":"物理","stock_version":1,"presets":[{"name":"物理","text":` + quote(v161PhysicsRules) + `}]}}`
	if err := json.Unmarshal([]byte(rawPhys), cPhys); err != nil {
		t.Fatal(err)
	}
	cPhys.Normalize()
	if cPhys.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("v1.6.1 未编辑物理原稿升至现行版本时应自动升版为现行 DefaultRules")
	}
	if c.Rules.Presets[0].DraftText == nil || *c.Rules.Presets[0].DraftText != draft {
		t.Fatalf("迁移丢失或改动了未应用草稿: %v", c.Rules.Presets[0].DraftText)
	}
	if c.Rules.Presets[1].Text != GeneralRules {
		t.Fatal("未编辑通用学术原稿应自动升级为新版 GeneralRules")
	}
	if c.Rules.Presets[2].Text != v141PhysicsRules {
		t.Fatal("自定义命名预设即使正文匹配历史原稿也不应被自动升级覆盖")
	}
	if c.Rules.Presets[3].Text != custom {
		t.Fatal("用户改动 1 字符的自定义预设不应被覆盖")
	}
	if c.Rules.Active != "通用学术" || c.Rules.ActiveText() != GeneralRules {
		t.Fatalf("Active = %q, 期望 通用学术", c.Rules.Active)
	}
	if c.Rules.StockVersion != stockRulesVersion {
		t.Fatalf("StockVersion = %d, 期望 %d", c.Rules.StockVersion, stockRulesVersion)
	}
	c.Normalize()
	if len(c.Rules.Presets) != 11 || c.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("二次 Normalize 破坏了升级迁移结果")
	}

	// 一次性迁移完成后，用户主动写回历史文案并经 JSON 往返不得再被覆盖
	c.Rules.Presets[0].Text = v141PhysicsRules
	saved, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	cReloaded := Default()
	if err := json.Unmarshal(saved, cReloaded); err != nil {
		t.Fatal(err)
	}
	cReloaded.Normalize()
	if cReloaded.Rules.Presets[0].Text != v141PhysicsRules {
		t.Fatal("已完成一次性迁移后，用户主动写回的历史规则不应被再次覆盖")
	}
}

// TestMigrateV2ToV3AllNinePresetsAndProtection v1.6.2 (stock_version=2) 升 v3：
//   - 全部 9 套未编辑原稿（含 CRLF 换行）自动就地升版至现行文案；
//   - 用户主动删掉的学科预设绝不复活；
//   - 用户改过 1 字符的学科预设、自定义命名预设、Active 与未应用草稿完整保留。
func TestMigrateV2ToV3AllNinePresetsAndProtection(t *testing.T) {
	const (
		v162Clause1       = "1. ⟦F1⟧ 这类 ⟦F数字⟧ 是软件预先替换的公式、代码、图片或表格数值，必须原样保留，不得增删改写或解读。独行占位符留在原位，行内占位符可随中文语序移动但不能错位。相邻占位符保持原顺序，若内部已带半边括号不要重复补括号，也不要擅自增删 $ 和 $$。\n"
		v162Clause4Prefix = "4. 标题层级与 # 号数量、列表、引用块、链接和表格都与原文一一对应，标题译得简短准确。链接只译显示文字并保留原 URL，] 和 ( 间不加空格。加粗或斜体紧贴中文引号或括号时，把中文标点放在星号外。表格逐行保持 |、列数、分隔行和 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签。<sup> 和 <sub> "
	)
	toV162 := func(curr string) string {
		s := strings.Replace(curr, sharedRuleClause1, v162Clause1, 1)
		s = strings.Replace(s, sharedRuleClause4Prefix, v162Clause4Prefix, 1)
		if s == curr {
			t.Fatal("构造 v1.6.2 历史预设失败")
		}
		return s
	}

	// 1. 全部 9 套未编辑的 v1.6.2 原稿（含 CRLF）在 stock_version=2 时全部就地升版至现行文案
	stock := StockRulePresets()
	v2Presets := make([]RulePreset, 0, len(stock))
	for i, p := range stock {
		oldText := toV162(p.Text)
		if i%2 == 0 {
			oldText = strings.ReplaceAll(oldText, "\n", "\r\n")
		}
		v2Presets = append(v2Presets, RulePreset{Name: p.Name, Text: oldText})
	}
	cAll := Default()
	cAll.Rules = Rules{Active: "人文语言", StockVersion: 2, Presets: v2Presets}
	cAll.Normalize()
	if len(cAll.Rules.Presets) != 9 || cAll.Rules.StockVersion != stockRulesVersion {
		t.Fatalf("v2→v3 全量升版后 presets=%d ver=%d", len(cAll.Rules.Presets), cAll.Rules.StockVersion)
	}
	for i, want := range stock {
		if cAll.Rules.Presets[i].Text != want.Text {
			t.Errorf("预设 %q 未从 v1.6.2 原稿自动升版", want.Name)
		}
	}
	if cAll.Rules.Active != "人文语言" {
		t.Fatalf("Active = %q, 期望保留 人文语言", cAll.Rules.Active)
	}

	// 2. v2 用户删除了 6 套预设、改动了「生物医学」1 个字符、保留「计算机」未改且带草稿、新增自定义备份
	draft := "计算机草稿"
	editedBio := toV162(BiomedicalRules) + " "
	v162CS := toV162(ComputerScienceRules)
	cPartial := Default()
	cPartial.Rules = Rules{
		Active:       "计算机",
		StockVersion: 2,
		Presets: []RulePreset{
			{Name: "计算机", Text: v162CS, DraftText: &draft},
			{Name: "生物医学", Text: editedBio},
			{Name: "计算机旧版备份", Text: v162CS},
		},
	}
	cPartial.Normalize()
	if len(cPartial.Rules.Presets) != 3 {
		t.Fatalf("v2→v3 不应复活已删预设，期望 3 套，实际 %d", len(cPartial.Rules.Presets))
	}
	if cPartial.Rules.Presets[0].Text != ComputerScienceRules {
		t.Fatal("未编辑的 v1.6.2「计算机」原稿应就地升版")
	}
	if cPartial.Rules.Presets[0].DraftText == nil || *cPartial.Rules.Presets[0].DraftText != draft {
		t.Fatalf("v2→v3 迁移丢失草稿: %v", cPartial.Rules.Presets[0].DraftText)
	}
	if cPartial.Rules.Presets[1].Text != editedBio {
		t.Fatal("用户改动 1 字符的「生物医学」预设不应被覆盖")
	}
	if cPartial.Rules.Presets[2].Text != v162CS {
		t.Fatal("自定义命名备份预设不应被自动升版覆盖")
	}
}

// TestEmptyPresetTextFallbackByName 空正文按预设名区分兜底源：各内置学科→各自出厂正文，自定义→GeneralRules。
func TestEmptyPresetTextFallbackByName(t *testing.T) {
	c := Default()
	raw := `{"rules":{"active":"物理","stock_version":2,"presets":[` +
		`{"name":"物理","text":"  "},` +
		`{"name":"通用学术","text":""},` +
		`{"name":"生物医学","text":""},` +
		`{"name":"人文语言","text":"\n"},` +
		`{"name":"自定义","text":"\n"}` +
		`]}}`
	if err := json.Unmarshal([]byte(raw), c); err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if c.Rules.Presets[0].Text != DefaultRules {
		t.Fatal("空正文物理预设应兜底 DefaultRules")
	}
	if c.Rules.Presets[1].Text != GeneralRules {
		t.Fatal("空正文通用学术预设应兜底 GeneralRules")
	}
	if c.Rules.Presets[2].Text != BiomedicalRules {
		t.Fatal("空正文生物医学预设应兜底 BiomedicalRules")
	}
	if c.Rules.Presets[3].Text != HumanitiesRules {
		t.Fatal("空正文人文语言预设应兜底 HumanitiesRules")
	}
	if c.Rules.Presets[4].Text != GeneralRules {
		t.Fatal("空正文自定义预设应兜底 GeneralRules")
	}
}

func TestGlossaryLegacyStockMigration(t *testing.T) {
	// 1. 老版本未改动过的单条出厂默认术语（Schrödinger equation → 薛定谔方程）应一次性迁空
	c := Default()
	c.Glossary = []Term{{En: "Schrödinger equation", Zh: "薛定谔方程"}}
	c.GlossaryVersion = 0
	c.Normalize()
	if len(c.Glossary) != 0 || c.GlossaryVersion != currentGlossaryVersion {
		t.Fatalf("legacy stock glossary should migrate to empty, got len=%d ver=%d", len(c.Glossary), c.GlossaryVersion)
	}

	// 2. 用户自行重新添加相同词条（GlossaryVersion 已置位）或包含其他自定义词条，绝不清除
	c.Glossary = []Term{{En: "Schrödinger equation", Zh: "薛定谔方程"}}
	c.Normalize()
	if len(c.Glossary) != 1 {
		t.Fatalf("user-readded glossary after migration must be preserved, got %+v", c.Glossary)
	}

	c2 := Default()
	c2.Glossary = []Term{{En: "Schrödinger equation", Zh: "薛定谔方程"}, {En: "Hamiltonian", Zh: "哈密顿量"}}
	c2.GlossaryVersion = 0
	c2.Normalize()
	if len(c2.Glossary) != 2 {
		t.Fatalf("user-customized glossary must not be cleared on migration, got %+v", c2.Glossary)
	}

	// 3. 老版本默认术语下方仅残留空白草稿行（GlossaryRows 含空行），仍应正常迁空
	c3 := Default()
	c3.Glossary = []Term{{En: "Schrödinger equation", Zh: "薛定谔方程"}}
	rowsWithBlank := []Term{{En: "Schrödinger equation", Zh: "薛定谔方程"}, {En: "", Zh: ""}}
	c3.GlossaryRows = &rowsWithBlank
	c3.GlossaryVersion = 0
	c3.Normalize()
	if len(c3.Glossary) != 0 || (c3.GlossaryRows != nil && len(*c3.GlossaryRows) != 0) || c3.GlossaryVersion != currentGlossaryVersion {
		t.Fatalf("legacy stock glossary with blank draft row should migrate to empty, got glossary=%+v rows=%+v ver=%d", c3.Glossary, c3.GlossaryRows, c3.GlossaryVersion)
	}
}

// TestStockPresetsStyleAndContracts 锁定全部 9 套出厂规则的语言风格纪律、通用性与引擎/规格契约：
// 禁用分号/全角括号/破折号/AI 冒号小标题、顿号与字数上限、反翻译腔与标点提醒。
func TestStockPresetsStyleAndContracts(t *testing.T) {
	reColonHeader := regexp.MustCompile(`(?m)^[1-8]\.\s+[^。\n]{1,12}：`)
	reChineseSlash := regexp.MustCompile(`[\p{Han}]/[\p{Han}]`)
	requiredTokens := []string{
		"⟦F1⟧", "⟦F数字⟧", "$", "$$", "#", "|", `\|`, "<sup>", "<sub>", "<br>",
		"参考文献", "术语表", "Fig.", "Table", "Eq.", "Section", "第 N 节",
		"生硬翻译腔", "少用分号和破折号",
	}

	presets := StockRulePresets()
	if len(presets) != 9 {
		t.Fatalf("出厂预设数 = %d, 期望 9", len(presets))
	}

	for _, p := range presets {
		txt := p.Text
		if strings.ContainsAny(txt, "；;") {
			t.Errorf("预设 %q 含禁用分号", p.Name)
		}
		if strings.ContainsAny(txt, "（）") {
			t.Errorf("预设 %q 含禁用中文全角括号", p.Name)
		}
		if strings.Contains(txt, "——") {
			t.Errorf("预设 %q 含禁用破折号", p.Name)
		}
		if reColonHeader.MatchString(txt) {
			t.Errorf("预设 %q 含禁用 AI 冒号小标题", p.Name)
		}
		if reChineseSlash.MatchString(txt) {
			t.Errorf("预设 %q 含中文斜杠拼接词", p.Name)
		}
		if n := strings.Count(txt, "、"); n > 36 {
			t.Errorf("预设 %q 顿号过多: %d (上限 36)", p.Name, n)
		}
		if runes := utf8.RuneCountInString(txt); runes < 700 || runes > 1350 {
			t.Errorf("预设 %q 字数越界: %d (期望 700..1350)", p.Name, runes)
		}
		for _, tok := range requiredTokens {
			if !strings.Contains(txt, tok) {
				t.Errorf("预设 %q 缺少必备铁律/风格标记 %q", p.Name, tok)
			}
		}
	}

	// 物理默认规则必备标记契约
	for _, tok := range []string{"Fig. S1", "Eq. (2)", "Section", "第 N 节"} {
		if !strings.Contains(DefaultRules, tok) {
			t.Errorf("DefaultRules 缺少必备标记 %q", tok)
		}
	}

	// 通用学术定位：必须为全学科总纲，不得写「跨学科」
	if !strings.HasPrefix(GeneralRules, "你是通用学术文献翻译助手") {
		t.Errorf("GeneralRules 开头应为全学科通用定位，实际: %q", GeneralRules[:min(30, len(GeneralRules))])
	}
	if strings.Contains(GeneralRules, "跨学科") {
		t.Error("GeneralRules 不应包含「跨学科」字样")
	}

	// 人文语言必须显式禁止翻译 Fig./Table/Eq.
	if !strings.Contains(HumanitiesRules, "不翻译标记词") {
		t.Error("HumanitiesRules 必须显式包含「不翻译标记词」防漏译条款")
	}
}
