package app

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"literature-translation/internal/export"
	"literature-translation/internal/pipeline"
)

// TaskStatus 任务状态机：等待 → 解析中 → 翻译中 → 排版中 → 完成/失败。
type TaskStatus string

const (
	StatusPending     TaskStatus = "等待"
	StatusParsing     TaskStatus = "解析中"
	StatusTranslating TaskStatus = "翻译中"
	StatusRendering   TaskStatus = "排版中"
	StatusDone        TaskStatus = "完成"
	StatusFailed      TaskStatus = "失败"
)

// Task 队列中的一个翻译任务。
type Task struct {
	ID         string `json:"id"`
	Code       string `json:"code"`
	Kind       string `json:"kind"`                  // pdf | md | export（仅排版）
	Mode       string `json:"mode"`                  // 入队时的模式档位：auto | translate | export
	SourceLang string `json:"source_lang,omitempty"` // 源语言标签：en | zh | ja | ko | scan | ""
	// 等待重试时保留仅重导出的意图。正式复用前仍要校验完整归档。
	ResumeExport bool `json:"resume_export,omitempty"`
	// 仅重导出守卫未过时的降级原因，透出到任务卡片提示行；重试时清空
	ResumeNote string `json:"resume_note,omitempty"`
	// PauseRequested 区分主动暂停与失败。主动暂停后，任务回到等待并可复用已保存的进度。
	// 该标记不持久化。
	PauseRequested      bool `json:"-"`
	CheckpointUncertain bool `json:"checkpoint_uncertain,omitempty"`
	// 暂停发生时所处的阶段（仅排版阶段保留值）：仅重导出短路的重试判定
	// 依据，与卡片文案解耦。随队列持久化，重启后重试仍能正确短路。
	PauseStage string     `json:"pause_stage,omitempty"`
	SourcePath string     `json:"source_path"`
	Status     TaskStatus `json:"status"`
	Stage      string     `json:"stage"`
	Done       int        `json:"done"`
	Total      int        `json:"total"`
	Failed     int        `json:"failed"`
	DoneIdx    []int      `json:"done_idx"`        // 已完成段的 0 基编号（前端逐段着色）
	FailedIdx  []int      `json:"failed_idx"`      // 失败段的 0 基编号
	Sweeping   bool       `json:"sweeping"`        // 正处收尾补翻阶段
	Pages      int        `json:"pages,omitempty"` // 入队预检回填的总页数（仅 PDF）
	Parts      int        `json:"parts,omitempty"` // 入队预检估算的分片数量（仅超限 PDF）
	RefsKept   int        `json:"refs_kept"`
	OutPDF     string     `json:"out_pdf"`
	ZHMD       string     `json:"zh_md"`
	WorkDir    string     `json:"work_dir"`
	Err        string     `json:"err"`
	Attempt    int        `json:"attempt,omitempty"` // 重试轮次（每次重新排队递增），供前端区分同卡片新旧操作提示
	AddedAt    time.Time  `json:"added_at"`

	// 导出报告与「用 WebView2 重新导出」关联快照（不含 API Key/Token）。
	ExportEngine     string                           `json:"export_engine,omitempty"`
	ExportReport     *export.ExportReport             `json:"export_report,omitempty"`
	ExportOptions    *pipeline.EffectiveExportOptions `json:"export_options,omitempty"`
	CanRetryWebView2 bool                             `json:"can_retry_webview2,omitempty"`
	RetryWebView2Why string                           `json:"retry_webview2_why,omitempty"`
	RetriedToTaskID  string                           `json:"retried_to_task_id,omitempty"`
	RetryFromTaskID  string                           `json:"retry_from_task_id,omitempty"`
	RetryOverride    *pipeline.EffectiveExportOptions `json:"retry_override,omitempty"`
	RetryOnlyExport  bool                             `json:"retry_only_export,omitempty"`
	RetrySnapshot    *pipeline.RetrySnapshot          `json:"retry_snapshot,omitempty"`
}

