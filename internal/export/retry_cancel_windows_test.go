//go:build windows

package export

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRetryCancelAndClassificationContracts(t *testing.T) {
	t.Run("retry-preserves-cleanup-guard-probe-and-engine-fail-on-late-cancel", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
			want error
		}{
			{"cleanup-with-user-cancel", errors.Join(ErrCancelUser, ErrCleanup), ErrCleanup},
			{"memory-guard-with-cancel", ErrMemoryGuard, ErrMemoryGuard},
			{"memory-probe-with-cancel", ErrMemoryProbe, ErrMemoryProbe},
			{"engine-exit-with-cancel", &browserExitedError{cause: errors.New("lost")}, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(ErrCancelInternal)
				rep, err := retryBrowserStartup(ctx, 5*time.Millisecond, func(context.Context) (ExportReport, error) {
					cancel(ErrCancelUser)
					return ExportReport{Engine: EngineWebView2}, tc.err
				}, nil)
				_ = rep
				if tc.want != nil && !errors.Is(err, tc.want) {
					t.Fatalf("expected error wrapping %v, got %v", tc.want, err)
				}
				if tc.want == nil {
					var be *browserExitedError
					if !errors.As(err, &be) {
						t.Fatalf("expected *browserExitedError preserved, got %T: %v", err, err)
					}
				}
			})
		}
	})

	t.Run("retry-backoff-cancel-voids-attempt1-failure-but-keeps-warnings", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(ErrCancelInternal)
		calls := 0
		rep, err := retryBrowserStartup(ctx, 200*time.Millisecond, func(context.Context) (ExportReport, error) {
			calls++
			go func() {
				time.Sleep(15 * time.Millisecond)
				cancel(ErrCancelUser)
			}()
			return ExportReport{
				Engine:   EngineWebView2,
				Warnings: []string{"attempt1 warn"},
				Failure: &ExportFailureRecord{
					Engine:       EngineWebView2,
					Stage:        "startup",
					ProcessKind:  "browser",
					ErrorCode:    "startup_failed",
					ErrorSource:  "BrowserStartup",
					CancelReason: CancelReasonNone,
					Attempt:      1,
				},
			}, &browserStartupError{errors.New("transient startup")}
		}, nil)
		if calls != 1 || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancel during backoff after 1 attempt, calls=%d err=%v", calls, err)
		}
		if rep.Failure != nil {
			t.Fatalf("backoff cancel must void stale Attempt-1 failure conclusion, got %+v", rep.Failure)
		}
		if len(rep.Warnings) != 1 || rep.Warnings[0] != "attempt1 warn" {
			t.Fatalf("backoff cancel must preserve warnings, got %+v", rep.Warnings)
		}
	})

	t.Run("runHTMLWorker-precanceled-markdown-keeps-attempt-zero", func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(ErrCancelUser)
		rep, err := runHTMLWorker(ctx, "", workerRequest{
			Kind:   "markdown",
			OutPDF: filepath.Join(t.TempDir(), "out.pdf"),
			Options: MarkdownOptions{
				Engine:                    EngineTypst,
				SuppressFailureSummaryLog: true,
			},
		}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled err, got %v", err)
		}
		if rep.Failure == nil || rep.Failure.Attempt != 0 || rep.Failure.CancelReason != CancelReasonUser || !rep.Failure.UserCancelled {
			t.Fatalf("pre-canceled markdown export must report Attempt=0 UserCancelled=true: %+v", rep.Failure)
		}
	})

	t.Run("typst-probe-and-table-incomplete-classification-and-retry-gate", func(t *testing.T) {
		origRun := runOwnedCommandFn
		t.Cleanup(func() { runOwnedCommandFn = origRun })

		// 1. ErrMemoryProbe (even wrapping DeadlineExceeded) must disable WebView2 retry and keep non-guard error classification.
		runOwnedCommandFn = func(context.Context, []string, bool, func(string), ...func(string, string)) (ExportReport, error) {
			return ExportReport{Engine: EngineTypst}, errors.Join(ErrMemoryProbe, context.DeadlineExceeded)
		}
		dir := t.TempDir()
		md := filepath.Join(dir, "in.md")
		if err := os.WriteFile(md, []byte("# Title\n\nBody"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := runWorkerAttempt(context.Background(), "", workerRequest{
			Kind: "markdown", Input: md, WorkDir: dir, OutPDF: filepath.Join(dir, "out.pdf"),
			Options: MarkdownOptions{Engine: EngineTypst},
		}, nil)
		if err == nil {
			t.Fatal("expected Typst probe failure")
		}
		if rep.Typst == nil || rep.Typst.AllowManualRetry || rep.Typst.ErrorCategory != "canceled_or_guard" {
			t.Fatalf("ErrMemoryProbe in Typst must disable manual retry with canceled_or_guard, got rep.Typst=%+v err=%v", rep.Typst, err)
		}
		if ok, why := CanRetryTypstWithWebView2(context.Background(), false, err, func() error { return nil }, true); ok || strings.Contains(why, "内存不足") {
			t.Fatalf("ErrMemoryProbe must block WebView2 retry without claiming low memory: ok=%v why=%q", ok, why)
		}

		// 2. Ordinary TypstError whose message happens to contain literal "资源保护" must still obey sentinel rules, not substring matching.
		compileMentioningGuard := &TypstError{Category: "formula_unsupported", Message: "公式含 \\text{资源保护} 不受支持", AllowManualRetry: true}
		if ok, why := CanRetryTypstWithWebView2(context.Background(), false, compileMentioningGuard, func() error { return nil }, true); !ok {
			t.Fatalf("ordinary compile error containing literal substring must still allow WebView2 retry: why=%q", why)
		}

		// 3. Typst TableIncomplete must map to entry_rejected + AllowManualRetry=false.
		bigTableMD := filepath.Join(dir, "bigtable.md")
		var tblBuf strings.Builder
		tblBuf.WriteString("| C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 | C9 | C10 |\n")
		tblBuf.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		const dataRow = "| 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 |\n"
		for r := 0; r < 10005; r++ {
			tblBuf.WriteString(dataRow)
		}
		if err := os.WriteFile(bigTableMD, []byte(tblBuf.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		var repTbl ExportReport
		repTbl.Engine = EngineTypst
		runOwnedCommandFn = origRun
		repTbl, tblErr := runTypstMarkdownWorker(context.Background(), workerRequest{
			Kind: "markdown", Input: bigTableMD, WorkDir: dir, Root: filepath.Join(dir, "root"), OutPDF: filepath.Join(dir, "tbl.pdf"),
			Options: MarkdownOptions{Engine: EngineTypst},
		}, &repTbl, func(string) {}, func(string) {})
		if tblErr == nil {
			t.Fatal("expected oversized table rejection")
		}
		var te *TypstError
		if !errors.As(tblErr, &te) || te.AllowManualRetry || te.Category != "entry_rejected" {
			t.Fatalf("TableIncomplete must be entry_rejected with AllowManualRetry=false, got te=%+v err=%v", te, tblErr)
		}
	})

	t.Run("protocol-error-and-typst-cleanup-priority-in-failure-record", func(t *testing.T) {
		e := &eventOutput{}
		e.Write([]byte("{bad-json\n"))
		if e.protocolErr == nil {
			t.Fatal("expected protocolErr")
		}
		rec := BuildFailureRecordWithCancel(EngineWebView2, "t-proto", e.protocolErr, ExportReport{}, CancelReasonInternal, false, 1, 0, false, false)
		if rec.ErrorCode == "context_canceled" || rec.ErrorSource == "Context" || rec.ErrorCode != "worker_protocol_error" || rec.ErrorSource != "Supervisor.Protocol" {
			t.Fatalf("protocol error misclassified: %+v", rec)
		}

		wrappedCleanup := &TypstError{Category: "canceled_or_guard", Message: "err", Cause: errors.Join(errors.New("stdin write"), ErrCleanup)}
		recClean := BuildFailureRecordWithCancel(EngineTypst, "t-clean", wrappedCleanup, ExportReport{}, CancelReasonInternal, false, 1, 0, false, false)
		if recClean.ErrorCode != "process_residual" || recClean.ErrorSource != "Supervisor.Cleanup" || recClean.Cleanup != "process_residual" {
			t.Fatalf("ErrCleanup wrapped in TypstError lost cleanup priority: %+v", recClean)
		}
	})

	t.Run("chunk-failure-propagates-child-cleanup-incomplete", func(t *testing.T) {
		origRun := runOwnedCommandFn
		t.Cleanup(func() { runOwnedCommandFn = origRun })
		dir := t.TempDir()
		md := filepath.Join(dir, "doc.md")
		outPDF := filepath.Join(dir, "out.pdf")
		if err := os.WriteFile(md, []byte("# 标题\n\n第1段。\n\n第2段。\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sentinel := []byte("%PDF-1.4\n%OLD\n%%EOF\n")
		existing := filepath.Join(dir, "existing.pdf")
		if err := os.WriteFile(existing, sentinel, 0o600); err != nil {
			t.Fatal(err)
		}
		runOwnedCommandFn = func(context.Context, []string, bool, func(string), ...func(string, string)) (ExportReport, error) {
			return ExportReport{
				Engine:            EngineWebView2,
				CleanupIncomplete: true,
				Failure: &ExportFailureRecord{
					Engine:      EngineWebView2,
					ErrorCode:   "layout_overflow",
					ErrorSource: "ContentGate",
					Cleanup:     "dir_warning",
					Attempt:     1,
				},
			}, errors.New("chunk failed")
		}
		rep, err := executeWorker(context.Background(), workerRequest{
			Kind: "markdown", Root: dir, Input: md, WorkDir: dir, OutPDF: outPDF,
			Options: MarkdownOptions{Engine: EngineWebView2},
		}, nil)
		if err == nil {
			t.Fatal("expected chunk failure")
		}
		if !rep.CleanupIncomplete || rep.Failure == nil || rep.Failure.Cleanup != "dir_warning" {
			t.Fatalf("failed chunk lost CleanupIncomplete: rep=%+v failure=%+v", rep, rep.Failure)
		}
		if got, _ := os.ReadFile(existing); string(got) != string(sentinel) {
			t.Fatalf("existing PDF modified: %q", got)
		}
	})

	t.Run("runHTMLWorker-backoff-cancel-and-old-pdf-untouched", func(t *testing.T) {
		origRun := runOwnedCommandFn
		t.Cleanup(func() { runOwnedCommandFn = origRun })
		dir := t.TempDir()
		oldPDF := filepath.Join(dir, "existing.pdf")
		sentinel := []byte("%PDF-1.4\n%SAFE\n%%EOF\n")
		if err := os.WriteFile(oldPDF, sentinel, 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(ErrCancelInternal)
		runOwnedCommandFn = func(context.Context, []string, bool, func(string), ...func(string, string)) (ExportReport, error) {
			cancel(ErrCancelUser)
			return ExportReport{
				Engine: EngineWebView2,
				Failure: &ExportFailureRecord{
					Engine:       EngineWebView2,
					ErrorCode:    "startup_failed",
					ErrorSource:  "BrowserStartup",
					CancelReason: CancelReasonNone,
					Attempt:      1,
				},
			}, &browserStartupError{errors.New("startup err")}
		}
		var summaries []string
		rep, err := runHTMLWorker(ctx, "<html><head></head><body>x</body></html>", workerRequest{
			Kind: "html", WorkDir: dir, OutPDF: filepath.Join(dir, "staged.pdf"),
			Options: MarkdownOptions{
				Engine: EngineWebView2,
				TaskID: "t-backoff-01",
				OnLog: func(level, msg string) {
					if level == "error" && strings.HasPrefix(msg, "export_failure_summary ") {
						summaries = append(summaries, msg)
					}
				},
			},
		}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected Canceled, got %v", err)
		}
		if rep.Failure == nil || rep.Failure.CancelReason != CancelReasonUser || !rep.Failure.UserCancelled || rep.Failure.ErrorCode != "context_canceled" {
			t.Fatalf("expected user-canceled failure record after backoff cancel, got %+v", rep.Failure)
		}
		if len(summaries) != 1 || !strings.Contains(summaries[0], "cancel_reason=user") {
			t.Fatalf("expected single summary log with cancel_reason=user, got %v", summaries)
		}
		if got, _ := os.ReadFile(oldPDF); string(got) != string(sentinel) {
			t.Fatalf("existing PDF modified: %q", got)
		}
	})

	t.Run("legacy-exit-message-unsigned-code-and-ws-timeout", func(t *testing.T) {
		var buf browserOutputBuf
		_, _ = buf.Write([]byte("WARNING: renderer process exited unexpectedly: exit_code=3221225477\n"))
		w := buf.CrashWindow()
		if len(w.ExitCodes) != 1 || w.ExitCodes[0] != "3221225477 (0xC0000005)" {
			t.Fatalf("expected unsigned 32-bit hex exit code, got %+v", w.ExitCodes)
		}
		msg := (&browserExitedError{cause: context.Canceled, window: w}).Error()
		if strings.Contains(msg, "没有留下进程退出记录") {
			t.Fatalf("contradictory no-record line when ExitCount=%d:\n%s", w.ExitCount, msg)
		}
		rec := BuildFailureRecordWithCancel(EngineLegacy, "t-ws", &browserStartupError{errors.New("websocket url timeout reached")}, ExportReport{}, CancelReasonNone, false, 1, 0, false, false)
		if rec.ErrorCode != "startup_timeout" || !rec.TimedOut || rec.CancelReason != CancelReasonTimeout {
			t.Fatalf("websocket url timeout must map to startup_timeout/timed_out=true: %+v", rec)
		}
	})
}
