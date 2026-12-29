// Package app 是 Wails GUI 的绑定层：把 pipeline 核心能力暴露给前端，
// 并管理串行任务队列与事件推送。
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
	"literature-translation/internal/pdftext"
	"literature-translation/internal/pipeline"
	"literature-translation/internal/version"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App Wails 绑定结构体。
type App struct {
	ctx           context.Context
	queueCtx      context.Context
	queueCancel   context.CancelFunc
	workerDone    chan struct{}
	cfg           atomic.Pointer[config.Config]
	cfgMu         sync.Mutex
	configBlocked atomic.Bool
	frontendReady atomic.Bool
	closeAllowed  atomic.Bool
	pl            *pipeline.Pipeline
	queue         *TaskQueue
	logBuffer     []LogLine // 环形保留最近 500 条
	logMu         sync.Mutex
	// 任务队列落盘：状态节点回调注入队列，2 秒去抖写盘，退出强制刷盘
	qPersistMu   sync.Mutex
	qPending     []Task
	qFlushTimer  *time.Timer
	pdfInspectMu sync.Mutex // 串行化入队 PDF 预检，避免多文件并行触发冷启动 WASM 编译
	// 测试可在启动预检前注入；nil 时使用真实 PDFium 检查，运行中不修改。
	pdfInspector func(string) (int, string, error)
	// 测试可注入自定义路径定位/打开钩子；nil 时使用 Windows 原生 Shell 实现。
	openOps      *openTargetOps
	openInFlight atomic.Bool // 限制同时仅一个路径定位/打开操作在途，防止超时后堆积后台 Shell 调用
	// 测试可注入 WebView2 可用性检查；nil 时检查真实 WebView2 Runtime 版本。
	webview2AvailableFn func() bool
}

func (a *App) isWebView2Available() bool {
	if a.webview2AvailableFn != nil {
		return a.webview2AvailableFn()
	}
	_, err := export.WebView2Version()
	return err == nil
}

// LogLine 日志页的一条记录。
type LogLine struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
}

// NewApp 构造（Startup 前不依赖 ctx）。
func NewApp() *App { return &App{} }

// Startup Wails 启动钩子：加载配置、构建 pipeline、启动队列 worker。
// 先初始化唯一的回调模板，再启动 worker；每个任务分别取得配置和字体快照。
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx
	loaded, loadErr := config.Load()
	if loadErr != nil {
		loaded = config.Default()
		a.configBlocked.Store(true)
	}
	a.cfg.Store(loaded)
	a.logBuffer = []LogLine{}
	a.cleanupLegacyWebviewData()
	export.CleanupStaleJobs(func(s string) { a.pushLog("warn", s) })
	a.queue = NewTaskQueue(a.runTaskSafe)
	a.queue.onIdle = a.afterQueueChange
	a.queue.onPersist = a.persistQueueAsync
	a.restoreQueue()
	a.pl, _ = a.newPipeline()
	a.pushLog("info", "应用就绪")
	if loadErr != nil {
		a.pushLog("error", "配置读取失败，请在设置页恢复；原文件已保留")
	}
	a.startQueueWorker()
}

func (a *App) startQueueWorker() {
	ctx, cancelCause := context.WithCancelCause(a.ctx)
	done := make(chan struct{})
	a.queueCtx = ctx
	a.queueCancel = func() { cancelCause(export.ErrCancelShutdown) }
	a.workerDone = done
	go func() { defer close(done); a.queue.Worker(ctx) }()
}

// cleanupLegacyWebviewData 一次性清理早期版本遗留的 WebView2 默认数据目录
// （纯内核缓存，无用户数据）。仅在新目录生效时才清——防止把回退目标删掉；
// 目录被其他实例占用时删除失败静默跳过，下次启动再试。
func (a *App) cleanupLegacyWebviewData() {
	if config.WebviewDataDir() == "" {
		return
	}
	old := config.LegacyWebviewDataDir()
	if old == "" {
		return
	}
	if _, err := os.Stat(old); err != nil {
		return
	}
	if err := os.RemoveAll(old); err == nil {
		a.pushLog("info", "已清理旧版 WebView 缓存目录")
	}
}

// newPipeline 构造管道回调模板；每个任务会绑定各自的配置快照。
// 回调跑在 pipeline 的进度 goroutine 里，与 worker 并发——所有 Task
// 字段写入一律走 queue.Mutate（队列锁内），推送的是值快照。
func (a *App) newPipeline() (*pipeline.Pipeline, error) {
	return pipeline.New(nil, pipeline.Callbacks{
		Log: a.logEmit,
		CheckpointError: func(error) {
			a.setTask(func(t *Task) { t.CheckpointUncertain = true })
		},
		Progress: func(done, total, failed int, doneIdx, failedIdx []int, sweep bool) {
			a.setTask(func(t *Task) {
				t.Done, t.Total, t.Failed = done, total, failed
				t.DoneIdx, t.FailedIdx, t.Sweeping = doneIdx, failedIdx, sweep
				// 状态只前进：迟到的事件不能把「排版中」拉回「翻译中」
				if t.Status != StatusDone && t.Status != StatusFailed &&
					t.Status != StatusRendering {
					t.Status = StatusTranslating
				}
			})
		},
		ParseState: func(state string) {
			// MinerU 原始状态词翻译为可读中文，未知值原样透传；
			// 分片接续/探针的状态带「片 i/N 」「探针 i/N 」前缀
			// （pipeline 侧合成），拆出末段状态词翻译后重组
			name := translateParseState(state)
			a.setTask(func(t *Task) { t.Stage = "解析中（" + name + "）" })
		},
		Stage: func(stage string) {
			a.setTask(func(t *Task) {
				// Stage 始终同步（失败时前端按 Stage 定位失败步骤）；
				// Status 只认状态机枚举——「拼写校准」这类子步骤只改 Stage，
				// 不往 Status 里写非枚举值
				t.Stage = stage
				switch TaskStatus(stage) {
				case StatusParsing, StatusTranslating, StatusRendering:
					t.Status = TaskStatus(stage)
				}
			})
		},
	})
}

// Shutdown 停止队列并尝试保存任务。恢复时，未结束的任务回到等待状态。
func (a *App) Shutdown(ctx context.Context) {
	a.stopQueue()
	if err := a.flushQueueNow(); err != nil {
		a.pushLog("error", "退出时任务列表未保存："+err.Error())
	}
}

func (a *App) stopQueue() {
	if a.queue != nil {
		a.queue.Pause()
	}
	if a.queueCancel != nil {
		a.queueCancel()
	}
	if a.workerDone != nil {
		<-a.workerDone
	}
}

// ---------------------------------------------------------------- 任务队列落盘

