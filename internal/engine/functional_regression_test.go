package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAllBodyFailuresDoNotProduceTranslationEvenWithReferencesKept(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad key", http.StatusUnauthorized)
	}))
	defer srv.Close()

	out := filepath.Join(t.TempDir(), "translated.md")
	if err := os.WriteFile(out, []byte("existing translation"), 0o600); err != nil {
		t.Fatal(err)
	}
	var keptReferences atomic.Bool
	_, err := TranslateContext(context.Background(), TranslateOptions{
		MDText: "# Results\n\nThe measured value rose in all experiments.\n\n## References\n\n" +
			"[1] C. Alpha and L. Beta, “Diffraction study,” J. Sample 12, 345 (1927).\n\n[2] J. Gamma, Title of a scientific paper, J. Sample 13, 500 (1928).",
		OutPath: out, SkipReferences: true,
		LLM: LLMOptions{BaseURL: srv.URL, APIKey: "dummy", Model: "local-test", Concurrency: 2},
		Logf: func(format string, args ...any) {
			if strings.Contains(fmt.Sprintf(format, args...), "段，按原文保留不翻译") {
				keptReferences.Store(true)
			}
		},
	})
	if !keptReferences.Load() {
		t.Fatal("fixture did not exercise reference preservation")
	}
	if err == nil || !strings.Contains(err.Error(), "未生成新译文") {
		t.Fatalf("expected an all-failed error, got %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "existing translation" {
		t.Fatalf("existing translation changed: %q, %v", got, err)
	}
}

func TestCheckpointWriteFailureReportedOnceWithoutBlockingTranslation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"## 测试章节\n\n这段英语正文已翻译成中文。"}}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	out, checkpoint := filepath.Join(dir, "out.md"), filepath.Join(dir, "missing", "progress.jsonl")
	var errorsSeen atomic.Int32
	res, err := TranslateContext(context.Background(), TranslateOptions{
		MDText:  "## First\n\nThe solution was measured twice per experiment.\n\n## Second\n\nEach measurement included a control sample.",
		OutPath: out, ProgressPath: checkpoint,
		LLM:             LLMOptions{BaseURL: srv.URL, APIKey: "dummy", Model: "local-test", Concurrency: 2},
		CheckpointError: func(error) { errorsSeen.Add(1) },
	})
	if err != nil || res.Done != 2 || len(res.Failed) != 0 || errorsSeen.Load() != 1 {
		t.Fatalf("translation=%+v err=%v checkpoint errors=%d", res, err, errorsSeen.Load())
	}
	if _, err := os.Stat(checkpoint); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected checkpoint stat: %v", err)
	}
	if data, err := os.ReadFile(out); err != nil || !strings.Contains(string(data), "已翻译") {
		t.Fatalf("translation output missing: %q, %v", data, err)
	}
}
