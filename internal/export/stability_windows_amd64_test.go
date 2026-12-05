//go:build windows && amd64

package export

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/windows"
	"literature-translation/internal/render"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func rootHandleCount() (uint32, error) {
	var n uint32
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount").Call(^uintptr(0), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return 0, err
	}
	return n, nil
}

// Unlike starting a new CLI for every export, this tests accumulation in one
// long-lived parent. Opt-in keeps the normal unit suite reasonably fast.
func TestWebView2ThirtyExportsSameParent(t *testing.T) {
	if os.Getenv("LIT_EXPORT_STRESS") != "1" {
		t.Skip("set LIT_EXPORT_STRESS=1 for 30 same-parent exports")
	}
	requireWebView2(t)
	dir := os.Getenv("LIT_EXPORT_EVIDENCE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(dir, "bilingual.md")
	if err := os.WriteFile(md, []byte("# 双语稳定性测试\n\n中文包含公式 $x_i^2+1$ 与中文标记。\n\n> The English original contains equation $x_i^2+1$ and ENDSTABILITY.\n\n| 项目 | 数值 |\n|---|---|\n| 测试 | 12345 |\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	handlesBefore, err := rootHandleCount()
	if err != nil {
		t.Fatal(err)
	}
	goroutinesBefore := runtime.NumGoroutine()
	var heapBefore runtime.MemStats
	runtime.ReadMemStats(&heapBefore)
	var reports []ExportReport
	baselineEntries, err := os.ReadDir(jobBase())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	oldEntries := make(map[string]bool)
	for _, e := range baselineEntries {
		oldEntries[e.Name()] = true
	}
	var handleSamples []uint32
	result := map[string]any{"handle_count_before": handlesBefore, "goroutines_before": goroutinesBefore, "heap_before": heapBefore.HeapAlloc}
	defer func() {
		result["reports"] = reports
		result["handle_samples_after_each_export"] = handleSamples
		data, _ := json.MarshalIndent(result, "", "  ")
		_ = os.WriteFile(filepath.Join(dir, "stability.json"), data, 0600)
	}()
	for i := 1; i <= 30; i++ {
		start := time.Now()
		r, err := PrintMarkdown(context.Background(), md, dir, filepath.Join(dir, fmt.Sprintf("repeat-%02d.pdf", i)), MarkdownOptions{Engine: EngineWebView2, Render: render.Options{}}, func(s string) { t.Logf("%02d: %s", i, s) })
		if err != nil {
			result["error"] = err.Error()
			t.Fatalf("export %d failed: %v", i, err)
		}
		if r.FormulaErrors != 0 {
			t.Fatal("unexpected formula degradation")
		}
		reports = append(reports, r)
		n, err := rootHandleCount()
		if err != nil {
			t.Fatal(err)
		}
		handleSamples = append(handleSamples, n)
		t.Logf("export %d/30 complete in %s", i, time.Since(start))
	}
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	handlesAfter, err := rootHandleCount()
	if err != nil {
		t.Fatal(err)
	}
	var heapAfter runtime.MemStats
	runtime.ReadMemStats(&heapAfter)
	result["handle_count_after"] = handlesAfter
	result["goroutines_after"] = runtime.NumGoroutine()
	result["heap_after"] = heapAfter.HeapAlloc
	entries, err := os.ReadDir(jobBase())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var addedEntries []string
	for _, e := range entries {
		if !oldEntries[e.Name()] {
			addedEntries = append(addedEntries, e.Name())
		}
	}
	result["preexisting_job_entries"] = len(baselineEntries)
	result["new_remaining_job_entries"] = addedEntries
	// Windows/Go lazily initialize runtime and pipe infrastructure. Keep the
	// absolute cold-start delta as evidence, but test accumulation only AFTER
	// five warm-up exports; do not confuse one-time setup with a per-task leak.
	result["handle_count_after_five"] = handleSamples[4]
	if handlesAfter > handleSamples[4]+8 {
		t.Fatalf("steady-state parent handle count grew: %d -> %d", handleSamples[4], handlesAfter)
	}
	if runtime.NumGoroutine() > goroutinesBefore+10 {
		t.Fatal("parent goroutine count grew unexpectedly")
	}
	if len(addedEntries) != 0 {
		t.Fatalf("new owned temporary job directories remain: %v", addedEntries)
	}
}