var codeRe = regexp.MustCompile(`^[A-Za-z]+\d+`)

// TaskQueue 串行任务队列：一次处理一篇，处理函数由 App 注入。
// 手动开始模式：入队只排队不执行。Start 后按序跑完（跑完即回到待开始）；
// StartOne 只跑指定的一篇；Pause 后当前这篇跑完即停，等待中的任务不动。
type TaskQueue struct {
	mu        sync.Mutex
	persistMu sync.Mutex
	tasks     []*Task
	current   *Task
	runner    func(*Task) error
	notify    chan struct{}
	paused    bool
	soloID    string        // 非空 = 单跑模式：只跑这一个任务，跑完即回到待开始
	idSeq     atomic.Uint64 // 任务 ID 序列：防 UnixNano 同毫秒碰撞
	onIdle    func()        // 每篇跑完后的回调（App 用于推送队列状态变化）
	onPersist func([]Task)  // 队列状态节点回调（App 落盘 queue.json；锁外调用）
	// 当前任务的任务级取消函数（立即暂停用），由 runner 登记与清除；
	// 与 Shutdown 的全局 queueCancel 语义独立，互不影响。
	cancelCurrent context.CancelFunc
}

// NewTaskQueue 创建队列（调用 Worker 启动处理循环）。初始为待开始态。
func NewTaskQueue(runner func(*Task) error) *TaskQueue {
	return &TaskQueue{runner: runner, notify: make(chan struct{}, 8), paused: true}
}

// persist 状态节点落盘：把当前列表快照交给 App（锁外执行）。进度事件
// 不落盘——只在入队/重排/移除/清理/单篇跑完这些状态节点调用。
func (q *TaskQueue) persist() {
	if q.onPersist != nil {
		// 把取快照和提交保存放在同一个锁内，避免旧快照晚到覆盖新状态。
		q.persistMu.Lock()
		defer q.persistMu.Unlock()
		q.onPersist(q.List())
	}
}

// loadTasks 恢复任务列表。非终态回到等待，终态与重试意图保持不变。
func (q *TaskQueue) loadTasks(tasks []Task) {
	for i := range tasks {
		t := &tasks[i]
		if !t.isTranslation() {
			t.ResumeExport = false
		}
		if t.Status != StatusDone && t.Status != StatusFailed {
			t.Status = StatusPending
			t.Err = ""
			t.DoneIdx, t.FailedIdx, t.Sweeping = nil, nil, false
		}
		if t.Stage == "" {
			t.Stage = "待开始"
		}
	}
	q.setTasks(tasks)
}

// setTasks 整表替换（锁内改指针，锁外落盘）。
func (q *TaskQueue) setTasks(tasks []Task) {
	q.mu.Lock()
	pts := make([]*Task, len(tasks))
	for i := range tasks {
		pts[i] = &tasks[i]
	}
	q.tasks = pts
	q.mu.Unlock()
	q.persist()
}

// Start 开始/继续处理队列中的等待任务（一次性触发，跑到队列为空）。
func (q *TaskQueue) Start() {
	q.mu.Lock()
	q.paused = false
	q.soloID = ""
	q.mu.Unlock()
	q.wake()
}

