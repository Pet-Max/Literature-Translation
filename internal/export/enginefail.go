package export

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// 导出引擎自身异常退出（浏览器进程在打印完成前退出）时的用户说明与报告分类。
//
// 原则：文案只陈述已经确认的事实——引擎的哪个进程、在哪个阶段退出，本次没有发布成品，下一步怎么办。
// 具体原因（进程类型、错误码、浏览器输出的三个窗口）留在诊断日志里；不把推测写进文案，
// 也不把浏览器输出里的任何一行直接称为根因。

// engineFailureGuidance 是给用户的处置建议。三个导出引擎都适用。
const engineFailureGuidance = "请保留诊断记录，并在普通桌面环境重试；持续失败时可手动选择其他导出引擎。"

// engineFailureMarker 标记“导出引擎异常退出、没有发布任何成品”的错误。
// 报告据此记一条阻断诊断；它不是内容门禁（printContentError），也不属于可重试的启动类故障。
type engineFailureMarker interface {
	engineFailureFact() string
}

// engineFailureDiagnostic 把引擎故障整理成一条阻断诊断：只带事实，不带浏览器输出，且不重复拼接“未生成本次 PDF”。
func engineFailureDiagnostic(err error) (ContentDiagnostic, bool) {
	var ef engineFailureMarker
	if !errors.As(err, &ef) {
		return ContentDiagnostic{}, false
	}
	summary := ef.engineFailureFact()
	if !strings.Contains(summary, "未生成本次 PDF") {
		summary += "，未生成本次 PDF"
	}
	return ContentDiagnostic{
		Code:     "engine_failed",
		Severity: "blocking",
		Count:    1,
		Summary:  summary,
	}, true
}

// 显式取消与资源保护原因哨兵：由发起方或监督器传入，
// 避免把裸 context.Canceled 反推为用户取消，也避免凭错误文案子串推断资源保护。
var (
	ErrCancelUser     = errors.New("cancel_reason:user")
	ErrCancelShutdown = errors.New("cancel_reason:shutdown")
	ErrCancelInternal = errors.New("cancel_reason:internal")
	ErrMemoryGuard    = errors.New("资源保护中止")
	ErrMemoryProbe    = errors.New("无法读取系统内存状态，已停止导出")
	ErrWorkerProtocol = errors.New("工人协议异常")
)

const (
	CancelReasonNone          = "none"
	CancelReasonUser          = "user"
	CancelReasonShutdown      = "shutdown"
	CancelReasonTimeout       = "timeout"
	CancelReasonResourceGuard = "resource_guard"
	CancelReasonInternal      = "internal"
	CancelReasonUnknown       = "unknown"
)

// CancelReasonFromContext 读取上下文当前已锁定的显式取消/超时原因。
// 裸 context.WithCancel 未附带 ErrCancelUser 时返回 ("unknown", false, false)，绝不臆断为用户取消。
func CancelReasonFromContext(ctx context.Context) (reason string, userCancelled, timedOut bool) {
	if ctx == nil || ctx.Err() == nil {
		return CancelReasonNone, false, false
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return CancelReasonTimeout, false, true
	}
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, ErrCancelUser):
		return CancelReasonUser, true, false
	case errors.Is(cause, ErrCancelShutdown):
		return CancelReasonShutdown, false, false
	case errors.Is(cause, ErrCancelInternal):
		return CancelReasonInternal, false, false
	default:
		return CancelReasonUnknown, false, false
	}
}

func cancelReasonFromErr(ctxErr error) (reason string, timedOut bool) {
	if ctxErr == nil {
		return CancelReasonNone, false
	}
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return CancelReasonTimeout, true
	}
	switch {
	case errors.Is(ctxErr, ErrCancelUser):
		return CancelReasonUser, false
	case errors.Is(ctxErr, ErrCancelShutdown):
		return CancelReasonShutdown, false
	case errors.Is(ctxErr, ErrCancelInternal):
		return CancelReasonInternal, false
	case errors.Is(ctxErr, context.Canceled):
		return CancelReasonUnknown, false
	default:
		return CancelReasonNone, false
	}
}