// queuePath 任务列表落盘文件（与 config.json 同目录）。
func queuePath() string {
	p, err := config.Path()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "queue.json")
}

// persistQueueAsync 队列变更回调（TaskQueue 注入）：2 秒去抖写盘。
// 进度事件不触发落盘（只在 Add/Retry/Remove/清理/跑完等状态节点回调），
// 去抖只为兜住短时间内的连续状态节点。
func (a *App) persistQueueAsync(tasks []Task) {
	a.qPersistMu.Lock()
	defer a.qPersistMu.Unlock()
	a.qPending = tasks
	if a.qFlushTimer == nil {
		a.qFlushTimer = time.AfterFunc(2*time.Second, func() {
			if err := a.flushQueueNow(); err != nil {
				a.logEmit("error", "任务列表未保存；退出时会再次尝试："+err.Error())
			}
		})
	}
}

// flushQueueNow 保留失败的快照，直到下一次保存成功。
func (a *App) flushQueueNow() error {
	a.qPersistMu.Lock()
	defer a.qPersistMu.Unlock()
	if a.qFlushTimer != nil {
		a.qFlushTimer.Stop()
		a.qFlushTimer = nil
	}
	if a.qPending == nil {
		return nil
	}
	path := queuePath()
	if path == "" {
		return fmt.Errorf("无法确定任务列表保存位置")
	}
	if err := writeQueue(path, a.qPending); err != nil {
		return err
	}
	a.qPending = nil
	return nil
}

func writeQueue(path string, tasks []Task) error {
	data, err := json.MarshalIndent(tasks, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".queue-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}

// restoreQueue 启动时从 queue.json 恢复任务列表（重置语义在
// TaskQueue.loadTasks：非终态重置为等待，终态原样保留），
// 恢复后为缺少语言标签的旧任务补检。
func (a *App) restoreQueue() {
	path := queuePath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.pruneOrphanRetrySnapshots()
		}
		return
	}
	var tasks []Task
	if json.Unmarshal(data, &tasks) != nil {
		a.pushLog("warn", "任务队列文件损坏，已忽略（下次变更会重建）")
		return
	}
	defer a.pruneOrphanRetrySnapshots()
	if len(tasks) > 0 {
		a.pushLog("info", "已恢复上次任务列表")
	}
	a.queue.loadTasks(tasks)
	a.backfillRestoredTasks(tasks)
}

// backfillRestoredTasks 为旧版 queue.json 恢复的任务补全缺失的 SourceLang 标签（一次性迁移）。
// 只补检状态为「等待」的任务，跳过已完成/失败的历史任务以减少启动 IO；MD 补检结束后落盘一次。
func (a *App) backfillRestoredTasks(tasks []Task) {
	var jobs []Task
	mdUpdated := false
	for _, t := range tasks {
		if t.RetryOnlyExport || t.Status != StatusPending || t.SourceLang != "" || t.SourcePath == "" {
			continue
		}
		if t.Kind != "pdf" {
			if lang, _ := detectMDLang(t.SourcePath); lang != "" {
				if _, ok := a.queue.MutateByID(t.ID, func(x *Task) { x.SourceLang = lang }); ok {
					mdUpdated = true
				}
			}
			continue
		}
		jobs = append(jobs, t)
	}
	if mdUpdated {
		a.queue.persist()
	}
	a.inspectPDFTasksAsync(jobs, false, "恢复任务语言预检异常（不影响任务）")
}

// BeforeClose 在正常退出前通知前端提交尚未落盘的设置更改。
func (a *App) BeforeClose(ctx context.Context) bool {
	if !a.frontendReady.Load() || a.closeAllowed.Load() {
		return false
	}
	runtime.EventsEmit(ctx, "settings:before-close")
	return true
}

// ---------------------------------------------------------------- 事件

// emitTask 推送任务快照（值拷贝：前端拿到的 JSON 不与后续写入共享内存）。
func (a *App) emitTask(t Task) {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "task:update", t)
	}
}

// setTask 在队列锁内更新当前任务并推送快照。runTask 与 pipeline 回调
// 的所有 Task 字段写入统一走这里。
func (a *App) setTask(fn func(*Task)) {
	if t, ok := a.queue.Mutate(fn); ok {
		a.emitTask(t)
	}
}

// ---------------------------------------------------------------- 日志

// logEmit 记一条日志并立即推给前端。必须用 pushLog 的返回值而非回读
// logBuffer 索引：并发追加可能触发切片重建，索引读会拿到搬迁前的旧内存。
func (a *App) logEmit(level, msg string) {
	line := a.pushLog(level, msg)
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "log:line", line)
	}
}

func (a *App) pushLog(level, msg string) LogLine {
	line := LogLine{Time: time.Now().Format("15:04:05"), Level: level, Msg: msg}
	a.logMu.Lock()
	a.logBuffer = append(a.logBuffer, line)
	if len(a.logBuffer) > 500 {
		a.logBuffer = a.logBuffer[len(a.logBuffer)-500:]
	}
	a.logMu.Unlock()
	return line
}

// GetLogTail 返回最近日志（页面刷新时补齐）。
func (a *App) GetLogTail() []LogLine {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	out := make([]LogLine, len(a.logBuffer))
	copy(out, a.logBuffer)
	return out
}

// ClearLog 清空日志。
func (a *App) ClearLog() { a.logMu.Lock(); a.logBuffer = []LogLine{}; a.logMu.Unlock() }

// ---------------------------------------------------------------- 任务

// runTaskSafe runTask 的 panic 兜底：任何一处 panic 都记为该任务失败
// （调用栈进日志页），不再带崩整个 Wails 进程。
func (a *App) runTaskSafe(t *Task) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("内部错误: %v", r)
			stack := string(debug.Stack())
			if r := []rune(stack); len(r) > 2000 {
				stack = string(r[:2000]) + "…"
			}
			a.setTask(func(x *Task) {
				x.Status = StatusFailed
				x.Err = err.Error()
				x.PauseRequested = false
			})
			a.logEmit("error", t.Code+" 内部错误，调用栈：\n"+stack)
		}
	}()
	return a.runTask(t)
}