func (q *TaskQueue) promotePendingLocked(id string) error {
	idx := -1
	for i, t := range q.tasks {
		if t.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 || q.tasks[idx].Status != StatusPending {
		return fmt.Errorf("任务不在等待状态")
	}
	t := q.tasks[idx]
	q.tasks = append(q.tasks[:idx], q.tasks[idx+1:]...)
	q.tasks = append([]*Task{t}, q.tasks...)
	q.paused = false
	q.soloID = id
	return nil
}

// StartOne 只开始指定的一篇：提到队首，跑完即回到待开始，其余等待任务不动。
func (q *TaskQueue) StartOne(id string) error {
	q.mu.Lock()
	if err := q.promotePendingLocked(id); err != nil {
		q.mu.Unlock()
		return err
	}
	q.mu.Unlock()
	q.persist()
	q.wake()
	return nil
}

// StartOneIfIdle 在队列空闲且处于暂停/待开始态时，于单锁内把指定任务提到队首并以单跑模式启动；
// 若当前已有任务在跑或队列处于自动推进态（!paused），不会篡改 soloID 或打断排队顺序（仅唤醒推进）。
func (q *TaskQueue) StartOneIfIdle(id string) (bool, error) {
	q.mu.Lock()
	if q.current != nil {
		q.mu.Unlock()
		return false, nil
	}
	if !q.paused {
		q.mu.Unlock()
		q.wake()
		return false, nil
	}
	if err := q.promotePendingLocked(id); err != nil {
		q.mu.Unlock()
		return false, err
	}
	q.mu.Unlock()
	q.persist()
	q.wake()
	return true, nil
}

// Pause 暂停：正在跑的这篇自然跑完，之后不再取新任务。
func (q *TaskQueue) Pause() {
	q.mu.Lock()
	q.paused = true
	q.mu.Unlock()
}

// setCancelCurrent 登记/清除当前任务的任务级取消函数（立即暂停用）。
func (q *TaskQueue) setCancelCurrent(cancel context.CancelFunc) {
	q.mu.Lock()
	q.cancelCurrent = cancel
	pauseRequested := q.current != nil && q.current.PauseRequested
	q.mu.Unlock()
	if cancel != nil && pauseRequested {
		cancel()
	}
}

// PauseNow 立即暂停：取消当前任务的翻译/排版上下文并暂停队列，之后不
// 再取新任务。重新开始时复用已保存的翻译进度；解析或排版阶段被
// 中断则对应步骤作废，重开重跑该步骤。无进行中任务时等价于 Pause。
func (q *TaskQueue) PauseNow() {
	q.mu.Lock()
	q.paused = true
	cancel := q.cancelCurrent
	if q.current != nil {
		q.current.PauseRequested = true
	}
	q.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// IsPaused 队列是否处于暂停/待开始状态。
func (q *TaskQueue) IsPaused() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.paused
}

// PendingCount 等待中的任务数。
func (q *TaskQueue) PendingCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, t := range q.tasks {
		if t.Status == StatusPending {
			n++
		}
	}
	return n
}

// Add 入队一个任务（同源路径去重）。mode 记录入队时的模式档位。
func (q *TaskQueue) Add(kind, path, mode string) (Task, error) {
	return q.AddWithLang(kind, path, mode, "")
}

// AddWithLang 入队一个带语言标签的任务（同源路径去重）。
// 对尚未启动且无运行痕迹的纯等待任务，允许以最新入队模式覆盖 Kind 与 Mode，并在字段变化时落盘。
func (q *TaskQueue) AddWithLang(kind, path, mode, sourceLang string) (Task, error) {
	q.mu.Lock()
	for _, t := range q.tasks {
		if !t.RetryOnlyExport && t.SourcePath == path && (t.Status == StatusPending || t == q.current) {
			changed := false
			if t.SourceLang == "" && sourceLang != "" {
				t.SourceLang = sourceLang
				changed = true
			}
			isFreshPending := t.Status == StatusPending && t != q.current &&
				t.WorkDir == "" && t.Done == 0 && t.Total == 0 && t.PauseStage == "" && !t.resumeExportRequested() &&
				(t.Stage == "" || t.Stage == "待开始" || t.Stage == "重新排队")
			if isFreshPending {
				if kind != "" && t.Kind != kind {
					t.Kind = kind
					changed = true
				}
				if mode != "" && t.Mode != mode {
					t.Mode = mode
					changed = true
				}
			}
			snapshot := *t
			q.mu.Unlock()
			if changed {
				q.persist()
			}
			return snapshot, nil
		}
	}
	code := codeRe.FindString(baseName(path))
	if code == "" {
		code = fmt.Sprintf("%d", time.Now().UnixNano()%100000)
	}
	t := &Task{
		ID:         fmt.Sprintf("T%d-%d", time.Now().UnixNano(), q.idSeq.Add(1)),
		Code:       code,
		Kind:       kind,
		Mode:       mode,
		SourceLang: sourceLang,
		SourcePath: path,
		Status:     StatusPending,
		Stage:      "待开始",
		AddedAt:    time.Now(),
	}
	q.tasks = append(q.tasks, t)
	snapshot := *t
	q.mu.Unlock()
	q.persist()
	q.wake()
	return snapshot, nil
}

