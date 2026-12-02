package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"literature-translation/internal/config"
)

func writeTemp(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// newTestApp 创建默认配置与空执行器的测试 App 实例。
func newTestApp() *App {
	a := &App{}
	a.cfg.Store(config.Default())
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	return a
}

func waitForPDFInspection(t *testing.T, a *App, ready func([]Task) bool) []Task {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		list := a.QueueList()
		if ready(list) {
			return list
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for async PDF inspection: tasks=%+v logs=%+v", a.QueueList(), a.GetLogTail())
		case <-tick.C:
		}
	}
}

// TestQueueAddRouting 验证三档模式 × 文件语言的路由表。
func TestQueueAddRouting(t *testing.T) {
	dir := t.TempDir()
	enMD := writeTemp(t, dir, "en.md", "Power spectral density constrains the heat current.")
	zhMD := writeTemp(t, dir, "zh.md", "功率谱密度对热流的约束。")
	pdf := writeTemp(t, dir, "any.pdf", "%PDF-1.4 fake")

	newApp := newTestApp

	t.Run("auto_en_md_to_translate", func(t *testing.T) {
		a := newApp()
		ts, err := a.QueueAddMD([]string{enMD}, "auto")
		if err != nil || len(ts) != 1 || ts[0].Kind != "md" || ts[0].Mode != "auto" || ts[0].SourceLang != "en" {
			t.Fatalf("want kind=md auto source_lang=en, got %+v err=%v", ts, err)
		}
	})
	t.Run("auto_zh_md_to_export", func(t *testing.T) {
		a := newApp()
		ts, err := a.QueueAddMD([]string{zhMD}, "auto")
		if err != nil || len(ts) != 1 || ts[0].Kind != "export" || ts[0].SourceLang != "zh" {
			t.Fatalf("want kind=export source_lang=zh, got %+v err=%v", ts, err)
		}
	})
	t.Run("translate_zh_md_rejected", func(t *testing.T) {
		a := newApp()
		if _, err := a.QueueAddMD([]string{zhMD}, "translate"); err == nil {
			t.Fatal("翻译档 + 中文 MD 应返回错误")
		}
	})
	t.Run("force_translate_zh_md_allowed", func(t *testing.T) {
		a := newApp()
		ts, err := a.QueueAddMD([]string{zhMD}, "force_translate")
		if err != nil || len(ts) != 1 || ts[0].Kind != "md" || ts[0].Mode != "translate" || ts[0].SourceLang != "zh" {
			t.Fatalf("want kind=md mode=translate source_lang=zh, got %+v err=%v", ts, err)
		}
	})
	t.Run("inspect_md_files", func(t *testing.T) {
		a := newApp()
		infos := a.InspectMDFiles([]string{enMD, zhMD})
		if len(infos) != 2 || infos[0].IsChinese || !infos[1].IsChinese || infos[1].CJKRatio <= 0.30 {
			t.Fatalf("unexpected InspectMDFiles output: %+v", infos)
		}
	})
	t.Run("export_en_md_forced_export", func(t *testing.T) {
		a := newApp()
		ts, err := a.QueueAddMD([]string{enMD}, "export")
		if err != nil || len(ts) != 1 || ts[0].Kind != "export" || ts[0].SourceLang != "en" {
			t.Fatalf("want kind=export (forced) source_lang=en, got %+v err=%v", ts, err)
		}
	})
	t.Run("export_pdf_rejected", func(t *testing.T) {
		a := newApp()
		if _, err := a.QueueAddPDF([]string{pdf}, "export"); err == nil {
			t.Fatal("导出档 + PDF 应返回错误")
		}
	})
	t.Run("translate_pdf_rejected", func(t *testing.T) {
		a := newApp()
		if _, err := a.QueueAddPDF([]string{pdf}, "translate"); err == nil {
			t.Fatal("翻译档 + PDF 应返回错误（跳过解析，仅收 MD）")
		}
	})
	t.Run("pdf_async_lang_inspection", func(t *testing.T) {
		a := newApp()
		enPDF := writeTemp(t, dir, "en.pdf", "PDF fixture")
		scanPDF := writeTemp(t, dir, "scan.pdf", "PDF fixture")
		started := make(chan string, 2)
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(unblock)
		a.pdfInspector = func(path string) (int, string, error) {
			started <- path
			switch path {
			case enPDF:
				<-release
				return 201, "Quantum mechanics in nanoscience and engineering.", nil
			case scanPDF:
				return 1, "Page 1", nil
			default:
				return 0, "", fmt.Errorf("unexpected PDF: %s", path)
			}
		}
		type addResult struct {
			tasks []Task
			err   error
		}
		added := make(chan addResult, 1)
		go func() {
			ts, err := a.QueueAddPDF([]string{enPDF, scanPDF}, "auto")
			added <- addResult{ts, err}
		}()
		select {
		case result := <-added:
			if result.err != nil || len(result.tasks) != 2 {
				t.Fatalf("QueueAddPDF failed: tasks=%+v err=%v", result.tasks, result.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("QueueAddPDF blocked on PDF inspection: logs=%+v", a.GetLogTail())
		}
		select {
		case path := <-started:
			if path != enPDF {
				t.Fatalf("first inspected PDF = %q, want %q", path, enPDF)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("PDF inspection did not start: logs=%+v", a.GetLogTail())
		}
		if list := a.QueueList(); list[0].SourceLang != "" || list[1].SourceLang != "" {
			t.Fatalf("blocked inspection should not update languages: %+v", list)
		}
		select {
		case path := <-started:
			t.Fatalf("PDF inspection should be serial, but %q started before the first completed", path)
		default:
		}
		unblock()
		list := waitForPDFInspection(t, a, func(list []Task) bool {
			return len(list) == 2 && list[0].SourceLang != "" && list[1].SourceLang != ""
		})
		if list[0].SourceLang != "en" || list[0].Pages != 201 || list[0].Parts != 2 ||
			list[1].SourceLang != "scan" || list[1].Pages != 1 || list[1].Parts != 1 {
			t.Fatalf("unexpected inspection results: %+v", list)
		}
		if path := <-started; path != scanPDF {
			t.Fatalf("second inspected PDF = %q, want %q", path, scanPDF)
		}
	})
	t.Run("detect_text_lang", func(t *testing.T) {
		cases := []struct {
			name string
			text string
			want string
		}{
			{"en", "Quantum mechanics in nanoscience and engineering.", "en"},
			{"zh", "纳米科学与工程中的量子力学研究进展。", "zh"},
			{"ja", "量子力学における基礎方程式とシュレディンガー方程式について説明する。", "ja"},
			{"ko", "나노과학 및 공학에서의 양자역학 기초 이론과 응용을 다룬다.", "ko"},
			{"empty", "12345 --- !?", ""},
		}
		for _, c := range cases {
			if got := detectTextLang(c.text); got != c.want {
				t.Errorf("%s: detectTextLang=%q want %q", c.name, got, c.want)
			}
		}
	})
}

func TestQueueAddPDFInspectionFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		wantLog string
	}{
		{"error", errors.New("PDFium initialization failed"), "PDFium initialization failed"},
		{"zero_pages", nil, "文档页数无效：0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			badPDF := writeTemp(t, dir, "bad.pdf", "PDF fixture")
			goodPDF := writeTemp(t, dir, "good.pdf", "PDF fixture")
			a := newTestApp()
			a.pdfInspector = func(path string) (int, string, error) {
				if path == badPDF {
					return 0, "", tc.err
				}
				return 1, "Quantum mechanics in nanoscience and materials engineering.", nil
			}
			if ts, err := a.QueueAddPDF([]string{badPDF, goodPDF}, "auto"); err != nil || len(ts) != 2 {
				t.Fatalf("precheck failure should not block queueing: tasks=%+v err=%v", ts, err)
			}
			list := waitForPDFInspection(t, a, func(list []Task) bool {
				return len(list) == 2 && list[1].SourceLang != ""
			})
			if list[0].Status != StatusPending || list[0].SourceLang != "" || list[0].Pages != 0 || list[0].Err != "" {
				t.Fatalf("failed precheck should leave the task pending: %+v", list[0])
			}
			if list[1].SourceLang != "en" || list[1].Pages != 1 {
				t.Fatalf("failed precheck prevented the next PDF from being inspected: %+v", list[1])
			}
			logs := a.GetLogTail()
			if len(logs) != 1 || logs[0].Level != "warn" ||
				!strings.Contains(logs[0].Msg, "bad.pdf") || !strings.Contains(logs[0].Msg, "耗时") ||
				!strings.Contains(logs[0].Msg, tc.wantLog) {
				t.Fatalf("missing precheck diagnostic: %+v", logs)
			}
		})
	}
}

