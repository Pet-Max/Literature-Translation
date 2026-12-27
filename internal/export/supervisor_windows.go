//go:build windows

package export

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const maxWorkerLog = 256 << 10

var (
	exportSlot            = make(chan struct{}, 1)
	cleanupBlocked        atomic.Bool
	checkExportMemoryFn   = checkExportMemory
	browserStartupTimeout = 30 * time.Second
)

type memoryStatus struct {
	Length, Load                                                                                         uint32
	TotalPhys, AvailPhys, TotalPageFile, AvailPageFile, TotalVirtual, AvailVirtual, AvailExtendedVirtual uint64
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func checkExportMemory() error {
	m := memoryStatus{}
	m.Length = uint32(unsafe.Sizeof(m))
	ok, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	if ok == 0 {
		return fmt.Errorf("%w: %w", ErrMemoryProbe, err)
	}
	if m.AvailPhys < 2<<30 || m.AvailPageFile < 1<<30 {
		return fmt.Errorf("%w：可用物理内存 %.2f GiB，可用提交额度 %.2f GiB", ErrMemoryGuard, float64(m.AvailPhys)/(1<<30), float64(m.AvailPageFile)/(1<<30))
	}
	return nil
}

type jobAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodUserTime, ThisPeriodKernelTime int64
	PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses         uint32
}

func newExportJob() (windows.Handle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

func activeJobProcesses(job windows.Handle) (uint32, error) {
	var a jobAccounting
	err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&a)), uint32(unsafe.Sizeof(a)), nil)
	return a.ActiveProcesses, err
}

