package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
)

func TestExportRetryIntentSurvivesQueueReload(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp()
	a.queue.setTasks([]Task{{ID: "print", Kind: "md", SourceLang: "en", SourcePath: "paper.md", Status: StatusFailed, Stage: string(StatusRendering)}})
	queued, err := a.queue.Retry("print")
	if err != nil || !queued.ResumeExport {
		t.Fatalf("retry selection: %+v, %v", queued, err)
	}
	if err := writeQueue(queuePath(), a.queue.List()); err != nil {
		t.Fatal(err)
	}
	reopened := newTestApp()
	reopened.restoreQueue()
	list := reopened.queue.List()
	if len(list) != 1 || list[0].Status != StatusPending || !list[0].ResumeExport {
		t.Fatalf("retry intent not restored: %+v", list)
	}
}

func TestQueueWriteFailureKeepsNewestSnapshotAndCleansStaging(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a := newTestApp()
	path := queuePath()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	a.persistQueueAsync([]Task{{ID: "old"}})
	a.persistQueueAsync([]Task{{ID: "new", SourceLang: "en", Status: StatusPending}})
	if err := a.flushQueueNow(); err == nil {
		t.Fatal("saving to a directory should be reported as a failure")
	}
	if files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".queue-*")); err != nil || len(files) != 0 {
		t.Fatalf("temporary files not cleaned: %v, %v", files, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := a.flushQueueNow(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestApp()
	reopened.restoreQueue()
	list := reopened.queue.List()
	if len(list) != 1 || list[0].ID != "new" || a.qPending != nil {
		t.Fatalf("retry didn't save newest state: %+v", list)
	}
}

func TestNormalShutdownPausesCanceledTaskButDoesNotHideRealFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want TaskStatus
	}{
		{"canceled", fmt.Errorf("export interrupted: %w", context.Canceled), StatusPending},
		{"real error", errors.New("export write failed"), StatusFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp()
			a.queue.setTasks([]Task{{ID: "task", Status: StatusPending}})
			a.queue.Start()
			if a.queue.claimPending() == nil {
				t.Fatal("no task claimed")
			}
			a.setTask(func(x *Task) { x.Status = StatusRendering })
			ctx, cancel := context.WithCancel(context.Background())
			a.queueCtx = ctx
			cancel()
			gotErr := a.finishTaskError("TEST", tc.err)
			got := a.queue.List()[0]
			if got.Status != tc.want {
				t.Fatalf("wrong state after shutdown: %+v", got)
			}
			if tc.want == StatusPending && (gotErr != nil || got.Err != "" || got.PauseStage != string(StatusRendering)) {
				t.Fatalf("canceled export not resumable: %+v, %v", got, gotErr)
			}
			if tc.want == StatusFailed && (!errors.Is(gotErr, tc.err) || got.Err == "") {
				t.Fatalf("genuine failure hidden: %+v, %v", got, gotErr)
			}
		})
	}
}

func TestRetryExportOnlyAllowsUpdatingMode(t *testing.T) {
	q := NewTaskQueue(nil)
	q.loadTasks([]Task{{ID: "print", Kind: "export", Mode: "export", SourcePath: "paper.md",
		Status: StatusFailed, Stage: string(StatusRendering), ResumeExport: true}})
	retry, err := q.Retry("print")
	if err != nil || retry.ResumeExport {
		t.Fatalf("export-only task kept a translation resume flag: %+v, %v", retry, err)
	}
	changed, err := q.AddWithLang("md", "paper.md", "translate", "en")
	if err != nil || changed.ID != retry.ID || changed.Kind != "md" || changed.Mode != "translate" {
		t.Fatalf("waiting task ignored the new mode: %+v, %v", changed, err)
	}
}

func TestRetryIncrementsAttemptAndClearsWorkDir(t *testing.T) {
	q := NewTaskQueue(nil)
	q.loadTasks([]Task{{
		ID:         "T-ATTEMPT",
		Kind:       "pdf",
		SourcePath: `D:\Demo\paper.pdf`,
		Status:     StatusDone,
		Stage:      "完成",
		OutPDF:     `D:\Demo\Lib\paper\04_zh_pdf\paper_zh.pdf`,
		WorkDir:    `D:\Demo\Lib\paper`,
	}})
	first, err := q.Retry("T-ATTEMPT")
	if err != nil {
		t.Fatalf("首次重试失败: %v", err)
	}
	if first.Attempt != 1 || first.WorkDir != "" || first.OutPDF != "" {
		t.Fatalf("重试应递增 Attempt 并清空旧产物路径: %+v", first)
	}
	second, err := q.Retry("T-ATTEMPT")
	if err != nil {
		t.Fatalf("二次重试失败: %v", err)
	}
	if second.Attempt != 2 {
		t.Fatalf("二次重试应继续递增 Attempt: %+v", second)
	}
}