func TestQueueClaimsAndCancellation(t *testing.T) {
	var calls atomic.Int32
	q := NewTaskQueue(func(*Task) error { calls.Add(1); return nil })
	task, _ := q.Add("md", "test.md", "translate")
	q.Start()
	var claimed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if q.claimPending() != nil {
				claimed.Add(1)
			}
		}()
	}
	wg.Wait()
	if claimed.Load() != 1 {
		t.Fatal("task was claimed more than once", claimed.Load())
	}
	if err := q.Remove(task.ID); err == nil {
		t.Fatal("claimed task removed")
	}
	if _, err := q.Retry(task.ID); err == nil {
		t.Fatal("claimed task retried")
	}
	q.Mutate(func(t *Task) { t.Done = 7 })
	snapshot, _ := q.Add("md", "test.md", "translate")
	q.Mutate(func(t *Task) { t.Done = 8 })
	if snapshot.Done != 7 {
		t.Fatal("Add did not return independent snapshot")
	}
	q2 := NewTaskQueue(func(*Task) error { calls.Add(1); return nil })
	q2.Add("md", "queued.md", "translate")
	q2.Start()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	q2.Worker(ctx)
	if calls.Load() != 0 || q2.PendingCount() != 1 {
		t.Fatal("cancelled worker started a task")
	}
}

