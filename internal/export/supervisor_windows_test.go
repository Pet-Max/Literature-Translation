//go:build windows

package export

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--lit-test-descendant" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	if len(args) == 3 && args[0] == "--lit-test-controller" {
		_, err := runOwnedCommand(context.Background(), []string{"--lit-test-worker", args[1], args[2]}, false, nil)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(args) == 3 && args[0] == "--lit-test-worker" {
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(line) != workerGate {
			os.Exit(2)
		}
		self, _ := os.Executable()
		child := exec.Command(self, "--lit-test-descendant")
		child.Stdout = io.Discard
		child.Stderr = io.Discard
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		_ = os.WriteFile(args[2], []byte(strconv.Itoa(child.Process.Pid)), 0600)
		if args[1] == "memory-probe-cancel" {
			line, err := reader.ReadString('\n')
			if err != nil || line != "CANCEL\n" {
				os.Exit(4)
			}
			time.Sleep(120 * time.Millisecond)
			if err := os.WriteFile(args[2]+".ack", []byte(line), 0600); err != nil {
				os.Exit(5)
			}
			os.Exit(0) // parent must still reap the child
		}
		if args[1] == "startup" {
			emitWorkerEvent(workerEvent{Type: "result", Error: "transient startup", ErrorKind: "startup", Report: &ExportReport{}})
			os.Exit(1)
		}
		if args[1] == "normal" {
			emitWorkerEvent(workerEvent{Type: "result", Report: &ExportReport{Engine: "test"}})
			os.Exit(0)
		}
		if args[1] == "bad-json" {
			fmt.Println("not-json")
		}
		if args[1] == "race-fake-user-cancel" {
			// 模拟工人收到 stdin CANCEL\n 后抢先回报带假 UserCancelled=true 的 result 事件。
			_, _ = reader.ReadString('\n')
			emitWorkerEvent(workerEvent{
				Type:  "result",
				Error: "worker stopped on cancel",
				Report: &ExportReport{
					Engine: EngineWebView2,
					Failure: &ExportFailureRecord{
						Engine:        EngineWebView2,
						Stage:         "print",
						ProcessKind:   "renderer",
						ErrorCode:     "unknown",
						CancelReason:  CancelReasonUser,
						UserCancelled: true,
					},
				},
			})
			os.Exit(1)
		}
		if args[1] == "engine-fail-instant" {
			emitWorkerEvent(workerEvent{
				Type:  "result",
				Error: "WebView2 渲染进程异常退出，已中止本次导出",
				Report: &ExportReport{
					Engine: EngineWebView2,
					Failure: &ExportFailureRecord{
						Engine:        EngineWebView2,
						Stage:         "navigate",
						ProcessKind:   "渲染进程",
						ErrorCode:     "kind_code=1",
						ErrorSource:   "WebView2.ProcessFailed",
						CancelReason:  CancelReasonNone,
						UserCancelled: false,
					},
				},
			})
			os.Exit(1)
		}
		if args[1] == "inner-resource-guard" {
			emitWorkerEvent(workerEvent{
				Type:  "result",
				Error: fmt.Sprintf("%v：测试内存保护", ErrMemoryGuard),
				Report: &ExportReport{
					Engine: EngineWebView2,
					Failure: &ExportFailureRecord{
						Engine:        EngineWebView2,
						Stage:         "guard",
						ProcessKind:   "memory_guard",
						ErrorCode:     "memory_guard",
						ErrorSource:   "Supervisor.MemoryGuard",
						CancelReason:  CancelReasonResourceGuard,
						UserCancelled: false,
						Attempt:       1,
					},
				},
			})
			os.Exit(1)
		}
		if args[1] == "inner-memory-probe" {
			emitWorkerEvent(workerEvent{
				Type:  "result",
				Error: ErrMemoryProbe.Error(),
				Report: &ExportReport{
					Engine: EngineWebView2,
					Failure: &ExportFailureRecord{
						Engine:        EngineWebView2,
						Stage:         "guard",
						ProcessKind:   "memory_status",
						ErrorCode:     "memory_probe_failed",
						ErrorSource:   "Supervisor.MemoryStatus",
						CancelReason:  CancelReasonInternal,
						UserCancelled: false,
						Attempt:       1,
					},
				},
			})
			os.Exit(1)
		}
		if args[1] == "inner-timeout" {
			emitWorkerEvent(workerEvent{
				Type:  "result",
				Error: context.DeadlineExceeded.Error(),
				Report: &ExportReport{
					Engine: EngineWebView2,
					Failure: &ExportFailureRecord{
						Engine:        EngineWebView2,
						Stage:         "export",
						ProcessKind:   "browser",
						ErrorCode:     "context_deadline_exceeded",
						ErrorSource:   "Context",
						CancelReason:  CancelReasonTimeout,
						TimedOut:      true,
						UserCancelled: false,
						Attempt:       1,
					},
				},
			})
			os.Exit(1)
		}
		if args[1] == "spurious-user-cancel" {
			emitWorkerEvent(workerEvent{
				Type:  "result",
				Error: "untrusted worker failure",
				Report: &ExportReport{
					Engine: EngineWebView2,
					Failure: &ExportFailureRecord{
						Engine:        EngineWebView2,
						Stage:         "print",
						ProcessKind:   "renderer",
						ErrorCode:     "unknown",
						CancelReason:  CancelReasonUser,
						UserCancelled: true,
					},
				},
			})
			os.Exit(1)
		}
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	if handled, code := HandleWorker(args); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func waitChildPID(path string, timeout time.Duration) (uint32, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(string(b))); convErr == nil {
				return uint32(n), true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return 0, false
}

func readChildPID(t *testing.T, path string) uint32 {
	t.Helper()
	if pid, ok := waitChildPID(path, 10*time.Second); ok {
		return pid
	}
	t.Fatal("child did not start")
	return 0
}
func assertProcessExited(t *testing.T, pid uint32) {
	t.Helper()
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	status, err := windows.WaitForSingleObject(h, 5000)
	if err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatalf("owned descendant %d remains status=%v err=%v", pid, status, err)
	}
}
func TestOwnedCommandReapsDescendants(t *testing.T) {
	for _, mode := range []string{"normal", "cancel", "bad-json"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pid")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := runOwnedCommand(ctx, []string{"--lit-test-worker", mode, path}, false, func(s string) { t.Log(s) })
				done <- err
			}()
			pid := readChildPID(t, path)
			if mode == "cancel" {
				cancel()
			}
			select {
			case err := <-done:
				if mode == "normal" && err != nil {
					t.Fatal(err)
				}
				if mode != "normal" && err == nil {
					t.Fatal("expected failure")
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("supervisor hung")
			}
			assertProcessExited(t, pid)
		})
	}
}
func TestParentCrashClosesJob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pid")
	self, _ := os.Executable()
	cmd := exec.Command(self, "--lit-test-controller", "sleep", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := readChildPID(t, path)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	assertProcessExited(t, pid)
}
func TestCleanupRequiresExactOwnership(t *testing.T) {
	root, owner, err := makeJobDir()
	if err != nil {
		t.Fatal(err)
	}
	defer removeOwnedJob(root, owner)
	wrong := owner
	wrong.Nonce = strings.Repeat("0", 32)
	if err := removeOwnedJob(root, wrong); err == nil {
		t.Fatal("removed foreign directory")
	}
	if err := removeOwnedJob(filepath.Dir(root), owner); err == nil {
		t.Fatal("removed parent directory")
	}
	if err := removeOwnedJob(root, owner); err != nil {
		t.Fatal(err)
	}
}
func TestBoundedWorkerLogsAndProtocol(t *testing.T) {
	b := &boundedOutput{}
	p := []byte(strings.Repeat("x", maxWorkerLog*3))
	b.Write(p)
	if len(b.String()) != maxWorkerLog {
		t.Fatal("unbounded log")
	}
	e := &eventOutput{}
	e.Write([]byte("{bad}\n"))
	if e.protocolErr == nil {
		t.Fatal("accepted malformed JSON")
	}
	e = &eventOutput{}
	e.Write([]byte(strings.Repeat("x", 65<<10)))
	if e.protocolErr == nil {
		t.Fatal("accepted oversized line")
	}
}

