package export

import (
	"context"
	"fmt"
	"os"
	"strings"

	"literature-translation/internal/typstconv"
)

// 两遍法排版：成品文字边界门禁拒绝后，读取经字符墨迹边界确认越界的文字行记号，
// 通过 typstconv AST 仅在纯文本节点对无空白字母数字长串插入零宽换行机会（U+200B），
// 用同一命令重编译一次，再由同一门禁判定。门禁本身不变，第二次仍被拒绝时照常拒绝。

// typstSecondPassWithBreaks 在文字边界门禁以 firstErr 拒绝后执行一次重排。
// 只有在越界文字行中提取到允许补换行机会的独立长串、且 AST 转换实际命中至少一处时才重编译；
// 返回是否执行了第二次编译，以及第二次门禁的结论（nil 表示通过）。
// 第二次转换、编译或成品校验失败时返回 firstErr，仍按首次的拒绝原因交付。
func typstSecondPassWithBreaks(
	ctx context.Context,
	req workerRequest,
	typstBin, mainTyp string,
	compileArgs, env []string,
	reconvert func(breakTokens map[string]bool) (typstconv.DocResult, error),
	report *ExportReport,
	warn func(string),
	firstErr error,
) (bool, error) {
	runs, err := typstOverflowRuns(ctx, req.OutPDF)
	if err != nil || len(runs) == 0 {
		return false, nil
	}
	var tokens []string
	for _, r := range runs {
		tokens = append(tokens, r.Tokens...)
	}
	breakTokens := typstconv.CollectBreakTokens(tokens)
	if len(breakTokens) == 0 {
		return false, nil
	}
	// 只重写 main.typ 与重编 PDF；后续 eval 统计阶段重新读取更新后的 main.typ。
	// 外层 convRes 仍保留首次转换时的总公式/表格等基准统计（reconvert 仅增补断行点，不改变该基准数）。
	convRes, err := reconvert(breakTokens)
	if err != nil || convRes.Stats.BreakOpportunitiesInserted == 0 {
		return false, nil
	}
	if err := os.WriteFile(mainTyp, []byte(convRes.Typst), 0o600); err != nil {
		return false, nil
	}
	attemptCtx, cancelAttempt := context.WithTimeout(ctx, typstCompileTo)
	res := typstRunCmdFn(attemptCtx, typstBin, compileArgs, env, "")
	cancelAttempt()
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	lowerOut := strings.ToLower(res.stderr + "\n" + res.stdout)
	if res.err != nil || res.stdioTruncated || strings.TrimSpace(res.stderr) != "" || strings.Contains(lowerOut, "unknown font family") {
		return true, firstErr
	}
	if err := validateFinishedPDF(req.OutPDF); err != nil {
		return true, firstErr
	}
	if pages, err := typstPageCount(ctx, req.OutPDF); err != nil || pages < 1 {
		return true, firstErr
	}
	if err := typstCheckTextBounds(ctx, req.OutPDF); err != nil {
		return true, err
	}
	inserted := convRes.Stats.BreakOpportunitiesInserted
	summary := fmt.Sprintf("%d 处无空白长串已补换行机会后重排导出", inserted)
	report.AddDiagnostic(ContentDiagnostic{
		Code:     "layout_break_opportunities",
		Severity: "info",
		Count:    inserted,
		Summary:  summary,
	})
	if warn != nil {
		warn(summary)
	}
	return true, nil
}