// Retry 的「仅重导出」标记捕获：失败阶段为「排版中」
// 的任务重试时置位 ResumeExport，其余阶段不置位。
func TestRetryCapturesExportStage(t *testing.T) {
	cases := []struct {
		name  string
		stage string
		want  bool
	}{
		{"失败于排版中", "排版中", true},
		{"失败于翻译中", "翻译中", false},
		{"失败于解析中", "解析中（running）", false},
		{"完成的任务重跑", "完成", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			q := NewTaskQueue(func(*Task) error { return nil })
			tk, err := q.Add("pdf", `D:\tmp\paper.pdf`, "auto")
			if err != nil {
				t.Fatal(err)
			}
			q.mu.Lock()
			q.tasks[0].Stage = c.stage
			q.mu.Unlock()
			if _, err := q.Retry(tk.ID); err != nil {
				t.Fatal(err)
			}
			q.mu.Lock()
			defer q.mu.Unlock()
			if got := q.tasks[0].ResumeExport; got != c.want {
				t.Fatalf("ResumeExport = %v, 期望 %v", got, c.want)
			}
			// 标记置位不影响常规重置语义
			if q.tasks[0].Status != StatusPending || q.tasks[0].Stage != "重新排队" {
				t.Fatalf("重置语义被破坏: status=%q stage=%q", q.tasks[0].Status, q.tasks[0].Stage)
			}
		})
	}
}

// TestQueuePersistRoundTrip 状态节点落盘 + 启动恢复：Add/跑完触发回调，
// 恢复时非终态重置为等待、终态连同「排版中」Stage 原样保留（重试仍可
// 走仅重导出短路）。
func TestQueuePersistRoundTrip(t *testing.T) {
	q := NewTaskQueue(func(*Task) error { return nil })
	var saved [][]Task
	var mu sync.Mutex
	q.onPersist = func(tasks []Task) {
		mu.Lock()
		saved = append(saved, tasks)
		mu.Unlock()
	}
	if _, err := q.Add("pdf", "D:/books/en.pdf", "auto"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	n := len(saved)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("入队应落盘一次，got %d", n)
	}

	// 终态任务：失败于「排版中」；进行中任务：翻译中
	q.mu.Lock()
	q.tasks[0].Status = StatusFailed
	q.tasks[0].Stage = string(StatusRendering)
	failed := *q.tasks[0]
	q.tasks = append(q.tasks, &Task{ID: "T2", Code: "B2", Kind: "pdf",
		Status: StatusTranslating, Stage: "翻译中", SourcePath: "D:/books/other.pdf"})
	q.mu.Unlock()

	q.loadTasks([]Task{failed,
		Task{ID: "T2", Code: "B2", Kind: "pdf", Status: StatusTranslating,
			Stage: "翻译中", SourcePath: "D:/books/other.pdf"}})
	got := q.List()
	if len(got) != 2 {
		t.Fatalf("应恢复 2 个任务，got %d", len(got))
	}
	if got[0].Status != StatusFailed || got[0].Stage != string(StatusRendering) {
		t.Fatalf("终态任务应原样保留: %+v", got[0])
	}
	if got[1].Status != StatusPending || got[1].Err != "" {
		t.Fatalf("非终态任务应重置为等待: %+v", got[1])
	}
	if got[1].Stage != "翻译中" {
		t.Fatalf("非终态任务的 Stage 应保留: %+v", got[1])
	}

	// Retry 重算仅重导出标记：失败于「排版中」→ 短路
	if _, err := q.Retry(got[0].ID); err != nil {
		t.Fatal(err)
	}
	if !q.List()[0].ResumeExport {
		t.Fatal("失败于排版中的任务重试应置位 ResumeExport")
	}
}