func TestWorkerProtocolPreservesWarningLevel(t *testing.T) {
	var levels, messages []string
	e := &eventOutput{onLog: func(level, message string) { levels = append(levels, level); messages = append(messages, message) }}
	e.Write([]byte("{\"type\":\"log\",\"level\":\"warn\",\"message\":\"cleanup warning\"}\n"))
	e.Write([]byte("{\"type\":\"log\",\"message\":\"ordinary progress\"}\n"))
	if e.protocolErr != nil || strings.Join(levels, ",") != "warn,info" || len(messages) != 2 {
		t.Fatal(levels, messages, e.protocolErr)
	}
	e.Write([]byte("{\"type\":\"log\",\"level\":\"unknown\",\"message\":\"invalid\"}\n"))
	if e.protocolErr == nil {
		t.Fatal("invalid level accepted")
	}
}

func TestStartupRetriesReapFailedDescendantsBeforeNextAttempt(t *testing.T) {
	calls := 0
	_, err := retryBrowserStartup(context.Background(), 0, func(ctx context.Context) (ExportReport, error) {
		calls++
		path := filepath.Join(t.TempDir(), "pid")
		report, err := runOwnedCommand(ctx, []string{"--lit-test-worker", "startup", path}, false, nil)
		assertProcessExited(t, readChildPID(t, path))
		return report, err
	}, nil)
	if calls != 3 || err == nil {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestSelectSupervisorTickCausePriority(t *testing.T) {
	memErr := fmt.Errorf("%w：可用物理内存不足", ErrMemoryGuard)
	probeErr := fmt.Errorf("%w: access denied", ErrMemoryProbe)
	protoErr := errors.New("工人返回无效JSON")

	if got, reason, timedOut := selectSupervisorTickCause(context.Background(), classifyExportMemoryError(memErr), protoErr, true); !errors.Is(got, memErr) || reason != CancelReasonResourceGuard || timedOut {
		t.Fatalf("资源保护应优先于协议异常和启动超时: got=%v", got)
	}
	userCtxForGuard, cancelUserForGuard := context.WithCancelCause(context.Background())
	cancelUserForGuard(ErrCancelUser)
	if got, reason, timedOut := selectSupervisorTickCause(userCtxForGuard, classifyExportMemoryError(memErr), protoErr, true); !errors.Is(got, ErrMemoryGuard) || reason != CancelReasonResourceGuard || timedOut {
		t.Fatalf("真低内存应优先于同周期父级取消: got=%v reason=%s timedOut=%v", got, reason, timedOut)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, reason, _ := selectSupervisorTickCause(ctx, memoryCheckResult{}, protoErr, true); !errors.Is(got, context.Canceled) || reason == CancelReasonNone {
		t.Fatalf("主动取消不得被启动超时覆盖: got=%v", got)
	}
	if got, _, _ := selectSupervisorTickCause(context.Background(), memoryCheckResult{}, protoErr, true); !errors.Is(got, protoErr) {
		t.Fatalf("协议异常不得被启动超时覆盖: got=%v", got)
	}
	got, reason, timedOut := selectSupervisorTickCause(context.Background(), memoryCheckResult{}, nil, true)
	var startup *browserStartupError
	if !errors.As(got, &startup) || reason != CancelReasonTimeout || !timedOut {
		t.Fatalf("纯启动超时应返回可重试启动错误: got=%v", got)
	}
	if got, _, _ := selectSupervisorTickCause(context.Background(), memoryCheckResult{}, nil, false); got != nil {
		t.Fatalf("browser-ready 后不应触发启动超时: got=%v", got)
	}
	if got, reason, timedOut := selectSupervisorTickCause(context.Background(), classifyExportMemoryError(probeErr), protoErr, true); !errors.Is(got, ErrMemoryProbe) || reason != CancelReasonInternal || timedOut {
		t.Fatalf("内存探针失败应是 internal 且不超时: got=%v reason=%s timedOut=%v", got, reason, timedOut)
	}
	userCtx, cancelUser := context.WithCancelCause(context.Background())
	cancelUser(ErrCancelUser)
	if got, reason, timedOut := selectSupervisorTickCause(userCtx, classifyExportMemoryError(probeErr), protoErr, true); !errors.Is(got, context.Canceled) || reason != CancelReasonUser || timedOut {
		t.Fatalf("显式用户取消应优先于内存探针失败: got=%v reason=%s timedOut=%v", got, reason, timedOut)
	}
	timeoutCtx, cancelTimeout := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelTimeout()
	if got, reason, timedOut := selectSupervisorTickCause(timeoutCtx, classifyExportMemoryError(probeErr), protoErr, true); !errors.Is(got, context.DeadlineExceeded) || reason != CancelReasonTimeout || !timedOut {
		t.Fatalf("父级超时应优先于内存探针失败: got=%v reason=%s timedOut=%v", got, reason, timedOut)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if got, reason, _ := selectSupervisorTickCause(ctx2, classifyExportMemoryError(probeErr), protoErr, true); !errors.Is(got, context.Canceled) || reason == CancelReasonInternal {
		t.Fatalf("父取消应优先于内存探针失败: got=%v reason=%s", got, reason)
	}
}

func TestSupervisorMemoryProbePreflight(t *testing.T) {
	original := checkExportMemoryFn
	t.Cleanup(func() { checkExportMemoryFn = original })
	for _, tc := range []struct {
		name          string
		err, sentinel error
		code, reason  string
	}{
		{"probe", windows.ERROR_ACCESS_DENIED, ErrMemoryProbe, "memory_probe_failed", CancelReasonInternal},
		{"guard", fmt.Errorf("threshold: %w", ErrMemoryGuard), ErrMemoryGuard, "memory_guard", CancelReasonResourceGuard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkExportMemoryFn = func() error { return tc.err }
			rep, err := runOwnedCommand(context.Background(), nil, true, nil)
			if !errors.Is(err, tc.err) || !errors.Is(err, tc.sentinel) || rep.Failure == nil || rep.Failure.ErrorCode != tc.code || rep.Failure.CancelReason != tc.reason || rep.Failure.Published || rep.Failure.TimedOut || rep.Failure.UserCancelled {
				t.Fatalf("err=%v failure=%+v", err, rep.Failure)
			}
		})
	}
}

func TestSupervisorMemoryProbeUsesCancelGraceAndReapsJob(t *testing.T) {
	original := checkExportMemoryFn
	t.Cleanup(func() { checkExportMemoryFn = original })

	pidPath := filepath.Join(t.TempDir(), "pid")
	childStarted := make(chan struct{})
	var childOK atomic.Bool
	go func() {
		_, ok := waitChildPID(pidPath, 10*time.Second)
		childOK.Store(ok)
		close(childStarted)
	}()

	var (
		checks    int
		triggerMu sync.Mutex
		triggerAt time.Time
	)
	checkExportMemoryFn = func() error {
		checks++
		if checks == 1 {
			return nil
		}
		select {
		case <-childStarted:
			if !childOK.Load() {
				return nil
			}
			triggerMu.Lock()
			if triggerAt.IsZero() {
				triggerAt = time.Now()
			}
			triggerMu.Unlock()
			return windows.ERROR_ACCESS_DENIED
		default:
			return nil
		}
	}

	var (
		logsMu sync.Mutex
		logs   []string
	)
	report, err := runOwnedCommand(context.Background(), []string{"--lit-test-worker", "memory-probe-cancel", pidPath}, false, func(line string) {
		logsMu.Lock()
		logs = append(logs, line)
		logsMu.Unlock()
	})
	triggerMu.Lock()
	firedAt := triggerAt
	triggerMu.Unlock()
	if !childOK.Load() {
		t.Fatal("child did not start within 10s")
	}
	if err == nil || !errors.Is(err, ErrMemoryProbe) || errors.Is(err, ErrMemoryGuard) {
		t.Fatalf("运行中探针读取失败应保持 memory_probe_failed: err=%v", err)
	}
	if report.Failure == nil || report.Failure.ErrorCode != "memory_probe_failed" || report.Failure.ErrorSource != "Supervisor.MemoryStatus" || report.Failure.CancelReason != CancelReasonInternal || report.Failure.Published || report.Failure.TimedOut || report.Failure.UserCancelled {
		t.Fatalf("运行中探针失败报告不一致: %+v", report.Failure)
	}
	if elapsed := time.Since(firedAt); elapsed < 100*time.Millisecond || elapsed >= 5*time.Second {
		t.Fatalf("探针读取失败应在收到 trigger 后等待 CANCEL 确认并及时回收，耗时 %v", elapsed)
	}
	ack, readErr := os.ReadFile(pidPath + ".ack")
	if readErr != nil || string(ack) != "CANCEL\n" {
		t.Fatalf("worker 应收到 CANCEL 并确认，ack=%q err=%v", ack, readErr)
	}
	if pidBytes, readErr := os.ReadFile(pidPath); readErr == nil {
		pid, convErr := strconv.Atoi(string(pidBytes))
		if convErr != nil {
			t.Fatalf("无效的 worker 子进程 PID %q: %v", pidBytes, convErr)
		}
		assertProcessExited(t, uint32(pid))
	} else {
		t.Fatalf("读取 worker 子进程 PID 失败: %v", readErr)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "0残留") {
		t.Fatalf("Job 回收日志应确认零残留: %s", strings.Join(logs, "\n"))
	}
}

func TestSupervisorMemoryProbePreservesOldPDFAndSingleSummary(t *testing.T) {
	original := checkExportMemoryFn
	t.Cleanup(func() { checkExportMemoryFn = original })
	checkExportMemoryFn = func() error { return windows.ERROR_ACCESS_DENIED }

	dir := t.TempDir()
	outPDF := filepath.Join(dir, "existing.pdf")
	stagedPDF := filepath.Join(dir, "staged.pdf")
	sentinel := []byte("%PDF-1.4\n%OLD-PDF-SENTINEL-MEMORY-PROBE\n%%EOF\n")
	if err := os.WriteFile(outPDF, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	var summaryLogs []string
	rep, err := runHTMLWorker(context.Background(), "<html><body>probe</body></html>", workerRequest{
		Kind: "html", WorkDir: dir, OutPDF: stagedPDF,
		Options: MarkdownOptions{
			Engine: EngineWebView2,
			TaskID: "task-mem-probe-01",
			OnLog: func(level, msg string) {
				if strings.HasPrefix(msg, "export_failure_summary ") {
					summaryLogs = append(summaryLogs, level+"|"+msg)
				}
			},
		},
	}, nil)
	if _, statErr := os.Stat(stagedPDF); !os.IsNotExist(statErr) {
		t.Fatalf("内存探针失败不应生成暂存 PDF: statErr=%v", statErr)
	}
	if err == nil || !errors.Is(err, ErrMemoryProbe) || errors.Is(err, ErrMemoryGuard) {
		t.Fatalf("expected ErrMemoryProbe without ErrMemoryGuard, got: %v", err)
	}
	if !strings.Contains(err.Error(), "无法读取系统内存状态，已停止导出") || strings.Contains(err.Error(), "内存不足") {
		t.Fatalf("错误文案不符: %q", err.Error())
	}
	if rep.Failure == nil || rep.Failure.ErrorCode != "memory_probe_failed" || rep.Failure.ErrorSource != "Supervisor.MemoryStatus" || rep.Failure.ProcessKind != "memory_status" || rep.Failure.CancelReason != CancelReasonInternal || rep.Failure.Published || rep.Failure.UserCancelled || rep.Failure.TimedOut {
		t.Fatalf("结构化报告不符: %+v", rep.Failure)
	}
	if len(summaryLogs) != 1 || !strings.HasPrefix(summaryLogs[0], "error|export_failure_summary ") {
		t.Fatalf("必须恰好输出 1 条 error 级摘要: %v", summaryLogs)
	}
	for _, want := range []string{
		"task_id=task-mem-probe-01",
		"error_code=memory_probe_failed",
		"error_source=Supervisor.MemoryStatus",
		"cancel_reason=internal",
		"user_cancelled=false",
		"published=false",
	} {
		if !strings.Contains(summaryLogs[0], want) {
			t.Fatalf("摘要缺少 %q: %s", want, summaryLogs[0])
		}
	}
	after, readErr := os.ReadFile(outPDF)
	if readErr != nil || !bytes.Equal(after, sentinel) {
		t.Fatalf("旧 PDF 内容被破坏: readErr=%v len=%d", readErr, len(after))
	}
}

func TestSupervisorLowMemoryWinsOverStartupTimeoutAndDoesNotRetry(t *testing.T) {
	origMem := checkExportMemoryFn
	origTimeout := browserStartupTimeout
	t.Cleanup(func() {
		checkExportMemoryFn = origMem
		browserStartupTimeout = origTimeout
	})

	browserStartupTimeout = 10 * time.Millisecond
	var (
		memChecks int
		triggerMu sync.Mutex
		triggerAt time.Time
		reapEnd   time.Time
	)
	checkExportMemoryFn = func() error {
		memChecks++
		if memChecks == 1 {
			return nil // 允许首次启动预检通过，使监督循环进入监控阶段
		}
		triggerMu.Lock()
		if triggerAt.IsZero() {
			triggerAt = time.Now()
		}
		triggerMu.Unlock()
		return fmt.Errorf("%w：测试模拟低内存", ErrMemoryGuard)
	}

	calls := 0
	var (
		logsMu sync.Mutex
		logs   []string
	)
	appendLog := func(s string) {
		logsMu.Lock()
		logs = append(logs, s)
		logsMu.Unlock()
	}
	_, err := retryBrowserStartup(context.Background(), 0, func(ctx context.Context) (ExportReport, error) {
		calls++
		pidPath := filepath.Join(t.TempDir(), "pid")
		report, runErr := runOwnedCommand(ctx, []string{"--lit-test-worker", "sleep", pidPath}, true, appendLog)
		triggerMu.Lock()
		reapEnd = time.Now()
		triggerMu.Unlock()
		if b, readErr := os.ReadFile(pidPath); readErr == nil {
			if n, convErr := strconv.Atoi(string(b)); convErr == nil {
				assertProcessExited(t, uint32(n))
			}
		}
		return report, runErr
	}, appendLog)
	triggerMu.Lock()
	firedAt, finishedAt := triggerAt, reapEnd
	triggerMu.Unlock()
	elapsed := finishedAt.Sub(firedAt)

	if err == nil || !strings.Contains(err.Error(), "资源保护中止") {
		t.Fatalf("低内存与启动超时同时成立时必须按资源保护中止: err=%v calls=%d", err, calls)
	}
	var startup *browserStartupError
	if errors.As(err, &startup) {
		t.Fatalf("资源保护中止不得被改判为可重试启动故障: err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("低内存触发后不得重试启动: calls=%d err=%v", calls, err)
	}
	if firedAt.IsZero() || elapsed >= 900*time.Millisecond {
		t.Fatalf("低内存回收不应等待 1 秒宽限: trigger=%v elapsed=%v", firedAt, elapsed)
	}
	logsMu.Lock()
	joined := strings.Join(logs, "\n")
	logsMu.Unlock()
	if strings.Contains(joined, "正常退出宽限结束") {
		t.Fatalf("异常/资源保护中止回收不应误记为正常退出宽限结束:\n%s", joined)
	}
	if !strings.Contains(joined, "所属进程已全部退出（0残留）") {
		t.Fatalf("未确认子进程清零:\n%s", joined)
	}
}

func TestExportWorkerBudget(t *testing.T) {
	if got := exportWorkerBudget("markdown"); got != 1800*time.Second {
		t.Fatalf("markdown budget = %v; want 1800s", got)
	}
	for _, kind := range []string{"html", "", "unknown"} {
		if got := exportWorkerBudget(kind); got != 180*time.Second {
			t.Fatalf("%q budget = %v; want 180s", kind, got)
		}
	}
}

func TestRunHTMLWorkerBudgetAndDeadlineHierarchy(t *testing.T) {
	origRunner := runOwnedCommandFn
	t.Cleanup(func() { runOwnedCommandFn = origRunner })

	type observedAttempt struct {
		deadline time.Time
		root     string
	}
	writeFakePDF := func(path string) error {
		return os.WriteFile(path, []byte("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n"), 0600)
	}

	dir := t.TempDir()
	smallMD := filepath.Join(dir, "small-with-image.md")
	if err := os.WriteFile(smallMD, []byte("# 小文档多图\n\n![插图](fig.png)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	largeMD := filepath.Join(dir, "large.md")
	if err := os.WriteFile(largeMD, []byte(strings.Repeat("正文内容。\n", 15000)), 0600); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(smallMD); err != nil || st.Size() >= 128<<10 {
		t.Fatalf("unexpected small md stat: %v", err)
	}
	if st, err := os.Stat(largeMD); err != nil || st.Size() <= 128<<10 {
		t.Fatalf("unexpected large md stat: %v", err)
	}

	for _, tc := range []struct {
		name           string
		kind           string
		input          string
		html           string
		parentTimeout  time.Duration
		minRemaining   time.Duration
		maxRemaining   time.Duration
		failFirstStart bool
	}{
		{"small-markdown", "markdown", smallMD, "", 0, 29 * time.Minute, 30 * time.Minute, false},
		{"large-markdown", "markdown", largeMD, "", 0, 29 * time.Minute, 30 * time.Minute, false},
		{"html-part", "html", "", "<p>part</p>", 0, 2*time.Minute + 50*time.Second, 3 * time.Minute, false},
		{"tighter-parent-markdown", "markdown", smallMD, "", 5 * time.Second, 2 * time.Second, 5 * time.Second, false},
		{"html-retry-tight-parent", "html", "", "<p>retry</p>", 12 * time.Second, 5 * time.Second, 12 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts []observedAttempt
			calls := 0
			runOwnedCommandFn = func(ctx context.Context, args []string, browserStartup bool, logf func(string), onLog ...func(string, string)) (ExportReport, error) {
				calls++
				deadline, ok := ctx.Deadline()
				if !ok {
					t.Fatal("worker ctx missing deadline")
				}
				if len(args) < 2 {
					t.Fatalf("unexpected args: %v", args)
				}
				raw, err := os.ReadFile(args[1])
				if err != nil {
					t.Fatal(err)
				}
				var req workerRequest
				if err := json.Unmarshal(raw, &req); err != nil {
					t.Fatal(err)
				}
				attempts = append(attempts, observedAttempt{deadline: deadline, root: req.Root})
				if tc.failFirstStart && calls == 1 {
					return ExportReport{}, &browserStartupError{errors.New("transient startup")}
				}
				if err := writeFakePDF(req.OutPDF); err != nil {
					t.Fatal(err)
				}
				return ExportReport{FormulaErrorsKnown: true}, nil
			}

			ctx := context.Background()
			var cancel context.CancelFunc = func() {}
			var parentDeadline time.Time
			if tc.parentTimeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, tc.parentTimeout)
				parentDeadline, _ = ctx.Deadline()
			}
			defer cancel()

			outPDF := filepath.Join(dir, tc.name+".pdf")
			start := time.Now()
			req := workerRequest{
				Kind:    tc.kind,
				Input:   tc.input,
				WorkDir: dir,
				OutPDF:  outPDF,
				Options: MarkdownOptions{Engine: EngineWebView2},
			}
			report, err := runHTMLWorker(ctx, tc.html, req, nil)
			if err != nil {
				t.Fatalf("runHTMLWorker failed: %v", err)
			}
			if !report.FormulaErrorsKnown {
				t.Fatalf("unexpected report: %+v", report)
			}
			wantCalls := 1
			if tc.failFirstStart {
				wantCalls = 2
			}
			if calls != wantCalls || len(attempts) != wantCalls {
				t.Fatalf("calls=%d attempts=%d; want %d", calls, len(attempts), wantCalls)
			}
			for i, a := range attempts {
				remaining := a.deadline.Sub(start)
				if remaining < tc.minRemaining || remaining > tc.maxRemaining+100*time.Millisecond {
					t.Fatalf("attempt %d remaining=%v outside [%v, %v]", i+1, remaining, tc.minRemaining, tc.maxRemaining)
				}
				if !parentDeadline.IsZero() && a.deadline.After(parentDeadline.Add(50*time.Millisecond)) {
					t.Fatalf("attempt %d deadline %v exceeded parent deadline %v", i+1, a.deadline, parentDeadline)
				}
				if _, err := os.Stat(a.root); !os.IsNotExist(err) {
					t.Fatalf("job root %s was not cleaned up (stat err=%v)", a.root, err)
				}
			}
		})
	}
}

func TestExecuteWorkerPhaseOutcomeLogs(t *testing.T) {
	origRunner := runOwnedCommandFn
	t.Cleanup(func() { runOwnedCommandFn = origRunner })

	writeMinimalValidPDF := func(path string) error {
		var buf bytes.Buffer
		var offsets []int
		obj := func(body string) {
			offsets = append(offsets, buf.Len())
			fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
		}
		buf.WriteString("%PDF-1.4\n")
		obj("<< /Type /Catalog /Pages 2 0 R >>")
		obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
		obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>")
		obj("<< /Length 0 >>\nstream\n\nendstream")
		xrefStart := buf.Len()
		fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
		for _, off := range offsets {
			fmt.Fprintf(&buf, "%010d 00000 n \n", off)
		}
		fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefStart)
		return os.WriteFile(path, buf.Bytes(), 0600)
	}

	runOwnedCommandFn = func(ctx context.Context, args []string, browserStartup bool, logf func(string), onLog ...func(string, string)) (ExportReport, error) {
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return ExportReport{}, err
		}
		var req workerRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return ExportReport{}, err
		}
		if err := writeMinimalValidPDF(req.OutPDF); err != nil {
			return ExportReport{}, err
		}
		return ExportReport{FormulaErrorsKnown: true}, nil
	}

	dir := t.TempDir()
	singleMD := filepath.Join(dir, "single.md")
	if err := os.WriteFile(singleMD, []byte("# 单段测试\n\n简短正文。\n"), 0600); err != nil {
		t.Fatal(err)
	}
	denseSpan := strings.Repeat("**a** *b* `c` ", 30)
	var multiBuf strings.Builder
	multiBuf.WriteString("# 多段阶段日志测试\n\n")
	for i := 1; i <= 180; i++ {
		fmt.Fprintf(&multiBuf, "第 %d 段：%s\n\n", i, denseSpan)
	}
	multiMD := filepath.Join(dir, "multi.md")
	if err := os.WriteFile(multiMD, []byte(multiBuf.String()), 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name         string
		inputMD      string
		badOutDir    bool
		cancelOnLog  string
		wantErr      bool
		wantCanceled bool
		wantLogs     []string
		forbidLogs   []string
	}{
		{
			name:       "single-success",
			inputMD:    singleMD,
			wantLogs:   []string{"排版预处理完成：", "单段成品写入完成："},
			forbidLogs: []string{"失败", "已取消", "已超时"},
		},
		{
			name:       "single-write-error",
			inputMD:    singleMD,
			badOutDir:  true,
			wantErr:    true,
			wantLogs:   []string{"排版预处理完成：", "单段成品写入失败：耗时"},
			forbidLogs: []string{"单段成品写入完成"},
		},
		{
			name:       "multi-success",
			inputMD:    multiMD,
			wantLogs:   []string{"排版预处理完成：", "合并PDF完成：", "补连续总页码完成："},
			forbidLogs: []string{"失败", "已取消", "已超时"},
		},
		{
			name:         "cancel-before-merge",
			inputMD:      multiMD,
			cancelOnLog:  "各段打印工人已退出，开始合并并补连续总页码",
			wantErr:      true,
			wantCanceled: true,
			wantLogs:     []string{"合并PDF已取消：耗时"},
			forbidLogs:   []string{"合并PDF完成", "补连续总页码完成"},
		},
		{
			name:         "cancel-before-watermark",
			inputMD:      multiMD,
			cancelOnLog:  "合并PDF完成：",
			wantErr:      true,
			wantCanceled: true,
			wantLogs:     []string{"合并PDF完成：", "补连续总页码已取消：耗时"},
			forbidLogs:   []string{"补连续总页码完成"},
		},
		{
			name:       "watermark-write-error",
			inputMD:    multiMD,
			badOutDir:  true,
			wantErr:    true,
			wantLogs:   []string{"合并PDF完成：", "补连续总页码失败：耗时"},
			forbidLogs: []string{"补连续总页码完成"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caseRoot := filepath.Join(dir, "job-"+tc.name)
			if err := os.MkdirAll(caseRoot, 0700); err != nil {
				t.Fatal(err)
			}
			outPDF := filepath.Join(dir, tc.name+".pdf")
			if tc.badOutDir {
				outPDF = filepath.Join(dir, "nonexistent-dir-"+tc.name, "out.pdf")
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var (
				logsMu sync.Mutex
				logs   []string
			)
			logf := func(msg string) {
				logsMu.Lock()
				logs = append(logs, msg)
				logsMu.Unlock()
				if tc.cancelOnLog != "" && strings.Contains(msg, tc.cancelOnLog) {
					cancel()
				}
			}
			_, err := executeWorker(ctx, workerRequest{
				Kind:    "markdown",
				Input:   tc.inputMD,
				WorkDir: dir,
				OutPDF:  outPDF,
				Root:    caseRoot,
				Footer:  true,
				Options: MarkdownOptions{Engine: EngineWebView2},
			}, logf)
			if tc.wantErr && err == nil {
				t.Fatal("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantCanceled && !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}
			logsMu.Lock()
			joined := strings.Join(logs, "\n")
			logsMu.Unlock()
			for _, want := range tc.wantLogs {
				if !strings.Contains(joined, want) {
					t.Fatalf("missing log %q in:\n%s", want, joined)
				}
			}
			for _, forbid := range tc.forbidLogs {
				if strings.Contains(joined, forbid) {
					t.Fatalf("unexpected log %q in:\n%s", forbid, joined)
				}
			}
			if tc.wantErr {
				if _, statErr := os.Stat(outPDF); !os.IsNotExist(statErr) {
					t.Fatalf("failed run left output file %s (statErr=%v)", outPDF, statErr)
				}
			} else {
				if _, statErr := os.Stat(outPDF); statErr != nil {
					t.Fatalf("missing expected output file %s: %v", outPDF, statErr)
				}
			}
		})
	}
}

// 跨进程取消原因权威性测试：
//  1. 非用户原因（预算超时 / 内存资源保护 / 应用退出）触发 CANCEL\n 且工人抢先回报 UserCancelled=true，
//     外层必须锁定真实权威原因，绝不被工人侧猜测污染成 user_cancelled=true；
//  2. 仅显式 ErrCancelUser 记 user/true，裸 context.WithCancel 记 unknown/false；
//  3. 引擎故障先发生、父 ctx 随后被取消时，绝不得把引擎故障倒灌改写为 user_cancelled=true。
func TestSupervisorCancelReasonAuthoritativeAcrossIPC(t *testing.T) {
	t.Run("timeout-beats-worker-race-cancel", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "pid")
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		rep, err := runOwnedCommand(ctx, []string{"--lit-test-worker", "race-fake-user-cancel", path}, false, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want DeadlineExceeded, got %v", err)
		}
		if rep.Failure == nil || rep.Failure.CancelReason != CancelReasonTimeout || rep.Failure.UserCancelled || !rep.Failure.TimedOut {
			t.Fatalf("超时停机不得被工人抢先回报污染成 user_cancelled: %+v", rep.Failure)
		}
	})

	t.Run("memory-guard-beats-worker-race-cancel", func(t *testing.T) {
		origMem := checkExportMemoryFn
		t.Cleanup(func() { checkExportMemoryFn = origMem })
		path := filepath.Join(t.TempDir(), "pid")
		started := make(chan struct{})
		var startedOK atomic.Bool
		go func() {
			_, ok := waitChildPID(path, 10*time.Second)
			startedOK.Store(ok)
			close(started)
		}()
		calls := 0
		checkExportMemoryFn = func() error {
			calls++
			select {
			case <-started:
				if !startedOK.Load() {
					return fmt.Errorf("child did not start")
				}
				return fmt.Errorf("%w：测试模拟低内存", ErrMemoryGuard)
			default:
				return nil
			}
		}
		rep, err := runOwnedCommand(context.Background(), []string{"--lit-test-worker", "race-fake-user-cancel", path}, false, nil)
		if err == nil || !strings.Contains(err.Error(), "资源保护") {
			t.Fatalf("want memory guard error, got %v", err)
		}
		if rep.Failure == nil || rep.Failure.CancelReason != CancelReasonResourceGuard || rep.Failure.UserCancelled || rep.Failure.TimedOut {
			t.Fatalf("内存保护停机不得被污染成 user_cancelled: %+v", rep.Failure)
		}
	})

	t.Run("shutdown-vs-user-vs-bare-cancel", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			makeCtx    func() (context.Context, func())
			wantReason string
			wantUser   bool
		}{
			{
				name: "user-explicit",
				makeCtx: func() (context.Context, func()) {
					c, f := context.WithCancelCause(context.Background())
					return c, func() { f(ErrCancelUser) }
				},
				wantReason: CancelReasonUser,
				wantUser:   true,
			},
			{
				name: "shutdown-explicit",
				makeCtx: func() (context.Context, func()) {
					c, f := context.WithCancelCause(context.Background())
					return c, func() { f(ErrCancelShutdown) }
				},
				wantReason: CancelReasonShutdown,
				wantUser:   false,
			},
			{
				name: "bare-cancel-unknown",
				makeCtx: func() (context.Context, func()) {
					c, f := context.WithCancel(context.Background())
					return c, f
				},
				wantReason: CancelReasonUnknown,
				wantUser:   false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "pid")
				ctx, trigger := tc.makeCtx()
				defer trigger()
				type res struct {
					rep ExportReport
					err error
				}
				ch := make(chan res, 1)
				go func() {
					r, e := runOwnedCommand(ctx, []string{"--lit-test-worker", "race-fake-user-cancel", path}, false, nil)
					ch <- res{r, e}
				}()
				ready := make(chan bool, 1)
				go func() {
					_, ok := waitChildPID(path, 10*time.Second)
					ready <- ok
				}()
				if ok := <-ready; !ok {
					t.Fatal("child did not start")
				}
				trigger()
				got := <-ch
				if !errors.Is(got.err, context.Canceled) {
					t.Fatalf("want Canceled, got %v", got.err)
				}
				if got.rep.Failure == nil || got.rep.Failure.CancelReason != tc.wantReason || got.rep.Failure.UserCancelled != tc.wantUser {
					t.Fatalf("取消原因不符: got=%+v wantReason=%s wantUser=%v", got.rep.Failure, tc.wantReason, tc.wantUser)
				}
			})
		}
	})

	t.Run("engine-fail-before-late-user-cancel-never-flips-cancelled", func(t *testing.T) {
		origRun := runOwnedCommandFn
		t.Cleanup(func() { runOwnedCommandFn = origRun })
		ctx, cancelCause := context.WithCancelCause(context.Background())
		defer cancelCause(ErrCancelInternal)
		path := filepath.Join(t.TempDir(), "pid")
		runOwnedCommandFn = func(c context.Context, _ []string, _ bool, logf func(string), onLog ...func(string, string)) (ExportReport, error) {
			rep, err := origRun(c, []string{"--lit-test-worker", "engine-fail-instant", path}, false, logf, onLog...)
			// 引擎故障已经返回后，父上下文才收到用户取消信号。
			cancelCause(ErrCancelUser)
			return rep, err
		}
		dir := t.TempDir()
		var summaryLogs []string
		rep, err := runHTMLWorker(ctx, "<html></html>", workerRequest{
			Kind: "html", WorkDir: dir, OutPDF: filepath.Join(dir, "out.pdf"),
			Options: MarkdownOptions{
				Engine: EngineWebView2,
				TaskID: "task-race-01",
				OnLog: func(level, msg string) {
					if strings.HasPrefix(msg, "export_failure_summary ") {
						summaryLogs = append(summaryLogs, level+"|"+msg)
					}
				},
			},
		}, nil)
		if err == nil {
			t.Fatal("expected engine failure")
		}
		if rep.Failure == nil || rep.Failure.CancelReason != CancelReasonNone || rep.Failure.UserCancelled {
			t.Fatalf("引擎先失败后才取消，绝不得倒灌标记为用户取消: %+v", rep.Failure)
		}
		if len(summaryLogs) != 1 || !strings.HasPrefix(summaryLogs[0], "error|export_failure_summary ") {
			t.Fatalf("直接调用且带 OnLog 时必须以 error 级恰好发 1 条摘要: %v", summaryLogs)
		}
		if !strings.Contains(summaryLogs[0], "cancel_reason=none user_cancelled=false") {
			t.Fatalf("摘要字段未保持 cancel_reason=none user_cancelled=false: %s", summaryLogs[0])
		}
	})
}