// ExportFailureRecord 记录失败导出路径的结构化故障字段（成功时为 nil，不出现在成功报告 JSON 中）。
// 所有字段只陈述已确认事实，无法确认的字段显式记为 "unknown"，不包含文件路径或文献正文。
// CancelReason 枚举：none | user | shutdown | timeout | resource_guard | internal | unknown；
// UserCancelled 严格等价于 CancelReason == "user"。
type ExportFailureRecord struct {
	Engine        string `json:"engine"`
	TaskID        string `json:"task_id"`
	Stage         string `json:"stage"`
	ProcessKind   string `json:"process_kind"`
	ErrorCode     string `json:"error_code"`
	ErrorSource   string `json:"error_source"`
	CancelReason  string `json:"cancel_reason"`
	UserCancelled bool   `json:"user_cancelled"`
	TimedOut      bool   `json:"timed_out"`
	StagedPDF     bool   `json:"staged_pdf"`
	Published     bool   `json:"published"`
	Cleanup       string `json:"cleanup"`
	Attempt       int    `json:"attempt"`
	GPUExits      int    `json:"gpu_exits"`
}

// NewTaskID 生成不含路径、用户名或文献内容的随机任务标识（供 CLI 或无外部任务 ID 的调用方使用）。
func NewTaskID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "task-unknown"
	}
	return "task-" + hex.EncodeToString(b[:])
}

func sanitizeStructToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	s = strings.ReplaceAll(s, "\r", "_")
	s = strings.ReplaceAll(s, "\n", "_")
	s = strings.ReplaceAll(s, " ", "_")
	return s
}

// LogLine 将结构化故障记录格式化为单行 key=value 摘要（由所有权层以 error 级别唯一输出一次）。
func (f *ExportFailureRecord) LogLine() string {
	if f == nil {
		return ""
	}
	reason := strings.TrimSpace(f.CancelReason)
	if reason == "" {
		reason = CancelReasonNone
	}
	return fmt.Sprintf(
		"export_failure_summary engine=%s task_id=%s stage=%s process_kind=%s error_code=%s error_source=%s cancel_reason=%s user_cancelled=%t timed_out=%t staged_pdf=%t published=%t cleanup=%s attempt=%d gpu_exits=%d",
		sanitizeStructToken(f.Engine),
		sanitizeStructToken(f.TaskID),
		sanitizeStructToken(f.Stage),
		sanitizeStructToken(f.ProcessKind),
		sanitizeStructToken(f.ErrorCode),
		sanitizeStructToken(f.ErrorSource),
		sanitizeStructToken(reason),
		f.UserCancelled,
		f.TimedOut,
		f.StagedPDF,
		f.Published,
		sanitizeStructToken(f.Cleanup),
		f.Attempt,
		f.GPUExits,
	)
}

// BuildFailureRecord 根据真实错误类型、显式上下文原因、重试次数及发布/清理结果构造结构化故障记录。
// 仅从 ctxErr（而非 err 内部包裹的子上下文取消）推导 CancelReason / UserCancelled，
// 防止浏览器断开或工人内部取消被误标为用户取消。
func BuildFailureRecord(engine, taskID string, err error, report ExportReport, ctxErr error, attempt, gpuExits int, stagedPDF, published bool) *ExportFailureRecord {
	reason, timedOut := cancelReasonFromErr(ctxErr)
	return BuildFailureRecordWithCancel(engine, taskID, err, report, reason, timedOut, attempt, gpuExits, stagedPDF, published)
}