func TestRunTaskRecordsWorkDirAfterArchivePlanAndPreservesEmptyBeforePlan(t *testing.T) {
	t.Run("建档后失败应记录归档目录", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		root := t.TempDir()
		outDir := filepath.Join(root, "Library")
		missingMD := filepath.Join(root, "missing_source_zh.md")

		cfg := config.Default()
		cfg.Export.OutputDir = outDir
		if err := cfg.Save(); err != nil {
			t.Fatalf("写入隔离测试配置失败: %v", err)
		}

		a := newTestApp()
		a.cfg.Store(cfg)
		a.queueCtx = context.Background()
		pl, err := a.newPipeline()
		if err != nil {
			t.Fatalf("初始化测试管线失败: %v", err)
		}
		a.pl = pl

		tk, err := a.queue.Add("export", missingMD, "export")
		if err != nil {
			t.Fatal(err)
		}
		a.queue.Start()
		claimed := a.queue.claimPending()
		if claimed == nil || claimed.ID != tk.ID {
			t.Fatalf("未能认领测试任务: %+v", claimed)
		}
		if err := a.runTask(claimed); err == nil {
			t.Fatal("缺失源文件的导出任务应返回错误")
		}
		got := a.queue.List()[0]
		if got.Status != StatusFailed {
			t.Fatalf("期望任务进入失败态: %+v", got)
		}
		if got.WorkDir == "" || filepath.Dir(got.WorkDir) != outDir {
			t.Fatalf("建档成功后中途失败应在测试归档目录下记录 WorkDir: dir=%q outDir=%q", got.WorkDir, outDir)
		}
		fi, statErr := os.Stat(got.WorkDir)
		if statErr != nil || !fi.IsDir() {
			t.Fatalf("记录的 WorkDir 应为真实已建归档目录: dir=%q err=%v", got.WorkDir, statErr)
		}
	})

	t.Run("建档前校验失败不应虚构归档目录", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		root := t.TempDir()
		outDir := filepath.Join(root, "Library")
		srcPDF := filepath.Join(root, "paper.pdf")

		cfg := config.Default()
		cfg.Export.OutputDir = outDir
		cfg.MinerU.Token = "tok-test"
		cfg.LLM.APIKey = "sk-test"
		cfg.LLM.Model = "test-model"
		cfg.LLM.BaseURL = "invalid-url" // 稳定触发建档前配置校验失败，不受环境变量影响
		if err := cfg.Save(); err != nil {
			t.Fatalf("写入隔离测试配置失败: %v", err)
		}

		a := newTestApp()
		a.cfg.Store(cfg)
		a.queueCtx = context.Background()
		pl, err := a.newPipeline()
		if err != nil {
			t.Fatalf("初始化测试管线失败: %v", err)
		}
		a.pl = pl

		tk, err := a.queue.Add("pdf", srcPDF, "auto")
		if err != nil {
			t.Fatal(err)
		}
		a.queue.Start()
		claimed := a.queue.claimPending()
		if claimed == nil || claimed.ID != tk.ID {
			t.Fatalf("未能认领测试任务: %+v", claimed)
		}
		if err := a.runTask(claimed); err == nil {
			t.Fatal("模型 API 地址无效应在建档前失败")
		}
		got := a.queue.List()[0]
		if got.Status != StatusFailed || got.WorkDir != "" {
			t.Fatalf("建档前失败不应填充 WorkDir: %+v", got)
		}
	})

	t.Run("建档失败保留错误前缀且不填充 WorkDir", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		root := t.TempDir()
		// 用已存在的普通文件充当归档根目录，稳定触发 NewArchivePlan 建档失败。
		blockedOutDir := filepath.Join(root, "not-a-dir")
		if err := os.WriteFile(blockedOutDir, []byte("file"), 0644); err != nil {
			t.Fatalf("创建占位文件失败: %v", err)
		}
		srcMD := filepath.Join(root, "paper_zh.md")

		cfg := config.Default()
		cfg.Export.OutputDir = blockedOutDir
		if err := cfg.Save(); err != nil {
			t.Fatalf("写入隔离测试配置失败: %v", err)
		}

		a := newTestApp()
		a.cfg.Store(cfg)
		a.queueCtx = context.Background()
		pl, err := a.newPipeline()
		if err != nil {
			t.Fatalf("初始化测试管线失败: %v", err)
		}
		a.pl = pl

		tk, err := a.queue.Add("export", srcMD, "export")
		if err != nil {
			t.Fatal(err)
		}
		a.queue.Start()
		claimed := a.queue.claimPending()
		if claimed == nil || claimed.ID != tk.ID {
			t.Fatalf("未能认领测试任务: %+v", claimed)
		}
		err = a.runTask(claimed)
		if err == nil || !strings.Contains(err.Error(), "建立归档失败:") {
			t.Fatalf("建档失败应返回带前缀的错误，实际: %v", err)
		}
		got := a.queue.List()[0]
		if got.Status != StatusFailed || got.WorkDir != "" || !strings.Contains(got.Err, "建立归档失败:") {
			t.Fatalf("建档失败后任务错误应保留「建立归档失败:」前缀且不填充 WorkDir: %+v", got)
		}
	})
}