func waitEmptyJob(job windows.Handle, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	for {
		n, err := activeJobProcesses(job)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("仍有 %d 个任务所属进程", n)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

type boundedOutput struct {
	mu   sync.Mutex
	data []byte
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if n >= maxWorkerLog {
		b.data = append(b.data[:0], p[n-maxWorkerLog:]...)
	} else {
		if len(b.data)+n > maxWorkerLog {
			b.data = append(b.data[:0], b.data[len(b.data)+n-maxWorkerLog:]...)
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}
func (b *boundedOutput) String() string { b.mu.Lock(); defer b.mu.Unlock(); return string(b.data) }

type eventOutput struct {
	mu          sync.Mutex
	pending     []byte
	final       *workerEvent
	protocolErr error
	ready       atomic.Bool
	logf        func(string)
	onLog       func(string, string)
	job         windows.Handle
}

func (e *eventOutput) Write(p []byte) (int, error) {
	e.mu.Lock()
	var logs []workerEvent
	defer func() {
		e.mu.Unlock()
		for _, event := range logs {
			if e.onLog != nil {
				e.onLog(event.Level, event.Message)
			} else if e.logf != nil {
				e.logf(event.Message)
			}
		}
	}()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			i = len(p) - 1
		}
		end := i + 1
		if len(e.pending)+end > 64<<10 {
			e.protocolErr = fmt.Errorf("%w: 工人协议单行超出64 KiB", ErrWorkerProtocol)
			e.pending = nil
			return n, nil
		}
		e.pending = append(e.pending, p[:end]...)
		p = p[end:]
		if e.pending[len(e.pending)-1] != '\n' {
			continue
		}
		var event workerEvent
		if err := json.Unmarshal(e.pending, &event); err != nil {
			e.protocolErr = fmt.Errorf("%w: 工人返回无效JSON: %w", ErrWorkerProtocol, err)
		} else {
			switch event.Type {
			case "log":
				if event.Level == "" {
					event.Level = "info"
				}
				if event.Level != "info" && event.Level != "warn" && event.Level != "error" {
					e.protocolErr = fmt.Errorf("%w: 工人日志级别无效", ErrWorkerProtocol)
				} else {
					logs = append(logs, event)
				}
			case "browser-ready":
				if err := verifyBrowserJob(e.job, event.PID); err != nil {
					e.protocolErr = fmt.Errorf("%w: %w", ErrWorkerProtocol, err)
				} else {
					e.ready.Store(true)
				}
			case "result":
				if e.final != nil {
					e.protocolErr = fmt.Errorf("%w: 工人重复返回完成结果", ErrWorkerProtocol)
				} else {
					copy := event
					e.final = &copy
				}
			default:
				e.protocolErr = fmt.Errorf("%w: 未知工人事件 %q", ErrWorkerProtocol, event.Type)
			}
		}
		e.pending = nil
	}
	return n, nil
}

type memoryCheckResult struct {
	err   error
	guard bool
	probe bool
}

func classifyExportMemoryError(err error) memoryCheckResult {
	if err == nil {
		return memoryCheckResult{}
	}
	if errors.Is(err, ErrMemoryGuard) {
		return memoryCheckResult{err: err, guard: true}
	}
	if !errors.Is(err, ErrMemoryProbe) {
		err = fmt.Errorf("%w: %w", ErrMemoryProbe, err)
	}
	return memoryCheckResult{err: err, probe: true}
}

// selectSupervisorTickCause 在同一次采样内同时锁定错误与原因，不从失败文案猜测。
// 真低内存优先于父取消，读取失败不能抢占已确认的父取消，也不能成为可重试的启动故障。
func selectSupervisorTickCause(ctx context.Context, mem memoryCheckResult, protocolErr error, startupExpired bool) (error, string, bool) {
	ctxErr := ctx.Err()
	switch {
	case mem.guard:
		return mem.err, CancelReasonResourceGuard, false
	case ctxErr != nil:
		reason, _, timedOut := CancelReasonFromContext(ctx)
		return ctxErr, reason, timedOut
	case mem.probe:
		return mem.err, CancelReasonInternal, false
	case protocolErr != nil:
		return protocolErr, CancelReasonInternal, false
	case startupExpired:
		return &browserStartupError{errors.New("WebView2初始化超时（30秒）")}, CancelReasonTimeout, true
	default:
		return nil, CancelReasonNone, false
	}
}

// waitSupervisorExit 定义父进程接收工人退出与取消信号时的确定性裁决边界：
// 接收点若 ctx 已取消/超时（即使 done 与 ctx.Done() 同时就绪），一律按 ctx 权威原因裁决；
// 接收点若 ctx 未取消，则锁定为非取消的工人结果。这是父进程接收点的裁决规则，
// 不声称能从异步进程精确还原物理先后顺序。
func waitSupervisorExit(
	ctx context.Context,
	done <-chan error,
	tickCh <-chan time.Time,
	checkTick func() (stopErr error, reason string, timedOut bool),
) (cause, waitErr error, stopReason string, stopTimedOut, rootExited bool) {
	stopReason = CancelReasonNone
	for {
		select {
		case waitErr = <-done:
			rootExited = true
			if ctx.Err() != nil {
				cause = ctx.Err()
				stopReason, _, stopTimedOut = CancelReasonFromContext(ctx)
			}
			return
		case <-ctx.Done():
			cause = ctx.Err()
			stopReason, _, stopTimedOut = CancelReasonFromContext(ctx)
			return
		case <-tickCh:
			if checkTick == nil {
				continue
			}
			if stopErr, reason, timedOut := checkTick(); stopErr != nil {
				cause = stopErr
				stopReason = reason
				stopTimedOut = timedOut
				return
			}
		}
	}
}

// runOwnedCommand is also exercised by the test host with gated fake workers.
// Job ownership is established BEFORE sending GO; no PID/name based tree killing.
func runOwnedCommand(ctx context.Context, args []string, browserStartup bool, logf func(string), onLog ...func(string, string)) (ExportReport, error) {
	var report ExportReport
	if err := ctx.Err(); err != nil {
		reason, _, timedOut := CancelReasonFromContext(ctx)
		report.Failure = BuildFailureRecordWithCancel("", "", err, report, reason, timedOut, 0, 0, false, false)
		return report, err
	}
	mem := classifyExportMemoryError(checkExportMemoryFn())
	if cause, reason, timedOut := selectSupervisorTickCause(ctx, mem, nil, false); cause != nil {
		report.Failure = BuildFailureRecordWithCancel("", "", cause, report, reason, timedOut, 1, 0, false, false)
		return report, cause
	}
	job, err := newExportJob()
	if err != nil {
		return report, fmt.Errorf("无法创建导出进程组: %w", err)
	}
	defer windows.CloseHandle(job)
	exe, err := os.Executable()
	if err != nil {
		return report, err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = 2 * time.Second
	events := &eventOutput{logf: logf, job: job}
	if len(onLog) > 0 {
		events.onLog = onLog[0]
	}
	stderr := &boundedOutput{}
	cmd.Stdout = events
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return report, err
	}
	defer stdin.Close()
	if err = cmd.Start(); err != nil {
		return report, err
	}
	// The child cannot create descendants until it receives the gate.
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, proc)
		windows.CloseHandle(proc)
	}
	if err != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return report, fmt.Errorf("导出工人无法归组，已禁止无保护运行: %w", err)
	}
	if _, err = io.WriteString(stdin, workerGate+"\n"); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = cmd.Wait()
		if e := waitEmptyJob(job, 3*time.Second); e != nil {
			cleanupBlocked.Store(true)
			return report, errors.Join(err, ErrCleanup, e)
		}
		return report, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	cause, waitErr, stopReason, stopTimedOut, rootExited := waitSupervisorExit(ctx, done, ticker.C, func() (error, string, bool) {
		events.mu.Lock()
		protocolErr := events.protocolErr
		events.mu.Unlock()
		mem := classifyExportMemoryError(checkExportMemoryFn())
		startupExpired := browserStartup && !events.ready.Load() && time.Since(start) > browserStartupTimeout
		return selectSupervisorTickCause(ctx, mem, protocolErr, startupExpired)
	})
	if cause != nil {
		if !rootExited {
			_, _ = io.WriteString(stdin, "CANCEL\n")
			// Low memory must not wait for slow COM shutdown.
			grace := time.Second
			if stopReason == CancelReasonResourceGuard && errors.Is(cause, ErrMemoryGuard) {
				grace = 0
			}
			select {
			case waitErr = <-done:
				rootExited = true
			case <-time.After(grace):
			}
		}
		if err := windows.TerminateJobObject(job, 1); err != nil {
			cause = errors.Join(cause, fmt.Errorf("终止导出进程组: %w", err))
		}
		if !rootExited {
			select {
			case waitErr = <-done:
				rootExited = true
			case <-time.After(3 * time.Second):
			}
		}
	}
	// Successful root exit is NOT proof that browser/GPU descendants exited.
	grace := 2 * time.Second
	if cause != nil || waitErr != nil {
		grace = 0
	}
	if err := waitEmptyJob(job, grace); err != nil {
		if logf != nil {
			if grace > 0 {
				logf("正常退出宽限结束，回收本次任务所属进程组")
			} else {
				logf("任务已中止或异常退出，回收本次任务所属进程组")
			}
		}
		killErr := windows.TerminateJobObject(job, 1)
		if err = waitEmptyJob(job, 3*time.Second); err != nil {
			cleanupBlocked.Store(true)
			retErr := errors.Join(cause, ErrCleanup, killErr, err)
			report.Failure = BuildFailureRecordWithCancel("", "", retErr, report, stopReason, stopTimedOut, 1, 0, false, false)
			return report, retErr
		}
	}
	if logf != nil {
		logf("所属进程已全部退出（0残留）")
	}
	if !rootExited {
		cleanupBlocked.Store(true)
		retErr := errors.Join(cause, ErrCleanup, errors.New("工人Wait未完成"))
		report.Failure = BuildFailureRecordWithCancel("", "", retErr, report, stopReason, stopTimedOut, 1, 0, false, false)
		return report, retErr
	}
	if cause != nil {
		// 监督器在确定停机分支的瞬间已锁定权威 stopReason；即使工人抢先回报 result 也不采信工人侧猜测。
		report.Failure = BuildFailureRecordWithCancel("", "", cause, report, stopReason, stopTimedOut, 1, 0, false, false)
		if report.Failure.Stage == "unknown" {
			if browserStartup && !events.ready.Load() {
				report.Failure.Stage = "startup"
			} else {
				report.Failure.Stage = "export"
			}
		}
		return report, cause
	}
	events.mu.Lock()
	defer events.mu.Unlock()
	if events.protocolErr != nil {
		report.Failure = BuildFailureRecordWithCancel("", "", events.protocolErr, report, CancelReasonInternal, false, 1, 0, false, false)
		return report, events.protocolErr
	}
	if len(bytes.TrimSpace(events.pending)) > 0 {
		err := fmt.Errorf("%w: 工人协议尾行不完整", ErrWorkerProtocol)
		report.Failure = BuildFailureRecordWithCancel("", "", err, report, CancelReasonInternal, false, 1, 0, false, false)
		return report, err
	}
	if events.final == nil {
		err := fmt.Errorf("导出工人未返回结果: %v；%s", waitErr, tailText(stderr.String(), 1000))
		report.Failure = BuildFailureRecordWithCancel("", "", err, report, CancelReasonNone, false, 1, 0, false, false)
		return report, err
	}
	if events.final.Report != nil {
		report = *events.final.Report
	}
	if events.final.Error != "" {
		// 父进程接收工人退出时 ctx 未取消，按接收点裁决规则锁定权威取消原因为 none，不再受后续延迟取消影响。
		var retErr error
		switch events.final.ErrorKind {
		case "startup":
			retErr = &browserStartupError{errors.New(events.final.Error)}
		case "cleanup":
			retErr = fmt.Errorf("%w: %s", ErrCleanup, events.final.Error)
		default:
			if report.Typst != nil && report.Typst.ErrorCategory != "" {
				retErr = &TypstError{
					Category:         report.Typst.ErrorCategory,
					Message:          events.final.Error,
					AllowManualRetry: report.Typst.AllowManualRetry,
				}
			} else {
				retErr = errors.New(events.final.Error)
			}
		}
		if report.Failure == nil {
			report.Failure = BuildFailureRecordWithCancel(report.Engine, "", retErr, report, CancelReasonNone, errors.Is(retErr, context.DeadlineExceeded), 1, 0, false, false)
		} else {
			// 外层自身未触及取消/超时（cause == nil）：保留内层子监督器锁定的权威原因
			// （timeout / resource_guard / internal），同时防堵工人侧自猜 user / shutdown / unknown。
			switch report.Failure.CancelReason {
			case CancelReasonTimeout:
				report.Failure.TimedOut = true
			case CancelReasonResourceGuard, CancelReasonInternal:
			default:
				if report.Failure.TimedOut {
					report.Failure.CancelReason = CancelReasonTimeout
				} else {
					report.Failure.CancelReason = CancelReasonNone
				}
			}
			report.Failure.UserCancelled = false
		}
		return report, retErr
	}
	if waitErr != nil {
		err := fmt.Errorf("导出工人异常退出: %w；%s", waitErr, tailText(stderr.String(), 1000))
		report.Failure = BuildFailureRecordWithCancel(report.Engine, "", err, report, CancelReasonNone, false, 1, 0, false, false)
		return report, err
	}
	return report, nil
}