// runTask 队列 worker 的执行体：按任务类型调 pipeline 并维护状态机。
// 注意：t 的可变字段（Status/Stage/Done 等）只经 setTask 在队列锁内改；
// 本函数直接读的 t.Code/Kind/SourcePath 创建后不再变化，无竞争。
func (a *App) runTask(t *Task) error {
	if a.configBlocked.Load() {
		a.setTask(func(x *Task) { x.PauseRequested = false })
		return fmt.Errorf("请先恢复配置")
	}
	resumeExport := false
	a.setTask(func(x *Task) {
		resumeExport = x.resumeExportRequested()
		x.Status = StatusPending
		x.Err = ""
		x.CheckpointUncertain = false
		x.DoneIdx, x.FailedIdx, x.Sweeping = nil, nil, false
		x.ExportReport = nil
		x.ExportOptions = nil
		x.CanRetryWebView2 = false
		x.RetryWebView2Why = ""
		if !x.RetryOnlyExport {
			x.ExportEngine = ""
		}
		// 接续起步占位：暂停过的任务点「开始」后，首个阶段事件到达前
		// 不再显示上一轮的「已暂停」文案；新任务/重跑的占位不受影响
		if strings.Contains(x.Stage, "已暂停") {
			x.Stage = "接续中"
		}
	})

	// 立即暂停只取消当前任务并标记显式原因 ErrCancelUser；退出时由 queueCancel 标记 ErrCancelShutdown。
	taskCtx, cancelTaskCause := context.WithCancelCause(a.queueCtx)
	defer cancelTaskCause(export.ErrCancelInternal)
	a.queue.setCancelCurrent(func() { cancelTaskCause(export.ErrCancelUser) })
	defer a.queue.setCancelCurrent(nil)

	// 为该任务各阶段固定同一份不可变配置快照。
	pl := a.taskPipeline()
	pl.TaskID = t.ID
	isDedicatedRetry := t.RetryOnlyExport
	var dedicatedSnap *pipeline.RetrySnapshot
	if isDedicatedRetry {
		if t.RetryOverride == nil {
			return a.finishTaskError(t.Code, fmt.Errorf("重导任务缺少原有效导出选项快照，无法用 WebView2 重新导出，不会重新触发解析和翻译"))
		}
		ov := *t.RetryOverride
		ov.Engine = export.EngineWebView2 // 固定 WebView2，不转向 legacy
		ov.TypstFormulaFallback = false
		pl.Cfg = a.GetConfig()
		pl.Cfg.Export.OutputDir = ov.OutputDir
		if t.RetrySnapshot == nil {
			return a.finishTaskError(t.Code, fmt.Errorf("重导任务缺少点击时建立的输入快照，无法用 WebView2 重新导出，不会重新触发解析和翻译"))
		}
		dedicatedSnap = t.RetrySnapshot.Clone()
		pl.OverrideExport = &ov
	} else {
		if err := pl.PrepareTask(true); err != nil {
			return a.finishTaskError(t.Code, err)
		}
	}
	closed := false
	closePipeline := func() error {
		if closed {
			return nil
		}
		closed = true
		return pl.CloseErr()
	}
	defer func() { _ = closePipeline() }()

	taskCfg := pl.Cfg
	settingsErr := validateTaskSettings(t.Kind, taskCfg)
	if settingsErr != nil && !resumeExport && !isDedicatedRetry {
		return a.finishTaskError(t.Code, settingsErr)
	}

	// 归档方案：每篇文献在归档根下建独立档案夹（四类产物 + _process）
	plan, err := pipeline.NewArchivePlan(taskCfg.Export.OutputDir, t.SourcePath)
	if err != nil {
		return a.finishTaskError(t.Code, fmt.Errorf("建立归档失败: %w", err))
	}
	// 建档成功即记录归档目录，避免后续步骤失败时卡片误退回源文件目录。
	a.setTask(func(x *Task) {
		x.WorkDir = plan.Dir
	})

	var res *pipeline.Result
	attemptedExport := false
	if isDedicatedRetry {
		a.setTask(func(x *Task) {
			x.Status = StatusRendering
			x.Stage = string(StatusRendering)
		})
		res, err = pl.ExportRetrySnapshot(taskCtx, dedicatedSnap, t.SourcePath, plan)
		attemptedExport = true
	} else if resumeExport {
		var reason string
		res, attemptedExport, reason, err = pl.ResumeExport(taskCtx, plan)
		if !attemptedExport {
			// 只有归档可复用时才允许离线重导出；不能静默进入需要凭据的流程。
			if settingsErr != nil {
				return a.finishTaskError(t.Code, fmt.Errorf("无法仅重导出（%s）：%w", reason, settingsErr))
			}
			next := "翻译并导出"
			if t.Kind == "pdf" {
				next = "解析、校准、翻译并导出"
			}
			a.setTask(func(x *Task) {
				x.ResumeExport = false
				x.PauseStage = ""
				x.ResumeNote = "无法续用上次译文（" + reason + "），本次重新" + next
			})
		}
	}

	switch {
	case attemptedExport:
		// 导出已尝试，无论成功还是失败，都不回退至云端翻译。
	case t.Kind == "pdf":
		a.setTask(func(x *Task) {
			x.Status = StatusParsing
			x.Stage = "MinerU 精准解析"
		})
		res, err = pl.RunPDF(taskCtx, t.SourcePath, "", plan)
	case t.Kind == "md":
		a.setTask(func(x *Task) {
			x.Status = StatusTranslating
			x.Stage = "翻译中"
		})
		res, err = pl.TranslateMD(taskCtx, t.SourcePath, "", plan)
	case t.Kind == "export":
		a.setTask(func(x *Task) {
			x.Status = StatusRendering
			x.Stage = "排版中"
		})
		res, err = pl.ExportMDPlan(taskCtx, t.SourcePath, plan)
	default:
		a.setTask(func(x *Task) { x.PauseRequested = false })
		return fmt.Errorf("未知任务类型: %s", t.Kind)
	}

	closeErr := closePipeline()
	if closeErr != nil {
		pl.CleanupIncomplete = true
		if pl.LastExportReport != nil {
			cp := *pl.LastExportReport
			cp.CleanupIncomplete = true
			if cp.Failure != nil && (cp.Failure.Cleanup == "" || cp.Failure.Cleanup == "ok") {
				f := *cp.Failure
				f.Cleanup = "dir_warning"
				cp.Failure = &f
			}
			pl.LastExportReport = &cp
		}
		a.logEmit("warn", t.Code+" 清理任务临时字体目录失败: "+closeErr.Error())
	}

	// 将成功或失败时的导出报告与实际生效选项写入任务卡片。
	a.setTask(func(x *Task) {
		if pl.LastExportReport != nil {
			cp := *pl.LastExportReport
			x.ExportReport = &cp
			x.ExportEngine = cp.Engine
		}
		if pl.LastExportOptions != nil {
			cp := *pl.LastExportOptions
			x.ExportOptions = &cp
			if x.ExportEngine == "" {
				x.ExportEngine = cp.Engine
			}
		}
	})

	if err != nil {
		cleanupBad := pl.CleanupIncomplete || closeErr != nil || errors.Is(err, export.ErrCleanup)
		return a.finishTaskErrorWithRetryCheck(taskCtx, t, pl, cleanupBad, err)
	}

	a.setTask(func(x *Task) {
		x.Status = StatusDone
		x.Stage = "完成"
		x.OutPDF = res.OutPDF
		x.ZHMD = res.ZHMD
		x.WorkDir = res.WorkDir
		x.Done = res.Done
		x.Total = res.Total
		x.Failed = len(res.Failed)
		x.RefsKept = res.KeptReferences
		x.ResumeNote = "" // 降级提示只描述本次尝试，成功即清
		x.ResumeExport = false
		x.PauseRequested = false
		x.PauseStage = ""
		x.CanRetryWebView2 = false
		x.RetryWebView2Why = ""
		x.RetrySnapshot = nil
	})
	if dedicatedSnap != nil && dedicatedSnap.Dir != "" {
		a.removeRetrySnapshot(dedicatedSnap.Dir)
	}
	return nil
}

