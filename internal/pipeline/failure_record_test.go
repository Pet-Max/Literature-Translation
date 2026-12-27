package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
)

func parseSummaryFields(line string) map[string]string {
	out := map[string]string{}
	fields := strings.Fields(line)
	for _, f := range fields[1:] {
		if k, v, ok := strings.Cut(f, "="); ok {
			out[k] = v
		}
	}
	return out
}

func assertSummaryMatchesRecord(t *testing.T, line string, f *export.ExportFailureRecord) {
	t.Helper()
	got := parseSummaryFields(line)
	want := map[string]string{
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
	}
	for k, wv := range want {
		if got[k] != wv {
			t.Fatalf("日志与报告字段 %q 不一致: log=%q report=%q\nline=%s", k, got[k], wv, line)
		}
	}
}

func TestExportFailureEmitsErrorLevelSummaryAndTracksPublishState(t *testing.T) {
	cases := []struct {
		name          string
		taskID        string
		mode          string
		wantStaged    bool
		wantPublished bool
		wantStage     string
		wantCleanup   string
		wantReason    string
		wantCancelled bool
		wantTimedOut  bool
	}{
		{
			name:          "printer-failure",
			taskID:        "task-printer-01",
			mode:          "printer-failure",
			wantStaged:    false,
			wantPublished: false,
			wantStage:     "unknown",
			wantCleanup:   "ok",
			wantReason:    export.CancelReasonNone,
		},
		{
			name:          "engine-fail-then-late-user-cancel",
			taskID:        "task-latecancel-01b",
			mode:          "engine-fail-then-late-cancel",
			wantStaged:    false,
			wantPublished: false,
			wantStage:     "navigate",
			wantCleanup:   "ok",
			wantReason:    export.CancelReasonNone,
			wantCancelled: false,
		},
		{
			name:          "publish-validation-failure",
			taskID:        "task-publish-02",
			mode:          "resource-changed",
			wantStaged:    true,
			wantPublished: false,
			wantStage:     "publish",
			wantCleanup:   "ok",
			wantReason:    export.CancelReasonNone,
		},
		{
			name:          "user-cancel-during-publish",
			taskID:        "task-cancel-03",
			mode:          "user-cancel",
			wantStaged:    true,
			wantPublished: false,
			wantStage:     "publish",
			wantCleanup:   "ok",
			wantReason:    export.CancelReasonUser,
			wantCancelled: true,
		},
		{
			name:          "shutdown-cancel-during-publish",
			taskID:        "task-shutdown-03b",
			mode:          "shutdown-cancel",
			wantStaged:    true,
			wantPublished: false,
			wantStage:     "publish",
			wantCleanup:   "ok",
			wantReason:    export.CancelReasonShutdown,
			wantCancelled: false,
		},
		{
			name:          "bare-cancel-during-publish-is-unknown",
			taskID:        "task-barecancel-03c",
			mode:          "bare-cancel",
			wantStaged:    true,
			wantPublished: false,
			wantStage:     "publish",
			wantCleanup:   "ok",
			wantReason:    export.CancelReasonUnknown,
			wantCancelled: false,
		},
		{
			name:          "timeout-with-dir-warning",
			taskID:        "task-timeout-04",
			mode:          "timeout-dir-warn",
			wantStaged:    false,
			wantPublished: false,
			wantStage:     "unknown",
			wantCleanup:   "dir_warning",
			wantReason:    export.CancelReasonTimeout,
			wantTimedOut:  true,
		},
		{
			name:          "cleanup-process-residual",
			taskID:        "task-residual-05",
			mode:          "cleanup-residual",
			wantStaged:    false,
			wantPublished: false,
			wantStage:     "cleanup",
			wantCleanup:   "process_residual",
			wantReason:    export.CancelReasonNone,
		},
		{
			name:          "real-staging-cleanup-failure-dir-warning",
			taskID:        "task-staginglock-06",
			mode:          "staging-locked",
			wantStaged:    false,
			wantPublished: false,
			wantStage:     "unknown",
			wantCleanup:   "dir_warning",
			wantReason:    export.CancelReasonNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			md := filepath.Join(d, "paper.md")
			img := filepath.Join(d, "fig.png")
			target := filepath.Join(d, "result.pdf")
			writeRegressionFile(t, md, "中文 ![fig](fig.png)")
			writeRegressionFile(t, img, "original-image")
			writeRegressionFile(t, target, "existing-good-pdf")

			var errorLogs []string
			var infoLogs []string
			var warnLogs []string
			p, err := New(config.Default(), Callbacks{
				Log: func(level, msg string) {
					switch level {
					case "error":
						errorLogs = append(errorLogs, msg)
					case "info":
						infoLogs = append(infoLogs, msg)
					case "warn":
						warnLogs = append(warnLogs, msg)
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			p.TaskID = tc.taskID

			var ctx context.Context
			var cancelCause context.CancelCauseFunc
			var bareCancel context.CancelFunc
			if tc.mode == "bare-cancel" {
				ctx, bareCancel = context.WithCancel(context.Background())
				defer bareCancel()
			} else {
				ctx, cancelCause = context.WithCancelCause(context.Background())
				defer cancelCause(export.ErrCancelInternal)
			}

			var lockFile *os.File
			t.Cleanup(func() {
				if lockFile != nil {
					_ = lockFile.Close()
				}
			})

			p.printMarkdownFn = func(_ context.Context, _, _, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
				if opts.TaskID != tc.taskID {
					t.Fatalf("opts.TaskID = %q, want %q", opts.TaskID, tc.taskID)
				}
				if !opts.SuppressFailureSummaryLog {
					t.Fatal("pipeline 必须向 printer 传入 SuppressFailureSummaryLog=true 以确保单次摘要所有权")
				}
				switch tc.mode {
				case "printer-failure":
					return export.ExportReport{Engine: opts.Engine}, errors.New("simulated print error")
				case "engine-fail-then-late-cancel":
					// 模拟监督器已锁定引擎故障，随后父上下文才被用户取消。
					rep := export.ExportReport{
						Engine: opts.Engine,
						Failure: &export.ExportFailureRecord{
							Engine:        opts.Engine,
							TaskID:        opts.TaskID,
							Stage:         "navigate",
							ProcessKind:   "渲染进程",
							ErrorCode:     "kind_code=1",
							ErrorSource:   "WebView2.ProcessFailed",
							CancelReason:  export.CancelReasonNone,
							UserCancelled: false,
							Attempt:       1,
						},
					}
					cancelCause(export.ErrCancelUser)
					return rep, errors.New("WebView2 渲染进程异常退出")
				case "resource-changed":
					writeRegressionFile(t, staged, "%PDF-1.4\n%%EOF\n")
					writeRegressionFile(t, img, "mutated-image")
					return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
				case "user-cancel":
					writeRegressionFile(t, staged, "%PDF-1.4\n%%EOF\n")
					cancelCause(export.ErrCancelUser)
					return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
				case "shutdown-cancel":
					writeRegressionFile(t, staged, "%PDF-1.4\n%%EOF\n")
					cancelCause(export.ErrCancelShutdown)
					return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
				case "bare-cancel":
					writeRegressionFile(t, staged, "%PDF-1.4\n%%EOF\n")
					bareCancel()
					return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
				case "timeout-dir-warn":
					return export.ExportReport{Engine: opts.Engine, CleanupIncomplete: true}, context.DeadlineExceeded
				case "cleanup-residual":
					return export.ExportReport{Engine: opts.Engine}, errors.Join(errors.New("worker hung"), export.ErrCleanup)
				case "staging-locked":
					// 在 Windows 上持有暂存目录内文件的未关闭句柄，真实触发 os.RemoveAll(stagingDir) 失败。
					f, openErr := os.OpenFile(filepath.Join(filepath.Dir(staged), "lock.tmp"), os.O_CREATE|os.O_RDWR, 0o600)
					if openErr != nil {
						t.Fatal(openErr)
					}
					lockFile = f
					return export.ExportReport{Engine: opts.Engine}, errors.New("simulated fail with locked staging")
				default:
					t.Fatalf("unknown mode %s", tc.mode)
					return export.ExportReport{}, nil
				}
			}

			_, exportErr := p.ExportMD(ctx, md, target, nil, nil)
			if exportErr == nil {
				t.Fatal("expected export error")
			}
			if got, _ := os.ReadFile(target); string(got) != "existing-good-pdf" {
				t.Fatalf("existing target PDF was modified: %q", got)
			}
			if p.LastExportReport == nil || p.LastExportReport.Failure == nil {
				t.Fatalf("LastExportReport.Failure missing: %+v", p.LastExportReport)
			}
			f := p.LastExportReport.Failure
			if f.TaskID != tc.taskID || f.StagedPDF != tc.wantStaged || f.Published != tc.wantPublished ||
				f.Stage != tc.wantStage || f.Cleanup != tc.wantCleanup ||
				f.CancelReason != tc.wantReason || f.UserCancelled != tc.wantCancelled || f.TimedOut != tc.wantTimedOut {
				t.Fatalf("Failure record mismatch: got=%+v", f)
			}
			wantIncomplete := tc.wantCleanup == "dir_warning"
			if p.LastExportReport.CleanupIncomplete != wantIncomplete {
				t.Fatalf("LastExportReport.CleanupIncomplete = %v, want %v (cleanup=%q)", p.LastExportReport.CleanupIncomplete, wantIncomplete, f.Cleanup)
			}
			// 失败摘要必须仅以 error 级别发出一次，且日志字段与 LastExportReport.Failure 逐字段完全一致。
			summaryCount := 0
			var summaryLine string
			for _, l := range errorLogs {
				if strings.HasPrefix(l, "export_failure_summary ") {
					summaryCount++
					summaryLine = l
				}
			}
			if summaryCount != 1 {
				t.Fatalf("expected exactly one error-level summary log, got count=%d errorLogs=%v", summaryCount, errorLogs)
			}
			for _, line := range append(append([]string{}, infoLogs...), warnLogs...) {
				if strings.Contains(line, "export_failure_summary") {
					t.Fatalf("failure summary must not be logged at info/warn level: %s", line)
				}
			}
			assertSummaryMatchesRecord(t, summaryLine, f)
		})
	}
}