// List 全部任务快照（值拷贝）。返回快照而非指针：前端绑定 goroutine
// 序列化 JSON 时不能与进度回调的并发写入共享同一块内存。
// 约定：Task 的切片字段（DoneIdx/FailedIdx）只整体替换、从不原地改，
// 因此结构体浅拷贝即安全。
func (q *TaskQueue) List() []Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Task, len(q.tasks))
	for i, t := range q.tasks {
		out[i] = *t
	}
	return out
}

// Running 是否有任务正在处理。
func (q *TaskQueue) Running() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.current != nil
}

// Mutate 在队列锁内对当前任务执行变更，返回变更后的值快照。
// 所有跨 goroutine 的 Task 字段写入（进度/阶段回调、runTask）都走这里，
// 队列锁由此同时保护任务本体，不再只保护切片与 current 指针。
func (q *TaskQueue) Mutate(fn func(*Task)) (Task, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.current == nil {
		return Task{}, false
	}
	fn(q.current)
	return *q.current, true
}

// MutateByID 按任务 ID 在队列锁内更新任意任务（用于入队预检等异步元数据回填）。
func (q *TaskQueue) MutateByID(id string, fn func(*Task)) (Task, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, t := range q.tasks {
		if t.ID == id {
			fn(t)
			return *t, true
		}
	}
	return Task{}, false
}

// ClearFinished 清掉已完成/失败的任务卡片。
func (q *TaskQueue) ClearFinished() []Task {
	q.mu.Lock()
	kept := q.tasks[:0]
	for _, t := range q.tasks {
		if t.Status != StatusDone && t.Status != StatusFailed {
			kept = append(kept, t)
		}
	}
	q.tasks = kept
	q.mu.Unlock()
	q.persist()
	q.wake()
	return q.List()
}

// Remove 从队列移除一个等待中的任务（进行中的不可取消）。
func (q *TaskQueue) Remove(id string) error {
	removed := false
	q.mu.Lock()
	for i, t := range q.tasks {
		if t.ID == id {
			if t == q.current {
				q.mu.Unlock()
				return fmt.Errorf("任务正在处理，暂不支持取消")
			}
			// 等待/完成/失败均可单独移除（仅进行中不可）
			q.tasks = append(q.tasks[:i], q.tasks[i+1:]...)
			removed = true
			break
		}
	}
	q.mu.Unlock()
	if removed {
		q.persist()
		return nil
	}
	return fmt.Errorf("任务 %s 不存在", id)
}