// 摘要所有权测试：SuppressFailureSummaryLog=false 且传 OnLog 时恰好发 1 条 error 摘要；
// SuppressFailureSummaryLog=true 时由外层接管，监督器发 0 条。
func TestFailureSummaryLogOwnership(t *testing.T) {
	origRun := runOwnedCommandFn
	t.Cleanup(func() { runOwnedCommandFn = origRun })
	runOwnedCommandFn = func(_ context.Context, _ []string, _ bool, _ func(string), _ ...func(string, string)) (ExportReport, error) {
		return ExportReport{
			Engine:  EngineWebView2,
			Failure: BuildFailureRecordWithCancel(EngineWebView2, "task-own", errors.New("sim fail"), ExportReport{Engine: EngineWebView2}, CancelReasonNone, false, 1, 0, false, false),
		}, errors.New("sim fail")
	}
	for _, suppress := range []bool{false, true} {
		t.Run(fmt.Sprintf("suppress=%t", suppress), func(t *testing.T) {
			dir := t.TempDir()
			var got []string
			_, err := runHTMLWorker(context.Background(), "<html></html>", workerRequest{
				Kind: "html", WorkDir: dir, OutPDF: filepath.Join(dir, "out.pdf"),
				Options: MarkdownOptions{
					Engine:                    EngineWebView2,
					TaskID:                    "task-own",
					SuppressFailureSummaryLog: suppress,
					OnLog: func(level, msg string) {
						if strings.HasPrefix(msg, "export_failure_summary ") {
							got = append(got, level+"|"+msg)
						}
					},
				},
			}, nil)
			if err == nil {
				t.Fatal("expected error")
			}
			want := 1
			if suppress {
				want = 0
			}
			if len(got) != want {
				t.Fatalf("suppress=%t 摘要条数=%d，期望=%d: %v", suppress, len(got), want, got)
			}
			if want == 1 && !strings.HasPrefix(got[0], "error|export_failure_summary ") {
				t.Fatalf("直调摘要必须为 error 级别: %s", got[0])
			}
		})
	}
}