// BuildFailureRecordWithCancel 使用调用方在停机瞬间锁定的权威取消/超时原因构造结构化故障记录。
func BuildFailureRecordWithCancel(engine, taskID string, err error, report ExportReport, cancelReason string, timedOut bool, attempt, gpuExits int, stagedPDF, published bool) *ExportFailureRecord {
	if attempt < 0 {
		attempt = 0
	}
	cancelReason = strings.TrimSpace(cancelReason)
	if cancelReason == "" {
		cancelReason = CancelReasonNone
	}
	isMemoryGuard := errors.Is(err, ErrMemoryGuard)
	isMemoryProbe := errors.Is(err, ErrMemoryProbe)
	if cancelReason == CancelReasonResourceGuard && !isMemoryGuard {
		cancelReason = CancelReasonNone
		if isMemoryProbe {
			cancelReason = CancelReasonInternal
		}
	}
	if attempt == 0 && cancelReason == CancelReasonNone && !timedOut {
		attempt = 1
	}
	if strings.TrimSpace(engine) == "" {
		engine = report.Engine
	}
	if strings.TrimSpace(engine) == "" {
		engine = "unknown"
	}
	if strings.TrimSpace(taskID) == "" {
		taskID = NewTaskID()
	}
	// A probe's underlying error is not evidence of a parent deadline.
	isTimedOut := timedOut || cancelReason == CancelReasonTimeout || (!isMemoryProbe && errors.Is(err, context.DeadlineExceeded))
	if isTimedOut && cancelReason == CancelReasonNone {
		cancelReason = CancelReasonTimeout
	}
	if isMemoryGuard && cancelReason == CancelReasonNone {
		cancelReason = CancelReasonResourceGuard
	}
	rec := &ExportFailureRecord{
		Engine:        engine,
		TaskID:        taskID,
		Stage:         "unknown",
		ProcessKind:   "unknown",
		ErrorCode:     "unknown",
		ErrorSource:   "unknown",
		CancelReason:  cancelReason,
		UserCancelled: cancelReason == CancelReasonUser,
		TimedOut:      isTimedOut,
		StagedPDF:     stagedPDF,
		Published:     published,
		Cleanup:       cleanupStatus(err, report.CleanupIncomplete),
		Attempt:       attempt,
		GPUExits:      gpuExits,
	}
	var (
		be      *browserExitedError
		startup *browserStartupError
		te      *TypstError
		blocked *printContentError
	)
	switch {
	case errors.Is(err, ErrCleanup):
		rec.Stage = "cleanup"
		rec.ProcessKind = "job_object"
		rec.ErrorCode = "process_residual"
		rec.ErrorSource = "Supervisor.Cleanup"
	case fillPlatformFailureRecord(rec, err):
		// 平台专属错误（如 WebView2 进程失败、导航失败）已填充。
	case errors.As(err, &be):
		if be.startup {
			rec.Stage = "startup"
		} else {
			rec.Stage = "print"
		}
		rec.ProcessKind = "legacy_browser"
		if len(be.window.ExitCodes) > 0 {
			rec.ErrorCode = be.window.ExitCodes[0]
			rec.ErrorSource = "Legacy.BrowserOutput"
		} else if be.startup {
			rec.ErrorCode = "devtools_dial_failed"
			rec.ErrorSource = "Legacy.DevToolsDial"
		} else {
			rec.ErrorCode = "connection_lost"
			rec.ErrorSource = "Legacy.ConnectionLost"
		}
	case errors.As(err, &startup):
		rec.Stage = "startup"
		rec.ProcessKind = "browser"
		if strings.Contains(startup.Error(), "超时") || strings.Contains(strings.ToLower(startup.Error()), "websocket url timeout reached") {
			rec.ErrorCode = "startup_timeout"
			rec.TimedOut = true
			if rec.CancelReason == CancelReasonNone {
				rec.CancelReason = CancelReasonTimeout
			}
		} else {
			rec.ErrorCode = "startup_failed"
		}
		rec.ErrorSource = "BrowserStartup"
	case errors.As(err, &te):
		rec.ProcessKind = "typst"
		rec.ErrorCode = te.Category
		rec.ErrorSource = "Typst"
		switch te.Category {
		case "entry_rejected":
			rec.Stage = "entry"
		case "missing_input":
			rec.Stage = "preflight"
		case "compile_timeout":
			rec.Stage = "compile"
			rec.TimedOut = true
			if rec.CancelReason == CancelReasonNone {
				rec.CancelReason = CancelReasonTimeout
			}
		default:
			rec.Stage = "compile"
		}
	case errors.As(err, &blocked):
		rec.Stage = "content_gate"
		rec.ProcessKind = "renderer"
		rec.ErrorCode = blocked.diagnostic.Code
		rec.ErrorSource = "ContentGate"
	case rec.CancelReason == CancelReasonResourceGuard && isMemoryGuard:
		rec.Stage = "guard"
		rec.ProcessKind = "memory_guard"
		rec.ErrorCode = "memory_guard"
		rec.ErrorSource = "Supervisor.MemoryGuard"
	case isMemoryProbe && !rec.TimedOut && (rec.CancelReason == CancelReasonInternal || rec.CancelReason == CancelReasonNone):
		rec.Stage = "guard"
		rec.ProcessKind = "memory_status"
		rec.ErrorCode = "memory_probe_failed"
		rec.ErrorSource = "Supervisor.MemoryStatus"
	case errors.Is(err, ErrWorkerProtocol):
		rec.Stage = "protocol"
		rec.ProcessKind = "worker"
		rec.ErrorCode = "worker_protocol_error"
		rec.ErrorSource = "Supervisor.Protocol"
	case rec.TimedOut:
		rec.ErrorCode = "context_deadline_exceeded"
		rec.ErrorSource = "Context"
	case rec.CancelReason != CancelReasonNone:
		rec.ErrorCode = "context_canceled"
		rec.ErrorSource = "Context"
	}
	rec.UserCancelled = rec.CancelReason == CancelReasonUser
	return rec
}