// Retry 把一个失败/完成任务重置为等待并重新处理。
func (q *TaskQueue) Retry(id string) (Task, error) {
	q.mu.Lock()
	var t *Task
	for _, cand := range q.tasks {
		if cand.ID == id {
			t = cand
			break
		}
	}
	if t == nil {
		q.mu.Unlock()
		return Task{}, fmt.Errorf("任务 %s 不存在", id)
	}
	if t == q.current {
		// 运行中的任务改回等待会被 runner 结束时的终态覆盖（看似无效的竞态），直接拒绝
		q.mu.Unlock()
		return Task{}, fmt.Errorf("任务正在处理，跑完后再重跑")
	}
	isDedicatedRetry := t.RetryOnlyExport
	if isDedicatedRetry && t.RetryOverride == nil {
		q.mu.Unlock()
		return Task{}, fmt.Errorf("专用重导任务缺少原有效导出选项快照，无法重新排队，不会重新触发解析和翻译")
	}
	if isDedicatedRetry && t.Status == StatusDone && t.RetrySnapshot == nil {
		q.mu.Unlock()
		return Task{}, fmt.Errorf("该 WebView2 重导任务已完成且快照已清理，如需再次导出请重新发起排版")
	}
	if isDedicatedRetry && t.RetrySnapshot == nil {
		q.mu.Unlock()
		return Task{}, fmt.Errorf("专用重导任务缺少输入快照，无法重新排队，不会重新触发解析和翻译")
	}
	if isDedicatedRetry {
		// 专用 WebView2 重导任务再次重试时，必须保留其锁定引擎、原有效选项、仅导出标记与点击时快照，
		// 严禁退回当前全局配置或重新触发解析/翻译。
		ovCopy := *t.RetryOverride
		ovCopy.Engine = export.EngineWebView2
		ovCopy.TypstFormulaFallback = false
		t.RetryOverride = &ovCopy
		t.RetryOnlyExport = true
		t.ResumeExport = t.isTranslation()
		t.ResumeNote = ""
		t.PauseStage = ""
		t.PauseRequested = false
		t.Status = StatusPending
		t.Stage = "重新排队（WebView2 重导）"
		t.Err = ""
		t.Done, t.Total, t.Failed = 0, 0, 0
		t.RefsKept = 0
		t.CheckpointUncertain = false
		t.OutPDF, t.ZHMD = "", ""
		t.DoneIdx, t.FailedIdx, t.Sweeping = nil, nil, false
		t.ExportEngine = export.EngineWebView2
		t.ExportReport = nil
		t.CanRetryWebView2 = false
		t.RetryWebView2Why = ""
		t.RetriedToTaskID = ""
		t.Attempt++
	} else {
		// 只为翻译任务保留重导出意图，实际复用时仍需核对归档和配置。
		t.ResumeExport = t.resumeExportRequested() ||
			(t.isTranslation() && strings.HasPrefix(t.Stage, string(StatusRendering)))
		t.ResumeNote = "" // 上次尝试的降级原因不再适用于新一轮尝试
		t.PauseStage = ""
		t.PauseRequested = false
		t.Status = StatusPending
		t.Stage = "重新排队"
		t.Err = ""
		t.Done, t.Total, t.Failed = 0, 0, 0
		t.RefsKept = 0
		t.CheckpointUncertain = false
		// 上次产物一并清空：重排队的卡片不该显示旧成品路径
		t.OutPDF, t.ZHMD, t.WorkDir = "", "", ""
		t.DoneIdx, t.FailedIdx, t.Sweeping = nil, nil, false
		t.ExportEngine = ""
		t.ExportReport = nil
		t.ExportOptions = nil
		t.CanRetryWebView2 = false
		t.RetryWebView2Why = ""
		t.RetriedToTaskID = ""
		t.RetryOverride = nil
		t.RetryOnlyExport = false
		t.RetrySnapshot = nil
		t.Attempt++
	}
	snapshot := *t
	q.mu.Unlock()
	q.persist()
	q.wake()
	return snapshot, nil
}