// finishTaskErrorWithRetryCheck 落定任务失败状态，并在最近一次导出使用 Typst 时评估是否允许人工用 WebView2 重导。
func (a *App) finishTaskErrorWithRetryCheck(taskCtx context.Context, t *Task, pl *pipeline.Pipeline, cleanupBad bool, err error) error {
	retErr := a.finishTaskError(t.Code, err)
	if retErr == nil {
		// 主动暂停，不是失败终态
		return nil
	}
	if pl == nil || pl.LastExportOptions == nil || pl.LastExportOptions.Engine != export.EngineTypst {
		return retErr
	}
	lastOpts := pl.LastExportOptions
	retryCtx := taskCtx
	if retryCtx != nil && retryCtx.Err() != nil && !errors.Is(err, context.Canceled) &&
		(pl.LastExportReport == nil || pl.LastExportReport.Failure == nil ||
			(pl.LastExportReport.Failure.CancelReason != export.CancelReasonUser &&
				pl.LastExportReport.Failure.CancelReason != export.CancelReasonShutdown)) {
		retryCtx = context.Background()
	}
	canRetry, why := export.CanRetryTypstWithWebView2(retryCtx, cleanupBad, err, func() error {
		return a.validateRetrySourceExists(t, pl.Cfg, lastOpts)
	}, a.isWebView2Available())
	a.setTask(func(x *Task) {
		x.CanRetryWebView2 = canRetry
		x.RetryWebView2Why = why
	})
	return retErr
}

func (a *App) validateRetrySourceExists(t *Task, cfg *config.Config, opts *pipeline.EffectiveExportOptions) error {
	if t == nil {
		return fmt.Errorf("缺少任务信息")
	}
	if t.Kind == "export" {
		st, err := os.Stat(t.SourcePath)
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("源 Markdown 文件不存在或不可读：%s", t.SourcePath)
		}
		return nil
	}
	checkCfg := cfg
	expectedHash := ""
	if opts != nil {
		checkCfg = cfg.Clone()
		checkCfg.Export.OutputDir = opts.OutputDir
		expectedHash = opts.SourceMDHash
	}
	if err := pipeline.CanResumeArchivedExportForRetry(checkCfg, t.SourcePath, expectedHash); err != nil {
		return fmt.Errorf("未找到完整可复用的已归档译文（%v），无法仅重导出", err)
	}
	return nil
}

func isCriticalTaskFailure(err error, rep *export.ExportReport) bool {
	if errors.Is(err, export.ErrCleanup) ||
		errors.Is(err, export.ErrMemoryGuard) ||
		errors.Is(err, export.ErrMemoryProbe) ||
		errors.Is(err, export.ErrWorkerProtocol) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if rep != nil && rep.Failure != nil {
		switch rep.Failure.CancelReason {
		case export.CancelReasonUser, export.CancelReasonShutdown:
		default:
			return true
		}
	}
	return false
}

// finishTaskError 区分主动中断与真正失败，以便退出后保持可接续状态。
func (a *App) finishTaskError(code string, err error) error {
	closing := a.queueCtx.Err() != nil && errors.Is(err, context.Canceled)
	paused, checkpointUncertain := false, false
	a.setTask(func(x *Task) {
		critical := isCriticalTaskFailure(err, x.ExportReport)
		// 仅由纯净取消驱动的暂停/退出可回到可接续态；进程残留、内存保护/探针或已锁定非取消引擎故障绝不洗白。
		shouldPause := !critical && ((x.PauseRequested && errors.Is(err, context.Canceled)) || closing)
		if !shouldPause {
			x.Status = StatusFailed
			x.Err = err.Error()
			x.PauseRequested = false
			return
		}
		paused, checkpointUncertain = true, x.CheckpointUncertain
		switch x.Status {
		case StatusTranslating:
			x.Stage = fmt.Sprintf("翻译已暂停（已完成 %d/%d 段）", x.Done, x.Total)
			x.PauseStage = ""
		case StatusParsing:
			x.Stage = "解析已暂停（重开将重新解析）"
			x.PauseStage = ""
		case StatusRendering:
			x.Stage = "导出已暂停（重开将重新导出）"
			x.PauseStage = string(StatusRendering)
		default:
			x.Stage = "已暂停"
		}
		x.Status = StatusPending
		x.Err = ""
		x.ResumeNote = ""
		x.PauseRequested = false
	})
	if paused {
		if checkpointUncertain {
			a.logEmit("warn", code+" 已暂停：部分断点未保存，接续时可能需要补翻")
		} else {
			a.logEmit("info", code+" 已暂停：点「开始」从可用断点接续")
		}
		return nil
	}
	a.logEmit("error", code+" 失败: "+err.Error())
	return err
}

// taskPipeline 为单次任务绑定独立的配置快照，而不改动可复用的回调集合。
func (a *App) taskPipeline() *pipeline.Pipeline {
	p := *a.pl
	p.Cfg = a.GetConfig()
	return &p
}

// translateParseState 解析状态词中文化。分片接续/探针的状态带「片 i/N 」
// 「探针 i/N 」前缀（pipeline 侧合成），拆出末段状态词翻译后重组；
// 单文件路径与未知词沿用原透传行为。
func translateParseState(state string) string {
	m := map[string]string{
		"pending": "排队中", "running": "解析中", "done": "已完成", "failed": "失败",
	}
	for _, prefix := range []string{"片 ", "探针 "} {
		rest, ok := strings.CutPrefix(state, prefix)
		if !ok {
			continue
		}
		if i := strings.LastIndex(rest, " "); i >= 0 {
			if name := m[rest[i+1:]]; name != "" {
				return prefix + rest[:i] + " " + name
			}
		}
		return state
	}
	if name := m[state]; name != "" {
		return name
	}
	return state
}

// MDFileInfo 描述 MD 入队前的语言预检结果（供前端在「翻译」模式弹出二次确认）。
type MDFileInfo struct {
	Path      string  `json:"path"`
	Name      string  `json:"name"`
	IsChinese bool    `json:"is_chinese"`
	CJKRatio  float64 `json:"cjk_ratio"`
}

