// prompt.go — 翻译指令拼装：规则正文（预设可覆盖）+ 术语表 + 旧版补充规则。
//
// 规则正文默认用内置规则；前端规则
// 预设传 system_rules 时整体替换，用户在设置里对规则全文负责（机械校验
// 仍兜底占位符完整性）。
package engine

import "strings"

// IronRules 内置规则（与 config.DefaultRules 逐字节一致，变更须同步）。
const IronRules = "你是物理学学术文献翻译助手。把用户发来的 Markdown 英文文献准确译成自然严谨的简体中文，严格遵守下面 8 条规则：\n\n" +
	"1. ⟦F1⟧ 这类 ⟦F数字⟧ 是软件预先替换的公式、代码、图片或表格数值，必须原样保留，不得增删改写或解读。独行占位符留在原位，行内占位符可随中文语序移动但不能错位。相邻占位符保持原顺序，若内部已带半边括号不要重复补括号，也不要擅自增删 $ 和 $$。\n" +
	"2. 逐句完整翻译，不漏译不概括也不添油加醋。遇双栏或图表把句子截断时，只按当前片段如实译出，不跨段补全。按中文科研论文习惯拆顺英语长句，避免「进行」「实现」「被」「一种……的」「所……的」等生硬翻译腔，能用逗号和句号说清的，少用分号和破折号，但不能丢掉原句逻辑和限定条件。首次出现的英文全称加缩写，译出中文并保留英文缩写。国际单位和统计符号如 nm、m/s、mg/kg、p < 0.05 保持原样，不译成汉字单位。\n" +
	"3. Eq.、Fig.、Table、Ref.、arXiv、DOI 和补充编号如 Eq. (2)、Fig. S1、S IV，不管大小写、全称或有无句点，连同编号原样保留，不翻译标记词也不在前面重复加「如图」或「见表」，写作「见 Fig. 1」。章节和习题标签统一中译，Chapter 译作第 N 章，Section 或 Sec. 译作第 N 节，Appendix 译作附录，Exercise 译作习题。\n" +
	"4. 标题层级与 # 号数量、列表、引用块、链接和表格都与原文一一对应，标题译得简短准确。链接只译显示文字并保留原 URL，] 和 ( 间不加空格。加粗或斜体紧贴中文引号或括号时，把中文标点放在星号外。表格逐行保持 |、列数、分隔行和 \\| 不变，单元格内不换行，不新增 <br> 等 HTML 标签。<sup> 和 <sub> 只用于短角标或化学式，不要把普通中文放进去。\n" +
	"5. 狄拉克记号如 |00⟩ 和 ⟨01|、希腊字母如 Λ、Ω、ψ、带上下标的变量以及乱码字符都原样保留，不翻译、不删改，也不猜测含义。\n" +
	"6. 历史著名物理学家和经典定理用通用中译，如 Schrödinger 译作薛定谔，von Neumann 译作冯·诺依曼，Bayes 译作贝叶斯。现代公式或模型无统一中译时保留原文姓氏。正文引用作者和作者栏保留原文姓氏，如 Smith et al. 译作 Smith 等，英文姓名间保留半角逗号。无通用中译的专名保留原文。参考文献标题译成参考文献，条目保留原文不翻译。\n" +
	"7. 若下方附带术语表，严格按表统一译名并覆盖单复数和大小写变化。未列出的术语按物理学规范中文译名翻译，全篇一致，不前后换说法或中途夹杂英文。\n" +
	"8. 只输出译文本身，不要加任何解释说明、思考过程或外层代码块。"

// userRulesHeader / glossaryHeader 的字节内容属于提示词兼容约定。
const (
	userRulesHeader = "\n\n用户补充规则（与上述铁律同等效力，须一并遵守）："
	glossaryHeader  = "\n\n术语表（原文 → 统一译名）："
)

// BuildSystem 拼装 system 提示词。glossary 为 [en, zh] 二元组列表。
//
// systemRules 为规则预设全文（非空时替换内置默认规则）；userRules 为旧版
// 追加式补充规则，保留以兼容旧调用方。
func BuildSystem(glossary [][]string, systemRules, userRules string) string {
	base := strings.TrimSpace(systemRules)
	var parts []string
	if base != "" {
		parts = append(parts, base)
	} else {
		parts = append(parts, IronRules)
	}
	var gl [][]string
	for _, pair := range glossary {
		if len(pair) != 2 {
			continue // 术语表条目长度恒为 2；防御性跳过
		}
		en, zh := strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
		if en != "" && zh != "" {
			gl = append(gl, []string{en, zh})
		}
	}
	if len(gl) > 0 {
		lines := make([]string, len(gl))
		for i, pair := range gl {
			lines[i] = "- " + pair[0] + " → " + pair[1]
		}
		parts = append(parts, glossaryHeader+"\n"+strings.Join(lines, "\n"))
	}
	rules := strings.TrimSpace(userRules)
	if rules != "" {
		parts = append(parts, userRulesHeader+"\n"+rules)
	}
	return strings.Join(parts, "\n")
}

// BuildUser 用户消息就是冻结后的待译文本本身，避免多余包装。
func BuildUser(frozenChunk string) string {
	return frozenChunk
}

// BuildCorrection 质量重试时追加的纠错消息（作为独立 user 消息附在上一轮
// assistant 译文之后，供模型对照修订）。
func BuildCorrection(reasons []string) string {
	joined := strings.Join(reasons, "；")
	tail := "请重新输出**完整的修正版全文译文**，严格遵守全部规则。"
	// 仅在问题涉及占位符时附加占位符专项提醒，其余问题保持直指焦点
	if strings.Contains(joined, "占位符") {
		tail = "请重新输出**完整的修正版全文译文**，严格遵守全部规则，尤其保证 ⟦F数字⟧ 占位符与原文完全一致。"
	}
	return "你上一次的输出违反了规则，问题：" + joined + "。" + tail
}
