package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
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