// AddWebView2Retry 为失败的自研任务派生一条全新 WebView2 重导任务：
// 保留原失败记录不变，锁内原子防止重复点击并发派生，且不受普通同源路径去重影响。
func (q *TaskQueue) AddWebView2Retry(srcID string, ov pipeline.EffectiveExportOptions, snap *pipeline.RetrySnapshot) (Task, error) {
	q.mu.Lock()
	var src *Task
	for _, cand := range q.tasks {
		if cand.ID == srcID {
			src = cand
			break
		}
	}
	if src == nil {
		q.mu.Unlock()
		return Task{}, fmt.Errorf("未找到原失败任务 %s", srcID)
	}
	if src == q.current || src.Status != StatusFailed {
		q.mu.Unlock()
		return Task{}, fmt.Errorf("原任务尚未结束失败，不能发起 WebView2 重新导出")
	}
	if !src.CanRetryWebView2 {
		why := src.RetryWebView2Why
		if why == "" {
			why = "当前任务不满足用 WebView2 重新导出的条件"
		}
		q.mu.Unlock()
		return Task{}, fmt.Errorf("%s", why)
	}
	if src.RetriedToTaskID != "" {
		for _, other := range q.tasks {
			if other.ID == src.RetriedToTaskID && (other.Status != StatusDone && other.Status != StatusFailed) {
				q.mu.Unlock()
				return Task{}, fmt.Errorf("已存在进行中或排队中的 WebView2 重导任务，请勿重复点击")
			}
		}
	}

	ovCopy := ov
	newTask := &Task{
		ID:              fmt.Sprintf("T%d-%d", time.Now().UnixNano(), q.idSeq.Add(1)),
		Code:            src.Code,
		Kind:            src.Kind,
		Mode:            src.Mode,
		SourceLang:      src.SourceLang,
		SourcePath:      src.SourcePath,
		WorkDir:         src.WorkDir,
		Status:          StatusPending,
		Stage:           "待开始（WebView2 重导）",
		AddedAt:         time.Now(),
		ExportEngine:    export.EngineWebView2,
		RetryFromTaskID: src.ID,
		RetryOverride:   &ovCopy,
		RetryOnlyExport: true,
		RetrySnapshot:   snap.Clone(),
		ResumeExport:    src.isTranslation(),
	}
	src.RetriedToTaskID = newTask.ID
	q.tasks = append(q.tasks, newTask)
	snapshot := *newTask
	q.mu.Unlock()
	q.persist()
	return snapshot, nil
}

func (t Task) isTranslation() bool {
	return t.Kind == "pdf" || t.Kind == "md"
}

func (t Task) resumeExportRequested() bool {
	return t.isTranslation() && (t.ResumeExport || t.PauseStage == string(StatusRendering))
}

func baseName(path string) string {
	i := len(path) - 1
	for i >= 0 && path[i] != '/' && path[i] != '\\' {
		i--
	}
	return path[i+1:]
}

func (q *TaskQueue) wake() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *TaskQueue) claimPending() *Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.paused || q.current != nil {
		return nil
	}
	for _, t := range q.tasks {
		if t.Status != StatusPending {
			continue
		}
		if q.soloID != "" && t.ID != q.soloID {
			continue // 单跑模式：其余任务跳过
		}
		q.current = t
		return t
	}
	return nil
}

// Worker 串行处理循环（ctx 取消时退出）。仅在未暂停时取任务；
// 每篇跑完后回调 onIdle（供 App 推送队列状态，刷新开始/暂停按钮）。
func (q *TaskQueue) Worker(ctx interface{ Done() <-chan struct{} }) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.notify:
			for {
				select {
				case <-ctx.Done():
					return
				default:
				}
				t := q.claimPending()
				if t == nil {
					break
				}
				if err := q.runner(t); err != nil {
					q.mu.Lock()
					t.Status = StatusFailed
					t.Err = err.Error()
					q.mu.Unlock()
				}
				q.mu.Lock()
				q.current = nil
				if q.soloID != "" && q.soloID == t.ID { // 单跑模式：跑完这一篇即回到待开始
					q.soloID = ""
					q.paused = true
				}
				q.mu.Unlock()
				q.persist()
				if q.onIdle != nil {
					q.onIdle()
				}
			}
			// 队列清空或被暂停：回到待开始态。复查 pending：收尾间隙
			// 用户点「开始」不应被这里的覆盖吞掉
			q.mu.Lock()
			hasPending := false
			for _, t := range q.tasks {
				if t.Status == StatusPending && (q.soloID == "" || t.ID == q.soloID) {
					hasPending = true
					break
				}
			}
			if !hasPending {
				q.paused = true
			}
			q.mu.Unlock()
		}
	}
}