func verifyBrowserJob(job windows.Handle, pid uint32) error {
	if job == 0 || pid == 0 {
		return errors.New("浏览器进程归属信息缺失")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("无法验证浏览器归属: %w", err)
	}
	defer windows.CloseHandle(h)
	var inside int32
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")
	ok, _, err := proc.Call(uintptr(h), uintptr(job), uintptr(unsafe.Pointer(&inside)))
	if ok == 0 {
		return fmt.Errorf("浏览器归组验证失败: %w", err)
	}
	if inside == 0 {
		return errors.New("浏览器不属于本次导出进程组，拒绝继续打印")
	}
	return nil
}

func tailText(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[len(r)-n:]
	}
	return strings.TrimSpace(string(r))
}

type jobMarker struct {
	Version int    `json:"version"`
	Nonce   string `json:"nonce"`
	PID     uint32 `json:"pid"`
	Created uint64 `json:"created"`
}

func jobBase() string { return filepath.Join(os.TempDir(), "literature-export-jobs-v1") }
func processCreated(pid uint32) (uint64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	err = windows.GetProcessTimes(h, &c, &e, &k, &u)
	return uint64(c.HighDateTime)<<32 | uint64(c.LowDateTime), err
}

func makeJobDir() (string, jobMarker, error) {
	base := jobBase()
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", jobMarker{}, err
	}
	root, err := os.MkdirTemp(base, "job-")
	if err != nil {
		return "", jobMarker{}, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		_ = os.Remove(root)
		return "", jobMarker{}, err
	}
	created, err := processCreated(uint32(os.Getpid()))
	if err != nil {
		_ = os.Remove(root)
		return "", jobMarker{}, err
	}
	m := jobMarker{Version: 1, Nonce: hex.EncodeToString(nonce[:]), PID: uint32(os.Getpid()), Created: created}
	data, _ := json.Marshal(m)
	err = os.WriteFile(filepath.Join(root, "owner.json"), data, 0600)
	if err != nil {
		_ = os.Remove(filepath.Join(root, "owner.json"))
		_ = os.Remove(root)
	}
	return root, m, err
}

