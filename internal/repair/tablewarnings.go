package repair

import "strings"

// Only messages in this vocabulary may be round-tripped through Markdown
// metadata. The comment itself is untrusted input, not a diagnostics channel.
const (
	warnRawLimit        = "HTML 表格原始单元格或行数超过安全上限，已拒绝导出"
	warnNestLimit       = "HTML 表格嵌套深度超过安全上限，无法验证内容完整性，已拒绝导出"
	warnNested          = "HTML 表格包含嵌套子表，已展平为单元格内分行内容，请核对结构"
	warnMalformed       = "HTML 表格存在未闭合行列标签，已按顺序保留单元格并停用原生合并"
	warnSpanClamp       = "HTML 表格存在非法或超限跨度属性，已保留单元格并停用原生合并"
	warnLateHead        = "HTML 表格 <thead> 位于表体之后，无法校验可重复表头，已按顺序保留并停用原生合并"
	warnNoRows          = "HTML 表格结构异常或无有效行，已保留可用标题内容"
	warnSparseGrid      = "HTML 表格理论网格、列数或稀疏膨胀超出安全预算，已按稀疏行保留单元格内容并停用二维网格"
	warnSpanOverlap     = "HTML 表格存在单元格跨度重叠，无法可靠恢复合并结构，已保留全部单元格内容"
	warnCrossGroup      = "HTML 表格存在跨行组（thead/tbody/tfoot）跨度，禁止跨区合并，已保留单元格内容并停用原生合并"
	warnSpanBounds      = "HTML 表格存在越界跨度（超出总行数或行组边界），禁止伪造合并，已保留单元格内容并停用原生合并"
	warnSparseSpan      = "HTML 表格跨度或规模超过网格上限，已按稀疏行保留单元格内容并停用二维网格"
	warnSparseLimit     = "HTML 表格稀疏输出超过安全字节预算，已拒绝导出"
	warnSparsePlacement = "HTML 稀疏表格存在重叠、跨组或越界跨度，无法确认列坐标，已拒绝导出"
)

// SafeTableWarning retains our generated messages and replaces any foreign
// or oversized warning with a fixed description. Never echo the input text.
func SafeTableWarning(s string) string {
	const unknown = "表格附有未知的结构告警，请核对原文"
	if s == "" {
		return ""
	}
	if len(s) > 2048 {
		return unknown
	}
	for _, msg := range strings.Split(s, "；") {
		switch msg {
		case warnRawLimit, warnNestLimit, warnNested, warnMalformed, warnSpanClamp,
			warnLateHead, warnNoRows, warnSparseGrid, warnSpanOverlap, warnCrossGroup,
			warnSpanBounds, warnSparseSpan, warnSparseLimit, warnSparsePlacement:
		default:
			return unknown
		}
	}
	return s
}
