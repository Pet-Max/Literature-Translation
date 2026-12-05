//go:build windows

package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
	"literature-translation/internal/config"
	"literature-translation/internal/export"
)

func TestOwnedExportSavesNewCopyWhenTargetLocked(t *testing.T) {
	d := t.TempDir()
	md, target := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf")
	writeRegressionFile(t, md, "中文")
	writeRegressionFile(t, target, "original PDF")
	name, _ := windows.UTF16PtrFromString(target)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	p, _ := New(config.Default(), Callbacks{})
	p.printMarkdownFn = func(_ context.Context, _, _, staged string, _ export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		writeRegressionFile(t, staged, "new PDF")
		return export.ExportReport{FormulaErrorsKnown: true}, nil
	}
	alt, err := p.ExportMD(context.Background(), md, target, nil, nil)
	if err != nil || alt == target {
		t.Fatal(alt, err)
	}
	for path, want := range map[string]string{target: "original PDF", alt: "new PDF"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatal(path, string(b), err)
		}
	}
}