// 接收点确定性裁决测试：当 done 与 ctx.Done() 同时就绪时，连续循环 200 次，
// 无论 Go select 选中哪个分支，都必须稳定产出相同的权威取消/超时原因；
// 当 ctx 未取消且 done 就绪时，连续 200 次稳定落为 CancelReasonNone。
func TestWaitSupervisorExitDeterministicWhenSimultaneouslyReady(t *testing.T) {
	const iters = 200
	cases := []struct {
		name         string
		makeCtx      func() (context.Context, func())
		wantReason   string
		wantTimedOut bool
		wantCause    bool
	}{
		{
			name: "simultaneous-user-cancel",
			makeCtx: func() (context.Context, func()) {
				c, f := context.WithCancelCause(context.Background())
				f(ErrCancelUser)
				return c, func() {}
			},
			wantReason:   CancelReasonUser,
			wantTimedOut: false,
			wantCause:    true,
		},
		{
			name: "simultaneous-shutdown-cancel",
			makeCtx: func() (context.Context, func()) {
				c, f := context.WithCancelCause(context.Background())
				f(ErrCancelShutdown)
				return c, func() {}
			},
			wantReason:   CancelReasonShutdown,
			wantTimedOut: false,
			wantCause:    true,
		},
		{
			name: "simultaneous-deadline-exceeded",
			makeCtx: func() (context.Context, func()) {
				c, f := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				return c, f
			},
			wantReason:   CancelReasonTimeout,
			wantTimedOut: true,
			wantCause:    true,
		},
		{
			name: "simultaneous-bare-cancel-unknown",
			makeCtx: func() (context.Context, func()) {
				c, f := context.WithCancel(context.Background())
				f()
				return c, func() {}
			},
			wantReason:   CancelReasonUnknown,
			wantTimedOut: false,
			wantCause:    true,
		},
		{
			name: "done-only-active-ctx",
			makeCtx: func() (context.Context, func()) {
				return context.Background(), func() {}
			},
			wantReason:   CancelReasonNone,
			wantTimedOut: false,
			wantCause:    false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < iters; i++ {
				ctx, cleanup := tc.makeCtx()
				done := make(chan error, 1)
				done <- errors.New("worker exited with failure")
				cause, _, reason, timedOut, _ := waitSupervisorExit(ctx, done, nil, nil)
				cleanup()
				if (cause != nil) != tc.wantCause || reason != tc.wantReason || timedOut != tc.wantTimedOut {
					t.Fatalf("iter %d: cause=%v reason=%q timedOut=%v; want cause=%v reason=%q timedOut=%v",
						i, cause, reason, timedOut, tc.wantCause, tc.wantReason, tc.wantTimedOut)
				}
			}
		})
	}
}

