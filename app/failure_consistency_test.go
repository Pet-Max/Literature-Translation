package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/export"
	"literature-translation/internal/pipeline"
)

// 验证 App 层的暂停/退出取消原因隔离，以及失败导出后：
// 日志缓冲区（GUI 日志面板）、Pipeline 报告与 Task.ExportReport（GUI 卡片 JSON）读取的是同一份 Failure 记录。
func TestAppCancelCauseIsolationAndFailureRecordConsistency(t *testing.T) {
	t.Run("pause-vs-shutdown-cancel-cause", func(t *testing.T) {
		a := NewApp()
		a.ctx = context.Background()
		a.queue = NewTaskQueue(func(*Task) error { return nil })
		a.startQueueWorker()

		taskCtx, cancelTaskCause := context.WithCancelCause(a.queueCtx)
		a.queue.setCancelCurrent(func() { cancelTaskCause(export.ErrCancelUser) })
		a.queue.PauseNow()
		reason, userCanc, _ := export.CancelReasonFromContext(taskCtx)
		if reason != export.CancelReasonUser || !userCanc {
			t.Fatalf("PauseNow 应产生 user/true，实得 reason=%q user=%v", reason, userCanc)
		}

		// Shutdown 取消 queueCtx 应产生 shutdown/false（非用户主动暂停）。
		taskCtx2, cancel2 := context.WithCancelCause(a.queueCtx)
		defer cancel2(export.ErrCancelInternal)
		a.stopQueue()
		reason2, userCanc2, _ := export.CancelReasonFromContext(taskCtx2)
		if reason2 != export.CancelReasonShutdown || userCanc2 {
			t.Fatalf("Shutdown 应产生 shutdown/false，实得 reason=%q user=%v", reason2, userCanc2)
		}
	})

	t.Run("log-report-task-json-field-for-field-identical", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		if os.Getenv("LIT_TYPST_BIN") == "" && os.Getenv("TYPST_BIN") == "" {
			bundled := filepath.Join("..", "build", "tools", "typst.exe")
			if _, statErr := os.Stat(bundled); statErr == nil {
				t.Setenv("LIT_TYPST_BIN", bundled)
			}
		}
		a := NewApp()
		a.ctx = context.Background()
		a.logBuffer = nil

		// 用 Typst 严格模式拒绝 \def 宏触发真实跨进程导出失败（不 mock，不依赖浏览器，完整走通
		// pipeline -> supervisor -> worker 子进程 -> IPC -> pipeline -> App Task JSON & GUI 日志缓冲）。
		dir := t.TempDir()
		md := filepath.Join(dir, "doc.md")
		outPDF := filepath.Join(dir, "out.pdf")
		if err := os.WriteFile(md, []byte("# 标题\n\n$$\\def\\X{1}\\X$$\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := a.GetConfig()
		cfg.Export.Engine = export.EngineTypst
		cfg.Export.TwoColumn = false
		cfg.Export.TypstFormulaFallback = false
		pl, err := pipeline.New(cfg, pipeline.Callbacks{
			Log: func(level, msg string) { a.pushLog(level, msg) },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer pl.Close()
		pl.TaskID = "gui-task-001"

		_, exportErr := pl.ExportMD(context.Background(), md, outPDF, nil, nil)
		if exportErr == nil {
			t.Fatal("expected Typst formula_unsupported rejection")
		}
		if pl.LastExportReport == nil || pl.LastExportReport.Failure == nil {
			t.Fatalf("missing LastExportReport.Failure: %+v", pl.LastExportReport)
		}

		// 模拟 app.go runTask 将 LastExportReport 写入 Task 并序列化为前端接收的 JSON。
		task := Task{ID: pl.TaskID, ExportEngine: pl.LastExportReport.Engine}
		cp := *pl.LastExportReport
		task.ExportReport = &cp
		rawTask, err := json.Marshal(task)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Task
		if err := json.Unmarshal(rawTask, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.ExportReport == nil || decoded.ExportReport.Failure == nil {
			t.Fatalf("GUI Task JSON missing export_report.failure: %s", string(rawTask))
		}
		if *decoded.ExportReport.Failure != *pl.LastExportReport.Failure {
			t.Fatalf("GUI Task.ExportReport.Failure != Pipeline.LastExportReport.Failure:\ngui=%+v\npl =%+v",
				decoded.ExportReport.Failure, pl.LastExportReport.Failure)
		}

		// 核对 GUI 日志缓冲中恰好只有 1 条 error 级 export_failure_summary，且与 Task JSON 逐字段一致。
		var summaryLines []LogLine
		for _, line := range a.GetLogTail() {
			if strings.HasPrefix(line.Msg, "export_failure_summary ") {
				summaryLines = append(summaryLines, line)
			}
		}
		if len(summaryLines) != 1 || summaryLines[0].Level != "error" {
			t.Fatalf("GUI 日志缓冲应恰好含 1 条 error 级摘要，实得: %+v", summaryLines)
		}
		f := decoded.ExportReport.Failure
		if f.Engine != export.EngineTypst || f.Stage != "compile" || f.ProcessKind != "typst" ||
			f.ErrorCode != "formula_unsupported" || f.ErrorSource != "Typst" ||
			f.CancelReason != export.CancelReasonNone || f.UserCancelled || f.TimedOut || f.Published || f.Attempt < 1 {
			t.Fatalf("期望真实 Typst formula_unsupported 结构化分类，实得: %+v", f)
		}
		fields := map[string]string{}
		for _, tok := range strings.Fields(summaryLines[0].Msg)[1:] {
			if k, v, ok := strings.Cut(tok, "="); ok {
				fields[k] = v
			}
		}
		for k, want := range map[string]string{
			"engine":         f.Engine,
			"task_id":        f.TaskID,
			"stage":          f.Stage,
			"process_kind":   f.ProcessKind,
			"error_code":     f.ErrorCode,
			"error_source":   f.ErrorSource,
			"cancel_reason":  f.CancelReason,
			"user_cancelled": fmt.Sprintf("%t", f.UserCancelled),
			"timed_out":      fmt.Sprintf("%t", f.TimedOut),
			"staged_pdf":     fmt.Sprintf("%t", f.StagedPDF),
			"published":      fmt.Sprintf("%t", f.Published),
			"cleanup":        f.Cleanup,
			"attempt":        fmt.Sprintf("%d", f.Attempt),
			"gpu_exits":      fmt.Sprintf("%d", f.GPUExits),
		} {
			if fields[k] != want {
				t.Fatalf("GUI 日志与 Task JSON 字段 %q 不一致: log=%q task=%q", k, fields[k], want)
			}
		}
	})
}
