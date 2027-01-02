package typstconv

import (
	"regexp"
	"strings"
)

const (
	// BreakMinTokenLen 是允许补充零宽换行机会的最短纯字母数字串长度。
	BreakMinTokenLen = 20
	// BreakEveryChars 是每隔多少个字符插入一个零宽换行机会（U+200B）。
	BreakEveryChars = 12
)

var (
	breakAlnumRe      = regexp.MustCompile(`[A-Za-z0-9]+`)
	breakDomainLikeRe = regexp.MustCompile(`^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+$`)
	breakDomainTLDs   = map[string]bool{
		"com": true, "org": true, "net": true, "edu": true, "gov": true,
		"io": true, "co": true, "cn": true, "uk": true, "de": true,
		"fr": true, "jp": true, "ai": true, "app": true, "dev": true,
		"info": true, "biz": true, "ac": true, "html": true, "htm": true,
		"pdf": true,
	}
)

// isHexHash 报告 s 是否为常见十六进制摘要（长度 ≥ 32、全为十六进制字符，且同时含数字与字母）。
func isHexHash(s string) bool {
	if len(s) < 32 {
		return false
	}
	hasDigit, hasHexAlpha := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
			hasHexAlpha = true
		default:
			return false
		}
	}
	return hasDigit && hasHexAlpha
}

// isBareDomainToken 报告 tok 是否为类似 example.org / sub.domain.edu 的裸域名或带常见扩展名的文件名。
func isBareDomainToken(tok string) bool {
	if !breakDomainLikeRe.MatchString(tok) {
		return false
	}
	dot := strings.LastIndexByte(tok, '.')
	if dot < 0 || dot+1 >= len(tok) {
		return false
	}
	return breakDomainTLDs[strings.ToLower(tok[dot+1:])]
}

// CollectBreakTokens 从越界文字行记号中提取允许在纯文本节点补充换行机会的纯字母数字长串。
// 排除 URL、DOI、邮箱、正反斜杠路径、不区分大小写的 www. 开头记号、裸域名与十六进制摘要。
func CollectBreakTokens(tokens []string) map[string]bool {
	var out map[string]bool
	for _, tok := range tokens {
		if strings.ContainsAny(tok, `/:@\`) {
			continue
		}
		trimmed := strings.Trim(tok, "()[]{}<>\"'`,.;:!?")
		if strings.HasPrefix(strings.ToLower(trimmed), "www.") || isBareDomainToken(trimmed) {
			continue
		}
		for _, part := range breakAlnumRe.FindAllString(tok, -1) {
			if len(part) < BreakMinTokenLen || isHexHash(part) {
				continue
			}
			if out == nil {
				out = make(map[string]bool)
			}
			out[part] = true
		}
	}
	return out
}

func isASCIIAlnumByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// insertZeroWidthBreaks 每隔 BreakEveryChars 个字符向纯 ASCII 串 s 插入一个 U+200B。
func insertZeroWidthBreaks(s string) string {
	var b strings.Builder
	b.Grow(len(s) + (len(s)/BreakEveryChars)*3)
	for i := 0; i < len(s); i += BreakEveryChars {
		if i > 0 {
			b.WriteString("\u200B")
		}
		end := i + BreakEveryChars
		if end > len(s) {
			end = len(s)
		}
		b.WriteString(s[i:end])
	}
	return b.String()
}

// insertBreakOpportunitiesInPlain 仅对纯文本节点中与 breakTokens 完全相等的独立字母数字串
// 插入零宽换行机会（前后紧邻字母数字时不改写），返回改写后的文本与命中的串数。
func insertBreakOpportunitiesInPlain(plain string, breakTokens map[string]bool) (string, int) {
	if len(breakTokens) == 0 || len(plain) < BreakMinTokenLen {
		return plain, 0
	}
	var b strings.Builder
	inserted := 0
	last := 0
	for i := 0; i < len(plain); {
		if !isASCIIAlnumByte(plain[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(plain) && isASCIIAlnumByte(plain[j]) {
			j++
		}
		if j-i >= BreakMinTokenLen && breakTokens[plain[i:j]] {
			if inserted == 0 {
				b.Grow(len(plain) + 32)
			}
			b.WriteString(plain[last:i])
			b.WriteString(insertZeroWidthBreaks(plain[i:j]))
			last = j
			inserted++
		}
		i = j
	}
	if inserted == 0 {
		return plain, 0
	}
	b.WriteString(plain[last:])
	return b.String(), inserted
}
