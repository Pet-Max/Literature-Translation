package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/export"
	"literature-translation/internal/pipeline"
)

func TestAppPauseShutdownNeverHidesCriticalFailures(t *testing.T) {
	t.Run("pause-requested-and-shutdown-never-swallow-cleanup-guard-probe-or-locked-engine-failure", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			err      error
			report   *export.ExportReport
			shutdown bool
			paused   bool
		}{
			{
				name:   "ErrCleanup-while-pause-requested",
				err:    errors.Join(export.ErrCancelUser, export.ErrCleanup),
				paused: true,
			},
			{
				name:     "ErrCleanup-during-shutdown",
				err:      errors.Join(context.Canceled, export.ErrCleanup),
				shutdown: true,
			},
			{
				name:   "ErrMemoryGuard-while-pause-requested",
				err:    export.ErrMemoryGuard,
				paused: true,
			},
			{
				name:   "ErrMemoryProbe-while-pause-requested",
				err:    export.ErrMemoryProbe,
				paused: true,
			},
			{
				name: "locked-engine-failure-while-pause-requested",
				err:  errors.New("WebView2 渲染进程异常退出"),
				report: &export.ExportReport{
					Engine: export.EngineWebView2,
					Failure: &export.ExportFailureRecord{
						Engine:        export.EngineWebView2,
						ErrorCode:     "kind_code=1",
						ErrorSource:   "WebView2.ProcessFailed",
						CancelReason:  export.CancelReasonNone,
						UserCancelled: false,
					},
				},
				paused: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a := newTestApp()
				a.queue.setTasks([]Task{{
					ID:             "task",
					Code:           "T1",
					Status:         StatusPending,
					ExportReport:   tc.report,
					PauseRequested: tc.paused,
				}})
				a.queue.Start()
				if a.queue.claimPending() == nil {
					t.Fatal("failed to claim task")
				}
				a.setTask(func(x *Task) {
					x.Status = StatusRendering
					x.PauseRequested = tc.paused
				})
				ctx, cancel := context.WithCancelCause(context.Background())
				a.queueCtx = ctx
				if tc.shutdown {
					cancel(export.ErrCancelShutdown)
				} else {
					defer cancel(export.ErrCancelInternal)
				}
				gotErr := a.finishTaskError("T1", tc.err)
				got := a.queue.List()[0]
				if gotErr == nil || got.Status != StatusFailed || got.Err == "" {
					t.Fatalf("critical failure was swallowed into %+v (retErr=%v)", got, gotErr)
				}
				if got.PauseRequested {
					t.Fatalf("PauseRequested should be cleared on terminal failure: %+v", got)
				}
			})
		}
	})

	t.Run("shutdown-after-real-typst-failure-does-not-poison-CanRetryWebView2", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		a := newTestApp()
		if !a.isWebView2Available() {
			t.Skip("WebView2 runtime unavailable in test host")
		}
		dir := t.TempDir()
		md := filepath.Join(dir, "in.md")
		if err := os.WriteFile(md, []byte("# 标题\n\n正文"), 0o600); err != nil {
			t.Fatal(err)
		}
		a.queue.setTasks([]Task{{ID: "t-typst", Code: "T1", Kind: "export", SourcePath: md, Status: StatusPending}})
		a.queue.Start()
		claimed := a.queue.claimPending()
		if claimed == nil {
			t.Fatal("no task claimed")
		}
		a.setTask(func(x *Task) { x.Status = StatusRendering })
		qCtx, cancelQ := context.WithCancelCause(context.Background())
		a.queueCtx = qCtx
		taskCtx, cancelTask := context.WithCancelCause(qCtx)
		defer cancelTask(export.ErrCancelInternal)
		// Typst 已因公式不支持真实失败，紧接着全局队列退出取消了 queueCtx。
		cancelQ(export.ErrCancelShutdown)

		pl := &pipeline.Pipeline{
			Cfg: a.GetConfig(),
			LastExportOptions: &pipeline.EffectiveExportOptions{
				Engine: export.EngineTypst,
			},
			LastExportReport: &export.ExportReport{
				Engine: export.EngineTypst,
				Typst:  &export.TypstReport{ErrorCategory: "formula_unsupported", AllowManualRetry: true},
				Failure: &export.ExportFailureRecord{
					Engine:       export.EngineTypst,
					ErrorCode:    "formula_unsupported",
					CancelReason: export.CancelReasonNone,
				},
			},
		}
		typErr := &export.TypstError{Category: "formula_unsupported", Message: "unsupported", AllowManualRetry: true}
		retErr := a.finishTaskErrorWithRetryCheck(taskCtx, claimed, pl, false, typErr)
		if retErr == nil {
			t.Fatal("expected Typst failure returned")
		}
		got := a.queue.List()[0]
		if got.Status != StatusFailed || !got.CanRetryWebView2 {
			t.Fatalf("real non-cancel Typst failure must remain CanRetryWebView2=true even if Shutdown happens right after: got=%+v (why=%q)", got, got.RetryWebView2Why)
		}
	})

	t.Run("resume-pre-export-failure-clears-stale-export-report-and-emits-table-failure-summary", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		dir := t.TempDir()
		outDir := filepath.Join(dir, "Lib")
		// 构造会在 NormalizeStructure 被截断拒绝的超大 HTML 表（超过 maxHTMLTableRawRows）。
		md := filepath.Join(dir, "wide.md")
		var cols strings.Builder
		cols.WriteString("<table><tr><td>A</td></tr>")
		for i := 0; i < 20001; i++ {
			cols.WriteString("<tr></tr>")
		}
		cols.WriteString("</table>\n")
		if err := os.WriteFile(md, []byte(cols.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		a := newTestApp()
		cfg := a.GetConfig()
		cfg.Export.OutputDir = outDir
		cfg.LLM.APIKey = "sk-test"
		cfg.LLM.BaseURL = "http://127.0.0.1:1/v1"
		cfg.LLM.Model = "test-model"
		_ = cfg.Save()
		a.cfg.Store(cfg)
		a.queueCtx = context.Background()
		pl, err := a.newPipeline()
		if err != nil {
			t.Fatal(err)
		}
		a.pl = pl

		staleRep := &export.ExportReport{Engine: export.EngineTypst, Typst: &export.TypstReport{ErrorCategory: "formula_unsupported", AllowManualRetry: true}}
		a.queue.setTasks([]Task{{
			ID:               "t-resume-stale",
			Code:             "T9",
			Kind:             "md",
			Mode:             "translate",
			SourcePath:       md,
			Status:           StatusPending,
			ExportEngine:     export.EngineTypst,
			ExportReport:     staleRep,
			ExportOptions:    &pipeline.EffectiveExportOptions{Engine: export.EngineTypst},
			CanRetryWebView2: true,
		}})
		a.queue.Start()
		claimed := a.queue.claimPending()
		if claimed == nil {
			t.Fatal("failed to claim task")
		}
		if err := a.runTask(claimed); err == nil {
			t.Fatal("expected checkTableInput failure on oversized (>maxHTMLTableRawRows) HTML table")
		}
		got := a.queue.List()[0]
		if got.Status != StatusFailed || got.ExportOptions != nil || got.CanRetryWebView2 {
			t.Fatalf("stale ExportOptions / CanRetryWebView2 leaked across re-entry: %+v", got)
		}
		if got.ExportReport == nil || got.ExportReport.Failure == nil || got.ExportReport.Failure.ErrorCode != "table_truncated" || got.ExportReport.Failure.ErrorSource != "ContentGate" {
			t.Fatalf("pre-worker checkTableInput must populate structured table_truncated Failure: %+v", got.ExportReport)
		}
		foundSummary := false
		for _, ln := range a.GetLogTail() {
			if ln.Level == "error" && len(ln.Msg) >= 23 && ln.Msg[:23] == "export_failure_summary " {
				foundSummary = true
				break
			}
		}
		if !foundSummary {
			t.Fatalf("expected error-level export_failure_summary log from checkTableInput")
		}
	})
}
