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
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	if handled, code := HandleWorker(args); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func readChildPID(t *testing.T, path string) uint32 {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil {
			n, err := strconv.Atoi(string(b))
			if err == nil {
				return uint32(n)
			}
		}
		time.Sleep(20 * time.Millisecond)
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
	memErr := errors.New("资源保护中止：可用物理内存不足")
	protoErr := errors.New("工人返回无效JSON")

	if got := selectSupervisorTickCause(nil, memErr, protoErr, true, false, 31*time.Second, 30*time.Second); !errors.Is(got, memErr) {
		t.Fatalf("资源保护应优先于协议异常和启动超时: got=%v", got)
	}
	if got := selectSupervisorTickCause(context.Canceled, nil, protoErr, true, false, 31*time.Second, 30*time.Second); !errors.Is(got, context.Canceled) {
		t.Fatalf("主动取消不得被启动超时覆盖: got=%v", got)
	}
	if got := selectSupervisorTickCause(nil, nil, protoErr, true, false, 31*time.Second, 30*time.Second); !errors.Is(got, protoErr) {
		t.Fatalf("协议异常不得被启动超时覆盖: got=%v", got)
	}
	got := selectSupervisorTickCause(nil, nil, nil, true, false, 31*time.Second, 30*time.Second)
	var startup *browserStartupError
	if !errors.As(got, &startup) {
		t.Fatalf("纯启动超时应返回可重试启动错误: got=%v", got)
	}
	if got := selectSupervisorTickCause(nil, nil, nil, true, true, 31*time.Second, 30*time.Second); got != nil {
		t.Fatalf("browser-ready 后不应触发启动超时: got=%v", got)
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
	var memChecks int
	checkExportMemoryFn = func() error {
		memChecks++
		if memChecks == 1 {
			return nil // 允许首次启动预检通过，使监督循环进入监控阶段
		}
		return errors.New("资源保护中止：测试模拟低内存")
	}

	calls := 0
	var logs []string
	start := time.Now()
	_, err := retryBrowserStartup(context.Background(), 0, func(ctx context.Context) (ExportReport, error) {
		calls++
		pidPath := filepath.Join(t.TempDir(), "pid")
		report, runErr := runOwnedCommand(ctx, []string{"--lit-test-worker", "sleep", pidPath}, true, func(s string) {
			logs = append(logs, s)
		})
		if b, readErr := os.ReadFile(pidPath); readErr == nil {
			if n, convErr := strconv.Atoi(string(b)); convErr == nil {
				assertProcessExited(t, uint32(n))
			}
		}
		return report, runErr
	}, func(s string) {
		logs = append(logs, s)
	})
	elapsed := time.Since(start)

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
	if elapsed >= 900*time.Millisecond {
		t.Fatalf("低内存回收不应等待 1 秒宽限: elapsed=%v", elapsed)
	}
	joined := strings.Join(logs, "\n")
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

			var logs []string
			logf := func(msg string) {
				logs = append(logs, msg)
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
			joined := strings.Join(logs, "\n")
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