// mdSampleLimit 读取 MD 样本的字节上限，与 pipeline.FileIsChinese 的 64KB 采样口径一致。
const mdSampleLimit = 64 * 1024

// detectTextLang 识别文本样本的主语言（zh / ja / ko / en，无有效字母时返回空串）。
// 中文标签使用 pipeline.IsChineseText；PDF 预检另要求文字层有足够信息。
func detectTextLang(text string) string {
	if pipeline.IsChineseText(text) {
		return "zh"
	}
	return detectNonChineseTextLang(text)
}

// 非中文标签按假名和谚文的数量与占比区分日文、韩文和其他文字。
func detectNonChineseTextLang(text string) string {
	han, kana, hangul, otherLetters := 0, 0, 0, 0
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			kana++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.IsLetter(r):
			otherLetters++
		}
	}
	total := han + kana + hangul + otherLetters
	if total == 0 {
		return ""
	}
	if kana >= 5 && float64(kana)/float64(han+kana+otherLetters) > 0.15 {
		return "ja"
	}
	if hangul >= 5 && float64(hangul)/float64(total) > 0.30 {
		return "ko"
	}
	return "en"
}

// readMDSample 读取 MD 文件头部最多 mdSampleLimit 字节的样本文本。
func readMDSample(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, mdSampleLimit))
	if err != nil {
		return "", false
	}
	return string(data), true
}

// detectMDLang 读取 MD 头部样本并返回主语言标签及是否为中文。
func detectMDLang(path string) (lang string, isZh bool) {
	text, ok := readMDSample(path)
	if !ok {
		return "", false
	}
	lang = detectTextLang(text)
	return lang, lang == "zh"
}

// InspectMDFiles 预检一组 MD 文件的语言倾向（返回顺序与输入一致）。
func (a *App) InspectMDFiles(paths []string) []MDFileInfo {
	out := make([]MDFileInfo, 0, len(paths))
	for _, p := range paths {
		var isZh bool
		var ratio float64
		if text, ok := readMDSample(p); ok {
			isZh = pipeline.IsChineseText(text)
			ratio = pipeline.CJKRatio(text)
		}
		out = append(out, MDFileInfo{
			Path:      p,
			Name:      filepath.Base(p),
			IsChinese: isZh,
			CJKRatio:  ratio,
		})
	}
	return out
}

// inspectAndUpdatePDFTask 在 pdfInspectMu 锁内串行抽取 PDF 页数与前部/中部抽样文本，
// 估算分片数并识别语言标签（无文本层时记为 "scan"），随后回写任务状态、推送前端并落盘。
func (a *App) inspectAndUpdatePDFTask(id, p string, logExtra bool) {
	a.pdfInspectMu.Lock()
	defer a.pdfInspectMu.Unlock()
	inspect := a.pdfInspector
	if inspect == nil {
		inspect = pdftext.InspectPDF
	}
	started := time.Now()
	pages, sampleText, perr := inspect(p)
	if perr != nil || pages <= 0 {
		// 预检失败不阻断入队，记录原因后留待实际解析阶段兜底处理。
		if perr == nil {
			perr = fmt.Errorf("文档页数无效：%d", pages)
		}
		a.logEmit("warn", fmt.Sprintf("%s：PDF 预检失败（耗时 %s，不影响入队）：%v",
			filepath.Base(p), time.Since(started).Round(time.Millisecond), perr))
		return
	}
	var size int64
	if st, serr := os.Stat(p); serr == nil {
		size = st.Size()
	}
	parts := pipeline.EstimateParts(pages, size)
	lang := "scan"
	if chinese, known := pipeline.PDFTextLanguage(sampleText); known {
		if chinese {
			lang = "zh"
		} else {
			lang = detectNonChineseTextLang(sampleText)
		}
	}
	if tk, ok := a.queue.MutateByID(id, func(x *Task) {
		x.Pages = pages
		x.Parts = parts
		x.SourceLang = lang
	}); ok {
		a.emitTask(tk)
		a.queue.persist()
	}
	if logExtra && parts > 1 {
		a.pushLog("info", fmt.Sprintf("%s：%d 页，超出单次解析上限，解析时将自动分为 %d 片接续",
			filepath.Base(p), pages, parts))
	}
	if logExtra && lang == "zh" {
		a.pushLog("info", fmt.Sprintf("%s：检测到中文 PDF 文本层，无需翻译", filepath.Base(p)))
	}
}

// inspectPDFTasksAsync 在后台单 goroutine 中串行预检多个 PDF（页数、分片计划与语言标签），
// 复用预热后的 WASM 实例以避免多文件并发触发重复编译，并通过 recover 兜底内部 panic。
func (a *App) inspectPDFTasksAsync(tasks []Task, logExtra bool, recoverPrefix string) {
	if len(tasks) == 0 {
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				a.pushLog("warn", fmt.Sprintf("%s：%v", recoverPrefix, r))
			}
		}()
		for _, t := range tasks {
			if a.ctx != nil && a.ctx.Err() != nil {
				return
			}
			a.inspectAndUpdatePDFTask(t.ID, t.SourcePath, logExtra)
		}
	}()
}

// QueueAddPDF 入队 PDF 全流程任务（可一次传多个）。
// 仅自动档收 PDF：翻译档跳过解析、导出档只出 PDF，均拒绝。
func (a *App) QueueAddPDF(paths []string, mode string) ([]Task, error) {
	if mode == "export" {
		return nil, fmt.Errorf("导出模式仅支持 MD 文件")
	}
	if mode == "translate" {
		return nil, fmt.Errorf("翻译模式跳过解析，仅收 MD；PDF 请用自动档")
	}
	mode = "auto"
	out := []Task{}
	var inspectJobs []Task
	for _, p := range paths {
		t, err := a.queue.Add("pdf", p, mode)
		if err != nil {
			a.afterQueueChange()
			a.inspectPDFTasksAsync(inspectJobs, true, "入队预览异常（不影响任务）")
			return out, err
		}
		out = append(out, t)
		// 同源 PDF 去重返回已预检任务时不再重复打开 WASM 解析与刷日志
		if t.Pages == 0 || t.SourceLang == "" {
			inspectJobs = append(inspectJobs, t)
		}
	}
	a.afterQueueChange()
	a.inspectPDFTasksAsync(inspectJobs, true, "入队预览异常（不影响任务）")
	return out, nil
}

