// Package markdownmeta 定义本项目生成的双语范围注释标记，不包含原始 HTML 权限。
// 新稿通过成对标记保护跨块双语范围，render 仅放行这些标记；
// 无标记旧稿的有界兼容识别由 printplan 单独处理。
package markdownmeta

import "strings"

const (
	BilingualStart = "<!--lit-bilingual:start-->"
	BilingualEnd   = "<!--lit-bilingual:end-->"
)

// BilingualPair 记录译文与原文的对应范围；注释在普通 Markdown 阅读器中不可见。
func BilingualPair(translated, quoted string) string {
	return BilingualStart + "\n\n" + strings.TrimSpace(translated) + "\n\n" +
		strings.TrimSpace(quoted) + "\n\n" + BilingualEnd + "\n"
}