func removeOwnedJob(root string, owner jobMarker) error {
	base, err := filepath.Abs(jobBase())
	if err != nil {
		return err
	}
	path, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if filepath.Dir(path) != base || !strings.HasPrefix(filepath.Base(path), "job-") {
		return errors.New("拒绝清理不属于导出根目录的路径")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("拒绝清理链接目录")
	}
	var actual jobMarker
	data, err := os.ReadFile(filepath.Join(path, "owner.json"))
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &actual) != nil || actual != owner || owner.Version != 1 || len(owner.Nonce) != 32 {
		return errors.New("目录归属标记不匹配")
	}
	// Root.RemoveAll never follows links outside its root.
	r, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer r.Close()
	var last error
	for _, delay := range []time.Duration{0, 100 * time.Millisecond, 300 * time.Millisecond, time.Second} {
		time.Sleep(delay)
		last = r.RemoveAll(filepath.Base(path))
		if last == nil {
			return nil
		}
	}
	return last
}

// Only marked directories whose exact owner process has exited are eligible.
// Unknown/denied process identity and unmarked legacy folders are left alone.
func CleanupStaleJobs(logf func(string)) {
	entries, err := os.ReadDir(jobBase())
	if err != nil {
		return
	}
	for i, e := range entries {
		if i >= 128 {
			break
		}
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "job-") {
			continue
		}
		root := filepath.Join(jobBase(), e.Name())
		data, err := os.ReadFile(filepath.Join(root, "owner.json"))
		if err != nil {
			continue
		}
		var m jobMarker
		if json.Unmarshal(data, &m) != nil || m.Version != 1 || len(m.Nonce) != 32 || m.PID == 0 {
			continue
		}
		created, err := processCreated(m.PID)
		if err == nil && created == m.Created {
			continue
		}
		if err != nil && !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < 30*time.Second {
			continue
		}
		if err = removeOwnedJob(root, m); err != nil && logf != nil {
			logf(fmt.Sprintf("旧导出临时文件暂未清理：%s（%v）", root, err))
		}
	}
}