func TestSupervisorPreservesValidChildSupervisorReason(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		wantReason   string
		wantCode     string
		wantTimedOut bool
	}{
		{"inner-resource-guard", CancelReasonResourceGuard, "memory_guard", false},
		{"inner-memory-probe", CancelReasonInternal, "memory_probe_failed", false},
		{"inner-timeout", CancelReasonTimeout, "context_deadline_exceeded", true},
		{"spurious-user-cancel", CancelReasonNone, "unknown", false},
		{"engine-fail-instant", CancelReasonNone, "kind_code=1", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pid")
			rep, err := runOwnedCommand(context.Background(), []string{"--lit-test-worker", tc.mode, path}, false, nil)
			if err == nil {
				t.Fatalf("mode=%s expected failure, got nil", tc.mode)
			}
			if rep.Failure == nil {
				t.Fatalf("mode=%s missing Failure record", tc.mode)
			}
			if rep.Failure.CancelReason != tc.wantReason || rep.Failure.ErrorCode != tc.wantCode || rep.Failure.TimedOut != tc.wantTimedOut || rep.Failure.UserCancelled {
				t.Fatalf("mode=%s failure=%+v; want reason=%s code=%s timedOut=%v user=false",
					tc.mode, rep.Failure, tc.wantReason, tc.wantCode, tc.wantTimedOut)
			}
		})
	}
}