// QueueAddMD 入队 MD 任务，按模式与语言路由：
// 翻译档 = 英文 MD（中文未确认前拒收，force_translate 强制入队翻译）；
// 导出档 = MD 转 PDF 专线；自动档 = 中文导出 / 英文翻译。
func (a *App) QueueAddMD(paths []string, mode string) ([]Task, error) {
	out := []Task{}
	for _, p := range paths {
		lang, isZh := detectMDLang(p)
		kind := "md"
		taskMode := mode
		switch mode {
		case "export":
			kind = "export"
		case "force_translate":
			kind = "md"
			taskMode = "translate"
		case "translate":
			if isZh {
				a.afterQueueChange() // 此前文件可能已入队，先广播再报错，避免前端列表隐身
				return out, fmt.Errorf("翻译模式仅收英文 MD；中文 MD（%s）请用导出", filepath.Base(p))
			}
		default: // auto：中文 → 仅导出
			taskMode = "auto"
			if isZh {
				kind = "export"
			}
		}
		t, err := a.queue.AddWithLang(kind, p, taskMode, lang)
		if err != nil {
			return out, err
		}
		out = append(out, t)
	}
	a.afterQueueChange()
	return out, nil
}

// QueueList 当前任务列表。
func (a *App) QueueList() []Task { return a.queue.List() }

// Version 应用版本号（侧栏状态显示；唯一定义在 internal/version）。
func (a *App) Version() string { return version.Version }

// QueueState 队列运行状态（前端开始/暂停按钮的依据）。
func (a *App) QueueState() map[string]any {
	return map[string]any{
		"running": a.queue.Running(),
		"paused":  a.queue.IsPaused(),
		"pending": a.queue.PendingCount(),
	}
}

// QueueStart 开始处理队列中的等待任务（跑完自动回到待开始）。
func (a *App) QueueStart() error {
	if a.configBlocked.Load() {
		return fmt.Errorf("请先恢复配置")
	}
	cfg, err := a.latestConfig()
	if err != nil {
		return err
	}
	for _, t := range a.queue.List() {
		if t.Status == StatusPending {
			if err := validateQueuedTask(t, cfg); err != nil {
				return err
			}
		}
	}
	a.queue.Start()
	a.afterQueueChange()
	a.logEmit("info", "队列已开始")
	return nil
}

// QueuePause 暂停队列：正在跑的这篇完整跑完，之后不再开始下一篇。
func (a *App) QueuePause() {
	a.queue.Pause()
	a.afterQueueChange()
	a.logEmit("info", "队列已暂停：当前任务完成后停止")
}

// QueuePauseNow 中断当前任务并暂停队列。重新开始后复用已保存的进度。
func (a *App) QueuePauseNow() {
	a.queue.PauseNow()
	a.afterQueueChange()
	a.logEmit("info", "已请求立即暂停，等待当前任务停止")
}

// QueueStartOne 只开始一个等待中的任务（提到队首，跑完即停，其余任务不动）。
func (a *App) QueueStartOne(id string) error {
	if a.configBlocked.Load() {
		return fmt.Errorf("请先恢复配置")
	}
	cfg, err := a.latestConfig()
	if err != nil {
		return err
	}
	for _, t := range a.queue.List() {
		if t.ID == id {
			if err := validateQueuedTask(t, cfg); err != nil {
				return err
			}
		}
	}
	if err := a.queue.StartOne(id); err != nil {
		return err
	}
	a.afterQueueChange()
	a.logEmit("info", "已开始单个任务：跑完这一篇即暂停")
	return nil
}

// QueueRetry 重试一个任务。
func (a *App) QueueRetry(id string) (Task, error) {
	t, err := a.queue.Retry(id)
	if err == nil {
		a.afterQueueChange()
	}
	return t, err
}

// QueueRetryWithWebView2 为失败的自研（Typst）任务派生一条全新 WebView2 重导任务：
//  1. 原任务已退出且允许人工重导，原子防重复点击，保留原失败记录；
//  2. 复制失败任务当时的有效选项（字体、回退栈、目录、配色、单栏、归档目录），仅把引擎固定覆盖为 webview2，不写回任何配置；
//  3. 点击瞬间在配置锁内核对原导入字体身份并复制私有字体副本（缺失或同编号替换均明确失败）；
//  4. 点击瞬间核对并复制输入源（或已归档译文）及关联本地图片快照，排队等待期间不受外部改动影响；
//  5. 走既有安全发布逻辑，不覆盖/破坏既有成品；
//  6. WebView2 不可用时明确失败，不回退 legacy；已翻译任务仅重导译文快照，绝不重触发翻译。
func (a *App) QueueRetryWithWebView2(id string) (Task, error) {
	if a.configBlocked.Load() {
		return Task{}, fmt.Errorf("请先恢复配置，再发起重导")
	}
	if !a.isWebView2Available() {
		return Task{}, fmt.Errorf("当前系统缺少可用的 WebView2 Runtime，无法用 WebView2 重新导出")
	}
	tasks := a.queue.List()
	var src *Task
	for _, item := range tasks {
		if item.ID == id {
			cp := item
			src = &cp
			break
		}
	}
	if src == nil {
		return Task{}, fmt.Errorf("未找到失败任务 %s", id)
	}
	if src.Status != StatusFailed || !src.CanRetryWebView2 || src.ExportOptions == nil || src.ExportOptions.Engine != export.EngineTypst {
		why := src.RetryWebView2Why
		if why == "" {
			why = "该任务当前不满足用 WebView2 重新导出的条件"
		}
		return Task{}, fmt.Errorf("%s", why)
	}
	if src.RetriedToTaskID != "" {
		for _, other := range tasks {
			if other.ID == src.RetriedToTaskID && other.Status != StatusDone && other.Status != StatusFailed {
				return Task{}, fmt.Errorf("已存在进行中或排队中的 WebView2 重导任务，请勿重复点击")
			}
		}
	}
	if _, err := a.latestConfig(); err != nil {
		return Task{}, err
	}

	ov := *src.ExportOptions
	ov.Engine = export.EngineWebView2
	ov.TypstFormulaFallback = false

	snapRoot := retrySnapshotsRoot()
	if snapRoot == "" {
		return Task{}, fmt.Errorf("无法确定重导快照保存目录")
	}
	if err := os.MkdirAll(snapRoot, 0o755); err != nil {
		return Task{}, fmt.Errorf("创建重导快照根目录失败：%w", err)
	}
	snapDir, err := os.MkdirTemp(snapRoot, "retry-*")
	if err != nil {
		return Task{}, fmt.Errorf("分配重导快照目录失败：%w", err)
	}
	snap, err := pipeline.CreateRetrySnapshot(
		context.Background(),
		snapDir,
		src.Kind,
		src.SourcePath,
		ov.OutputDir,
		ov.SourceMDHash,
		ov.UserFont,
		ov.UserFontFile,
	)
	if err != nil {
		a.removeRetrySnapshot(snapDir)
		return Task{}, err
	}

	created, err := a.queue.AddWebView2Retry(id, ov, snap)
	if err != nil {
		a.removeRetrySnapshot(snapDir)
		return Task{}, err
	}
	_, _ = a.queue.StartOneIfIdle(created.ID)
	a.afterQueueChange()
	a.logEmit("info", fmt.Sprintf("%s 已新建 WebView2 重导任务（已固定输入与字体快照，不改动当前配置）", created.Code))
	return created, nil
}