// PauseNow：置位暂停标志与当前任务的 PauseRequested 并触发任务级取消；
// 无进行中任务时仅暂停队列，不触发取消。
func TestPauseNowCancelsCurrent(t *testing.T) {
	q := NewTaskQueue(func(*Task) error { return nil })
	if _, err := q.Add("pdf", `D:\tmp\paper.pdf`, "auto"); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	q.tasks[0].Status = StatusTranslating
	q.current = q.tasks[0]
	q.mu.Unlock()
	canceled := false
	q.setCancelCurrent(func() { canceled = true })

	q.PauseNow()

	if !canceled {
		t.Fatal("PauseNow 未触发任务级取消")
	}
	q.mu.Lock()
	paused, requested := q.paused, q.tasks[0].PauseRequested
	q.mu.Unlock()
	if !paused || !requested {
		t.Fatalf("paused=%v PauseRequested=%v, 期望均为 true", paused, requested)
	}
	// 翻译阶段暂停不记录 PauseStage（仅排版阶段需要仅重导出判定）
	if q.tasks[0].PauseStage != "" {
		t.Fatalf("翻译阶段暂停不应记录 PauseStage, got %q", q.tasks[0].PauseStage)
	}

	// 排版阶段暂停：PauseStage 记录来源阶段，重试仍走仅重导出短路
	q3 := NewTaskQueue(func(*Task) error { return nil })
	tk3, err := q3.Add("pdf", `D:\tmp\paper.pdf`, "auto")
	if err != nil {
		t.Fatal(err)
	}
	q3.mu.Lock()
	q3.tasks[0].Status = StatusRendering
	q3.current = q3.tasks[0]
	q3.mu.Unlock()
	q3.setCancelCurrent(func() {})
	q3.PauseNow()
	q3.Mutate(func(x *Task) { x.PauseStage = string(StatusRendering) }) // runner 侧记录（与 app.go 一致）
	q3.mu.Lock()
	q3.current = nil
	q3.mu.Unlock()
	if _, err := q3.Retry(tk3.ID); err != nil {
		t.Fatal(err)
	}
	q3.mu.Lock()
	defer q3.mu.Unlock()
	if !q3.tasks[0].ResumeExport {
		t.Fatal("排版阶段暂停后的重试应走仅重导出短路")
	}

	q2 := NewTaskQueue(func(*Task) error { return nil })
	q2.PauseNow()
	if !q2.IsPaused() {
		t.Fatal("无进行中任务时 PauseNow 应暂停队列")
	}

	q4 := NewTaskQueue(func(*Task) error { return nil })
	tk4, err := q4.Add("pdf", `D:\tmp\big.pdf`, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if updated, ok := q4.MutateByID(tk4.ID, func(x *Task) { x.Pages = 320; x.Parts = 2 }); !ok || updated.Pages != 320 || updated.Parts != 2 {
		t.Fatalf("MutateByID failed: ok=%v updated=%+v", ok, updated)
	}
	if _, ok := q4.MutateByID("missing", func(x *Task) {}); ok {
		t.Fatal("MutateByID should return false for unknown id")
	}
}

// TestBackfillRestoredTasks 验证启动补检只处理「等待」任务（跳过已完成/失败任务），
// 且 MD 补检写入 SourceLang 后会落盘一次。
func TestBackfillRestoredTasks(t *testing.T) {
	dir := t.TempDir()
	pendingMD := writeTemp(t, dir, "pending.md", "Quantum mechanics in nanoscience.")
	doneMD := writeTemp(t, dir, "done.md", "已完成的历史文献不应在启动时重读。")

	a := newTestApp()
	var persistCalls atomic.Int32
	a.queue.onPersist = func([]Task) { persistCalls.Add(1) }

	restored := []Task{
		{ID: "T_PEND", Code: "P1", Kind: "md", Mode: "auto", SourcePath: pendingMD, Status: StatusTranslating},
		{ID: "T_DONE", Code: "D1", Kind: "md", Mode: "auto", SourcePath: doneMD, Status: StatusDone},
	}
	a.queue.loadTasks(restored)
	beforeBackfill := persistCalls.Load()
	a.backfillRestoredTasks(restored)

	if persistCalls.Load() != beforeBackfill+1 {
		t.Fatalf("MD 补检应触发一次落盘: before=%d after=%d", beforeBackfill, persistCalls.Load())
	}
	got := a.QueueList()
	if got[0].SourceLang != "en" {
		t.Fatalf("等待中的 MD 任务应补检为 en, got %q", got[0].SourceLang)
	}
	if got[1].SourceLang != "" {
		t.Fatalf("已完成任务应跳过补检, got %q", got[1].SourceLang)
	}
}

// TestAddWithLangPendingModeSwitchAndPersist 验证同源未启动任务可随新模式更新 Kind/Mode 并落盘，
// 而已存在进度或暂停状态的任务保持原路由不被覆盖。
func TestAddWithLangPendingModeSwitchAndPersist(t *testing.T) {
	dir := t.TempDir()
	zhMD := writeTemp(t, dir, "zh.md", "# 中文实验记录\n\n本实验研究了热机量子相干效应。")

	a := newTestApp()
	var persistCalls atomic.Int32
	a.queue.onPersist = func([]Task) { persistCalls.Add(1) }

	ts, err := a.QueueAddMD([]string{zhMD}, "auto")
	if err != nil || len(ts) != 1 || ts[0].Kind != "export" || ts[0].Mode != "auto" {
		t.Fatalf("首次自动入队中文 MD 应为 export/auto, got=%+v err=%v", ts, err)
	}
	beforeSwitch := persistCalls.Load()
	ts, err = a.QueueAddMD([]string{zhMD}, "force_translate")
	if err != nil || len(ts) != 1 || ts[0].Kind != "md" || ts[0].Mode != "translate" {
		t.Fatalf("未启动任务切换为 force_translate 应更新为 md/translate, got=%+v err=%v", ts, err)
	}
	if persistCalls.Load() != beforeSwitch+1 {
		t.Fatalf("未启动任务变更路由应触发落盘: before=%d after=%d", beforeSwitch, persistCalls.Load())
	}

	// 同源空语言标签补齐时同样应落盘一次
	if _, ok := a.queue.MutateByID(ts[0].ID, func(x *Task) { x.SourceLang = "" }); !ok {
		t.Fatal("MutateByID 失败")
	}
	beforeLang := persistCalls.Load()
	if _, err := a.QueueAddMD([]string{zhMD}, "force_translate"); err != nil {
		t.Fatal(err)
	}
	if persistCalls.Load() != beforeLang+1 {
		t.Fatalf("补齐 SourceLang 应触发落盘: before=%d after=%d", beforeLang, persistCalls.Load())
	}

	// 已进入执行/暂停阶段的任务不得因重拖被篡改路由
	if _, ok := a.queue.MutateByID(ts[0].ID, func(x *Task) {
		x.Stage = "翻译已暂停（已完成 1/10 段）"
		x.Done = 1
		x.Total = 10
		x.WorkDir = filepath.Join(dir, "work")
	}); !ok {
		t.Fatal("MutateByID 设置暂停状态失败")
	}
	pausedOut, err := a.QueueAddMD([]string{zhMD}, "export")
	if err != nil || len(pausedOut) != 1 || pausedOut[0].Kind != "md" || pausedOut[0].Mode != "translate" {
		t.Fatalf("已暂停带进度任务不应被覆盖路由, got=%+v err=%v", pausedOut, err)
	}
}

// TestQueueAddPDFSkipsAlreadyInspected 验证重复拖入已完成预检的等待 PDF 时，
// 去重返回现有任务且不再重复异步抽样写日志。
func TestQueueAddPDFSkipsAlreadyInspected(t *testing.T) {
	a := newTestApp()
	zhPDF := filepath.Join("..", "samples", "example-document-cn.pdf")
	// 直接经队列预置已完成预检的等待任务，避免首轮异步预检竞态干扰日志计数
	queued, err := a.queue.AddWithLang("pdf", zhPDF, "auto", "zh")
	if err != nil {
		t.Fatalf("预置队列任务失败: %v", err)
	}
	if _, ok := a.queue.MutateByID(queued.ID, func(x *Task) { x.Pages = 3 }); !ok {
		t.Fatal("预置 Pages 失败")
	}
	beforeLogs := len(a.GetLogTail())
	dup, err := a.QueueAddPDF([]string{zhPDF}, "auto")
	if err != nil || len(dup) != 1 || dup[0].ID != queued.ID {
		t.Fatalf("重复入队去重失败: %+v err=%v", dup, err)
	}
	time.Sleep(150 * time.Millisecond)
	afterLogs := a.GetLogTail()
	if len(afterLogs) != beforeLogs {
		t.Fatalf("已预检的重复 PDF 不应再触发预检日志: before=%d after=%d logs=%+v", beforeLogs, len(afterLogs), afterLogs[beforeLogs:])
	}
}