func runOwnedWorker(ctx context.Context, req workerRequest, logf func(string)) (ExportReport, error) {
	return runHTMLWorker(ctx, "", req, logf)
}

const (
	htmlWorkerBudget     = 180 * time.Second
	markdownWorkerBudget = 1800 * time.Second
)

// exportWorkerBudget 返回独立导出工人链的总超时预算。
// Markdown 全文导出统一使用 1800 秒预算，以兼容正文较短但包含大量插图或公式的文档。
func exportWorkerBudget(kind string) time.Duration {
	if kind == "markdown" {
		return markdownWorkerBudget
	}
	return htmlWorkerBudget
}

func runHTMLWorker(ctx context.Context, html string, req workerRequest, logf func(string)) (report ExportReport, retErr error) {
	parentCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, exportWorkerBudget(req.Kind))
	defer cancel()
	attempts := 0
	if req.Kind != "html" {
		report, retErr = runWorkerAttempt(ctx, html, req, logf)
		if retErr == nil || (!errors.Is(retErr, context.Canceled) && !errors.Is(retErr, context.DeadlineExceeded)) {
			attempts = 1
		} else if report.Failure != nil && report.Failure.Attempt > 0 {
			attempts = report.Failure.Attempt
		}
	} else {
		report, retErr = retryBrowserStartup(ctx, 5*time.Second, func(ctx context.Context) (ExportReport, error) {
			attempts++
			return runWorkerAttempt(ctx, html, req, logf)
		}, logf)
	}
	if retErr != nil {
		taskID := req.Options.TaskID
		if taskID == "" && report.Failure != nil && report.Failure.TaskID != "" {
			taskID = report.Failure.TaskID
		}
		if report.Failure == nil {
			// 未经 runOwnedCommand 锁定 Failure 的前置失败（如进入时已取消、输出文件已存在、校验失败或单测替身）：
			// 仅当 retErr 本身是取消/超时错误时才采集上下文原因，绝不把业务失败事后改写为取消。
			reason, timedOut := CancelReasonNone, errors.Is(retErr, context.DeadlineExceeded)
			if errors.Is(retErr, context.Canceled) {
				reason, _, timedOut = CancelReasonFromContext(parentCtx)
				if reason == CancelReasonNone {
					reason = CancelReasonUnknown
				}
			} else if timedOut {
				reason = CancelReasonTimeout
			}
			if attempts <= 0 && reason == CancelReasonNone && !timedOut {
				attempts = 1
			}
			report.Failure = BuildFailureRecordWithCancel(req.Options.Engine, taskID, retErr, report, reason, timedOut, attempts, 0, false, false)
		} else {
			// 保留监督器在停机瞬间锁定的权威 CancelReason / UserCancelled / TimedOut，绝不用事后 ctx.Err() 覆盖。
			if taskID != "" {
				report.Failure.TaskID = taskID
			}
			if report.Failure.Engine == "" || report.Failure.Engine == "unknown" {
				report.Failure.Engine = req.Options.Engine
			}
			if req.Kind == "html" {
				if attempts > 0 {
					report.Failure.Attempt = attempts
				}
			} else if report.Failure.Attempt <= 0 && report.Failure.CancelReason == CancelReasonNone && !report.Failure.TimedOut {
				if attempts > 0 {
					report.Failure.Attempt = attempts
				} else {
					report.Failure.Attempt = 1
				}
			}
			if strings.TrimSpace(report.Failure.CancelReason) == "" {
				report.Failure.CancelReason = CancelReasonNone
			}
			report.Failure.UserCancelled = report.Failure.CancelReason == CancelReasonUser
			report.Failure.Cleanup = cleanupStatus(retErr, report.CleanupIncomplete)
		}
		// 摘要所有权由显式 SuppressFailureSummaryLog 决定：
		// - 经由 pipeline 或工人进程内部调用时置 true，由最外层协调器唯一输出一次；
		// - 直接调用 export.PrintMarkdown / PrintHTML（无论是否传 OnLog）时在此唯一输出一次。
		if !req.Options.SuppressFailureSummaryLog {
			line := report.Failure.LogLine()
			if req.Options.OnLog != nil {
				req.Options.OnLog("error", line)
			} else if logf != nil {
				logf(line)
			}
		}
	}
	return report, retErr
}

