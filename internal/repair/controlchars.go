// 控制码还原：按 PDF 文本层锚定回填希腊字母等。
package repair

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------- 控制码

// fixControlChars 把解析输出里的控制码（C0 \x00–\x1F 排除制表/换行、DEL \x7F 及 C1 \u0080–\u009F）
// 按 PDF 文本层锚定还原：OT1 编码里 \x03=Λ、\x08=Φ 等（"three-level Λ
// system" 在 MD 里是 "three-level \x03 system"）。取损伤处前后各 2 个词
// 在原文中定位间隙字符；间隙是字母则回填，原文该处为空则删除；无法锚定的
// 控制码一律剥除并记录警告，防止 NUL 或脏控制码残留污染下游流程。
func fixControlChars(md, orig string, st *Stats) string {
	ctrlRe := regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f\x{0080}-\x{009f}]`)
	locs := ctrlRe.FindAllStringIndex(md, -1)
	if len(locs) == 0 {
		return md
	}
	// 从后往前替换避免位移
	type repl struct {
		start, end int
		text       string
		note       string
	}
	var repls []repl
	for _, l := range locs {
		ch, _ := utf8.DecodeRuneInString(md[l[0]:l[1]])
		before := contextWords(maskMathForContext(md[:l[0]]), false, 2)
		after := contextWords(maskMathForContext(md[l[1]:]), true, 2)
		n := -1
		mid := ""
		if len(before)+len(after) > 0 {
			mid, n = controlAnchor(orig, before, after)
		}
		switch {
		case n == 1:
			repls = append(repls, repl{l[0], l[1], mid,
				fmt.Sprintf("控制码 U+%04X → %q", ch, mid)})
		case n == 0:
			repls = append(repls, repl{l[0], l[1], "",
				fmt.Sprintf("控制码 U+%04X 删除（原文该处无字符）", ch)})
		case ch == 0:
			// NUL 字节在任何 Markdown 中都不合法，且会破坏 freeze 的 \x00 哨兵
			repls = append(repls, repl{l[0], l[1], "",
				"控制码 U+0000 清除（无法锚定，防 NUL 泄漏）"})
		case ch == '\x0b' || ch == '\x0c' || (ch >= '\x1c' && ch <= '\x1f'):
			// 垂直制表/换页/分隔符仅为版式控制符，无法锚定时直接清除（如 <sup>\x0c1,2</sup>）
			repls = append(repls, repl{l[0], l[1], "",
				fmt.Sprintf("控制码 U+%04X 清除（版式/分隔控制符）", ch)})
		default:
			// 其余无法唯一锚定的 C0/DEL/C1 控制码同样非法于 Markdown/XML/Typst，
			// 清空字符本身（不写入占位符）并保留疑缺符号诊断以供核对原 PDF。
			repls = append(repls, repl{l[0], l[1], "",
				fmt.Sprintf("控制码 U+%04X 清除（无法唯一锚定，疑有 PDF 字符映射缺失，锚 %v|%v 命中 %d 处）",
					ch, before, after, n)})
		}
	}
	for i := len(repls) - 1; i >= 0; i-- {
		r := repls[i]
		md = md[:r.start] + r.text + md[r.end:]
		st.Ctrl++
		st.detail(r.note)
	}
	return md
}

// maskMathForContext 屏蔽公式定界区内的 LaTeX 命令词，避免控制码紧邻公式时
// 取到原文里不存在的 \ldots/l/n 等命令名造成锚定失败。
func maskMathForContext(s string) string {
	s = dispRe.ReplaceAllString(s, " ")
	return inlineRe.ReplaceAllString(s, " ")
}

// controlAnchor 在原文中找 before 词与 after 词夹出的间隙字符。
// 返回间隙内容（可能为空串）与唯一性（-1=未命中，0=唯一且为空，
// 1=唯一字符，>1=多义）。
func controlAnchor(orig string, before, after []string) (string, int) {
	sep := `[^\p{L}]+` // 词间分隔：任何非字母（连字符、空格等），不得吞掉希腊字母
	var b strings.Builder
	b.WriteString(`(?i)`)
	for i, w := range before {
		b.WriteString(`\b` + regexp.QuoteMeta(w) + `\b`)
		if i+1 < len(before) {
			b.WriteString(sep)
		}
	}
	// 间隙段不得吞掉数字（\p{N}）或数学/通用符号（\p{S}），否则会误判为“唯一空隙”并静默删除缺失数字/符号告警。
	if len(before) == 0 {
		b.WriteString(`(?:(?:^|[^\p{L}\p{N}\p{S}]+)(\p{L}+)?|[^\p{L}\p{N}\p{S}]*(\p{S}+))[^\p{L}\p{N}\p{S}]*`)
	} else {
		b.WriteString(`(?:[^\p{L}\p{N}\p{S}]+(\p{L}+)?|[^\p{L}\p{N}\p{S}]*(\p{S}+))[^\p{L}\p{N}\p{S}]*`)
	}
	for i, w := range after {
		b.WriteString(`\b` + regexp.QuoteMeta(w) + `\b`)
		if i+1 < len(after) {
			b.WriteString(sep)
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return "", -1
	}
	ms := re.FindAllStringSubmatch(orig, -1)
	if len(ms) == 0 {
		return "", -1
	}
	mid := ""
	uniq := true
	for i, m := range ms {
		v := strings.TrimSpace(m[1] + m[2])
		if i == 0 {
			mid = v
		} else if mid != v {
			uniq = false
		}
	}
	if !uniq {
		return "", 2
	}
	if mid == "" {
		return "", 0
	}
	// 间隙必须是单一字母类字符（希腊/拉丁等），多字符或含符号不碰
	rs := []rune(mid)
	if len(rs) != 1 || !unicode.IsLetter(rs[0]) {
		return "", 2
	}
	return mid, 1
}