func retrySnapshotsRoot() string {
	p, err := config.Path()
	if err != nil || p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "retry-snapshots")
}

// removeRetrySnapshot 仅允许删除位于本应用 retry-snapshots 根目录下的直接子目录，避免误删外部路径。
func (a *App) removeRetrySnapshot(dir string) {
	root := retrySnapshotsRoot()
	if root == "" || dir == "" {
		return
	}
	absRoot, err1 := filepath.Abs(root)
	absDir, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return
	}
	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsRune(rel, filepath.Separator) {
		return
	}
	_ = os.RemoveAll(absDir)
}

// pruneOrphanRetrySnapshots 启动恢复队列后清理不再被任何任务引用的孤儿重导快照目录。
func (a *App) pruneOrphanRetrySnapshots() {
	root := retrySnapshotsRoot()
	if root == "" {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	if a.queue != nil {
		for _, t := range a.queue.List() {
			if t.RetrySnapshot != nil && t.RetrySnapshot.Dir != "" {
				if abs, aerr := filepath.Abs(t.RetrySnapshot.Dir); aerr == nil {
					keep[strings.ToLower(abs)] = true
				}
			}
		}
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cand := filepath.Join(root, entry.Name())
		abs, aerr := filepath.Abs(cand)
		if aerr != nil {
			continue
		}
		if !keep[strings.ToLower(abs)] {
			a.removeRetrySnapshot(abs)
		}
	}
}

// QueueRemove 取消一个等待中的任务。
func (a *App) QueueRemove(id string) error {
	var snapDir string
	for _, t := range a.queue.List() {
		if t.ID == id && t.RetrySnapshot != nil {
			snapDir = t.RetrySnapshot.Dir
			break
		}
	}
	err := a.queue.Remove(id)
	if err == nil {
		if snapDir != "" {
			a.removeRetrySnapshot(snapDir)
		}
		a.afterQueueChange()
	}
	return err
}

// QueueClearFinished 清掉已完成/失败的任务卡片，并回收对应任务的私有重导快照。
func (a *App) QueueClearFinished() []Task {
	before := a.queue.List()
	tasks := a.queue.ClearFinished()
	keptIDs := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		keptIDs[t.ID] = true
	}
	for _, t := range before {
		if !keptIDs[t.ID] && t.RetrySnapshot != nil && t.RetrySnapshot.Dir != "" {
			a.removeRetrySnapshot(t.RetrySnapshot.Dir)
		}
	}
	a.afterQueueChange()
	return tasks
}

func (a *App) afterQueueChange() {
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "queue:change", a.queue.List())
	}
}

// ---------------------------------------------------------------- 配置

// GetConfig 返回当前配置（前端表单初值）。
func (a *App) GetConfig() *config.Config { return a.cfg.Load().Clone() }

// IronRules 「物理」预设的出厂规则文本（恢复默认的还原源之一，与引擎
// 内置规则一致）。
func (a *App) IronRules() string { return pipeline.IronRules }

// GeneralRules 「通用学术」预设的出厂规则文本：自定义预设「恢复本条默认」
// 的还原源，也是新建预设的初始文案。
func (a *App) GeneralRules() string { return config.GeneralRules }

// StockRulePresets 返回全部 9 套出厂学科规则预设（供前端重置整套与按学科恢复单条默认共用）。
func (a *App) StockRulePresets() []config.RulePreset { return config.StockRulePresets() }

// PickFiles 打开原生多选文件对话框（PDF / MD）。取消或未选返回空切片。
func (a *App) PickFiles() ([]string, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择文献（PDF / MD）",
		Filters: []runtime.FileFilter{
			{DisplayName: "文献 (*.pdf;*.md)", Pattern: "*.pdf;*.md"},
		},
	})
	if err != nil {
		return nil, err
	}
	return paths, nil
}

// ---------------------------------------------------------------- 字体

// FontList 已导入字体列表。绑定层不变式：永不返回 nil——nil 会被序列化
// 成 null，前端对返回值直接 .map 会崩。
func (a *App) FontList() []config.UserFont {
	list := a.GetConfig().UserFonts
	if list == nil {
		return []config.UserFont{}
	}
	return list
}

// FontAdd 导入字体文件（三连检）。
func (a *App) FontAdd(path string) (config.UserFont, error) {
	uf := config.UserFont{}
	imported := false
	_, err := a.updateConfigWithRollback(func(c *config.Config) error {
		info, err := fonts.Validate(path)
		if err != nil {
			return err
		}
		names := []string{}
		for _, u := range c.UserFonts {
			names = append(names, u.InternalName)
		}
		internal := fonts.InternalName(fonts.NextNumber(names))
		info, err = fonts.Import(path, internal)
		if err != nil {
			return err
		}
		uf = config.UserFont{InternalName: internal, DisplayName: info.DisplayName, FileName: info.FileName}
		imported = true
		c.UserFonts = append(c.UserFonts, uf)
		return nil
	}, func() {
		if imported {
			_ = fonts.Remove(uf.FileName)
		}
	})
	return uf, err
}

// SetFontPreset 兼容旧接口，默认修改 WebView2/浏览器槽位。
func (a *App) SetFontPreset(preset, userFont string) error {
	_, err := a.SetFontPresetForEngine("webview2", preset, userFont, "")
	return err
}

// SetFontPresetForEngine 按目标引擎切换正文字体预设并落盘；在同一配置事务内核对导入字体物理文件身份。
func (a *App) SetFontPresetForEngine(engine, preset, userFont, expectedFile string) (*config.Config, error) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.configBlocked.Load() {
		return nil, fmt.Errorf("请先恢复配置，再保存字体设置")
	}
	if err := fonts.SetPresetForEngine(engine, preset, userFont, expectedFile); err != nil {
		return nil, err
	}
	var latest *config.Config
	if err := config.WithSnapshot(func(c *config.Config) error {
		latest = c.Clone()
		a.cfg.Store(latest)
		return nil
	}); err != nil {
		return nil, err
	}
	return latest.Clone(), nil
}