var runOwnedCommandFn = runOwnedCommand

func runWorkerAttempt(ctx context.Context, html string, req workerRequest, logf func(string)) (report ExportReport, retErr error) {
	var err error
	req.WorkDir, err = filepath.Abs(req.WorkDir)
	if err != nil {
		return report, err
	}
	req.OutPDF, err = filepath.Abs(req.OutPDF)
	if err != nil {
		return report, err
	}
	if req.Kind == "markdown" {
		req.Input, err = filepath.Abs(req.Input)
		if err != nil {
			return report, err
		}
	}
	if cleanupBlocked.Load() {
		return report, ErrCleanup
	}
	select {
	case exportSlot <- struct{}{}:
		defer func() { <-exportSlot }()
	case <-ctx.Done():
		return report, ctx.Err()
	}
	if cleanupBlocked.Load() {
		return report, ErrCleanup
	}
	ctx, cancel := context.WithTimeout(ctx, exportWorkerBudget(req.Kind))
	defer cancel()
	if _, err := os.Lstat(req.OutPDF); !os.IsNotExist(err) {
		if err == nil {
			err = os.ErrExist
		}
		return report, fmt.Errorf("暂存输出必须是新文件: %w", err)
	}
	CleanupStaleJobs(logf)
	root, owner, err := makeJobDir()
	if err != nil {
		return report, err
	}
	defer func() {
		if !cleanupBlocked.Load() {
			if err := removeOwnedJob(root, owner); err != nil {
				warning := fmt.Sprintf("PDF状态不变，但临时文件清理异常：%s（%v）", root, err)
				report.Warnings = append(report.Warnings, warning)
				report.CleanupIncomplete = true
				if req.Options.OnLog != nil {
					req.Options.OnLog("warn", warning)
				} else if logf != nil {
					logf(warning)
				}
			}
		}
	}()
	req.Root = root
	if req.Kind == "html" {
		req.Input = filepath.Join(root, "input.html")
		if err = os.WriteFile(req.Input, []byte(html), 0600); err != nil {
			return report, err
		}
	}
	data, err := json.Marshal(req)
	if err != nil {
		return report, err
	}
	path := filepath.Join(root, "request.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		return report, err
	}
	report, err = runOwnedCommandFn(ctx, []string{workerFlag, path}, req.Kind == "html" && req.Options.Engine == EngineWebView2, logf, req.Options.OnLog)
	if err == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
	}
	if err != nil {
		_ = os.Remove(req.OutPDF)
		if req.Options.Engine == EngineTypst {
			var te *TypstError
			if !errors.As(err, &te) {
				allowRetry := !errors.Is(err, context.Canceled) &&
					!errors.Is(err, ErrCleanup) &&
					!errors.Is(err, ErrMemoryGuard) &&
					!errors.Is(err, ErrMemoryProbe) &&
					!errors.Is(err, ErrWorkerProtocol)
				cat := "compile_crash_or_bad_pdf"
				if !allowRetry {
					cat = "canceled_or_guard"
				} else if errors.Is(err, context.DeadlineExceeded) {
					cat = "compile_timeout"
				}
				if report.Typst == nil {
					report.Typst = &TypstReport{}
				}
				report.Typst.ErrorCategory = cat
				report.Typst.AllowManualRetry = allowRetry
				return report, &TypstError{Category: cat, Message: err.Error(), AllowManualRetry: allowRetry, Cause: err}
			}
		}
		return report, err
	}
	err = validateFinishedPDF(req.OutPDF)
	if err != nil {
		_ = os.Remove(req.OutPDF)
		if req.Options.Engine == EngineTypst {
			if report.Typst == nil {
				report.Typst = &TypstReport{}
			}
			report.Typst.ErrorCategory = "compile_crash_or_bad_pdf"
			report.Typst.AllowManualRetry = true
			return report, &TypstError{Category: "compile_crash_or_bad_pdf", Message: err.Error(), AllowManualRetry: true, Cause: err}
		}
	}
	return report, err
}

func validateFinishedPDF(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [5]byte
	if _, err = io.ReadFull(f, header[:]); err != nil || string(header[:]) != "%PDF-" {
		return errors.New("工人未生成有效PDF头")
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < 16 {
		return errors.New("PDF文件异常短")
	}
	_, err = f.Seek(max(0, st.Size()-1024), io.SeekStart)
	if err != nil {
		return err
	}
	end, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if !bytes.Contains(end, []byte("%%EOF")) {
		return errors.New("PDF未完成写入，拒绝发布")
	}
	return nil
}