func cleanupStatus(err error, cleanupIncomplete bool) string {
	if errors.Is(err, ErrCleanup) {
		return "process_residual"
	}
	if cleanupIncomplete {
		return "dir_warning"
	}
	return "ok"
}

// gpuExitWarnThreshold 是 GPU 进程退出“从信息升级为警告”的次数。
const gpuExitWarnThreshold = 3

// reportGPUExits 把“GPU 进程退出后由运行时自行恢复”记进报告，并返回这一条的级别和要写进日志的文案
// （没有退出时都返回空串）。能走到这里说明打印回调已经完成、成品通过了完印校验；但恢复不是无条件的成功，
// 重复退出必须让人看见，所以达到次数就升级为 warning。日志行与诊断同级别，调用方据返回的级别选 info 或 warn。
func reportGPUExits(r *ExportReport, n int) (severity, line string) {
	if r == nil || n <= 0 {
		return "", ""
	}
	severity, line = "info", fmt.Sprintf("WebView2 GPU 进程退出 %d 次，运行时已自动恢复，成品已通过完印校验", n)
	if n >= gpuExitWarnThreshold {
		severity = "warning"
		line = fmt.Sprintf("WebView2 GPU 进程重复退出 %d 次，本次已恢复并完成打印，请复核成品", n)
	}
	r.AddDiagnostic(ContentDiagnostic{Code: "webview2_gpu_exit_recovered", Severity: severity, Count: n, Summary: line})
	return severity, line
}

// engineFailureError 给已经识别出的引擎故障补上处置建议，同时保留原始错误链。
type engineFailureError struct {
	cause error
	fact  string // 已经确认的事实，例如“WebView2 渲染进程异常退出，已中止本次导出（阶段：navigate）”
}

func (e *engineFailureError) Error() string { return e.fact + "。" + engineFailureGuidance }
func (e *engineFailureError) Unwrap() error { return e.cause }
func (e *engineFailureError) engineFailureFact() string {
	return e.fact
}