// CheckTypstStatus 返回设置页选择自研（Typst）时的引擎与主字体状态说明。
func (a *App) CheckTypstStatus() map[string]any {
	cfg := a.GetConfig()
	sel := cfg.FontFor(export.EngineTypst)
	uDir, _ := fonts.Dir()
	customFile := ""
	if sel.UserFontInfo != nil {
		customFile = sel.UserFontInfo.FileName
	}
	err := export.CheckTypstAvailable(context.Background(), sel.Preset, customFile, uDir)
	if err == nil {
		return map[string]any{"ok": true, "message": ""}
	}
	var te *export.TypstError
	cat := "engine_unavailable"
	if errors.As(err, &te) {
		cat = te.Category
	}
	return map[string]any{"ok": false, "category": cat, "message": err.Error()}
}

// FetchModelsWithConfig 从上游 OpenAI 兼容接口拉取模型列表（GET {base_url}/models）。
func (a *App) FetchModelsWithConfig(baseURL, apiKey string) ([]string, error) {
	cfg := config.Default()
	cfg.LLM.BaseURL = baseURL
	cfg.LLM.APIKey = apiKey
	cfg.Normalize()
	base := cfg.LLM.BaseURL
	if base == "" || cfg.LLM.APIKey == "" {
		return nil, fmt.Errorf("请先填写模型 API 地址与 API Key")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("模型 API 地址格式无效")
	}
	req.Header.Set("Authorization", "Bearer "+cfg.LLM.APIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求上游失败，请检查地址、网络或证书")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型列表接口返回 HTTP %d，请检查地址、凭据或服务状态", resp.StatusCode)
	}
	// 兼容两种形态：{"data":[{"id":...}]} 与 顶层数组 [{"id":...}] / ["name"]
	var wrap struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	var ids []string
	if err := json.Unmarshal(body, &wrap); err == nil && len(wrap.Data) > 0 {
		for _, m := range wrap.Data {
			if m.ID != "" {
				ids = append(ids, m.ID)
			}
		}
	} else {
		var arr []json.RawMessage
		if err := json.Unmarshal(body, &arr); err == nil {
			for _, raw := range arr {
				var m struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(raw, &m) == nil && m.ID != "" {
					ids = append(ids, m.ID)
					continue
				}
				var name string
				if json.Unmarshal(raw, &name) == nil && name != "" {
					ids = append(ids, name)
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("上游未返回任何模型")
	}
	sort.Strings(ids)
	return ids, nil
}

const releaseAPIURL = "https://api.github.com/repos/Pet-Max/Literature-Translation/releases/latest"

// UpdateInfo 检查更新的结果。
type UpdateInfo struct {
	HasUpdate bool   `json:"has_update"`
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	URL       string `json:"url"`
}

// CheckUpdate 查询 GitHub 最新 Release 并与当前版本比较。手动触发：
// 不后台轮询、无鉴权、无遥测；不做应用内自动更新，更新走 Release 页手动下载。
func (a *App) CheckUpdate() (*UpdateInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseAPIURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 GitHub（检查网络后重试）: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil || rel.TagName == "" {
		return nil, fmt.Errorf("响应解析失败")
	}
	info := &UpdateInfo{
		Current: version.Display(),
		Latest:  strings.TrimSpace(rel.TagName),
		URL:     rel.HTMLURL,
	}
	info.HasUpdate = compareSemver(info.Latest, version.Version) > 0
	return info, nil
}

// compareSemver 比较 vX.Y.Z 形式版本号：>0 表示 a 更新，0 相等，<0 更旧。
func compareSemver(a, b string) int {
	num := func(v string) (n [3]int) {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		v = strings.SplitN(strings.SplitN(v, "+", 2)[0], "-", 2)[0]
		for i, p := range strings.SplitN(v, ".", 3) {
			n[i], _ = strconv.Atoi(strings.TrimSpace(p))
		}
		return
	}
	an, bn := num(a), num(b)
	for i := 0; i < 3; i++ {
		if an[i] != bn[i] {
			if an[i] > bn[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

// parseConnTestCode 解析 conn-test 响应的 code 字段（标量数字或数组均可）。
// 返回 (无效, 有效) 两个判定：含 401/403 → 无效；含 200/0 → 有效；
// code 为 null/缺失 → 不确认有效；解析失败 → 双 false（调用方报「无法识别」）。
func parseConnTestCode(raw json.RawMessage) (bad, ok bool) {
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return false, false
	}
	var codes []json.RawMessage
	if t[0] == '[' {
		if json.Unmarshal(raw, &codes) != nil {
			return false, false
		}
	} else {
		codes = []json.RawMessage{raw}
	}
	unknown := false
	for _, rawCode := range codes {
		var n float64
		if string(rawCode) == "null" || json.Unmarshal(rawCode, &n) != nil {
			unknown = true
			continue
		}
		switch n {
		case 401, 403:
			bad = true
		case 200, 0:
			ok = true
		default:
			unknown = true
		}
	}
	return bad, ok && !unknown
}

// PickFontFile 打开单选字体文件对话框（ttf / otf）。取消返回空串。
func (a *App) PickFontFile() (string, error) {
	return runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "导入字体（ttf / otf）",
		Filters: []runtime.FileFilter{{DisplayName: "字体文件 (*.ttf;*.otf)", Pattern: "*.ttf;*.otf"}},
	})
}

// PickDirectory 打开原生文件夹选择对话框（用于设置归档根目录）。取消返回空串。
func (a *App) PickDirectory() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择归档目录",
	})
}

// FontRemove 兼容旧接口：无身份断言移除已导入字体。
func (a *App) FontRemove(internalName string) (*config.Config, error) {
	return a.FontRemoveChecked(internalName, "")
}

// FontRemoveChecked 在同一配置写入事务内核对物理文件名身份后移除导入字体，并同时复位引用它的两个槽位。
func (a *App) FontRemoveChecked(internalName, expectedFile string) (*config.Config, error) {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	if a.configBlocked.Load() {
		return nil, fmt.Errorf("请先恢复配置，再删除字体")
	}
	unregErr := fonts.UnregisterChecked(internalName, expectedFile)
	var latest *config.Config
	if err := config.WithSnapshot(func(c *config.Config) error {
		latest = c.Clone()
		a.cfg.Store(latest)
		return nil
	}); err != nil {
		if unregErr != nil {
			return nil, unregErr
		}
		return nil, err
	}
	if unregErr != nil {
		// 仅当配置解绑确实已成功且只有物理文件清理失败（如文件占用）时记告警返回；
		// 找不到字体或身份不匹配错误必须如实返回。
		if strings.Contains(unregErr.Error(), "已解绑字体，但清理文件失败") && latest.FindUserFont(internalName) == nil {
			a.logEmit("warn", unregErr.Error())
			return latest.Clone(), nil
		}
		return nil, unregErr
	}
	return latest.Clone(), nil
}

// ---------------------------------------------------------------- 其他
