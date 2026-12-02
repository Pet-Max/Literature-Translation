package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPublishPDFKeepsLockedOriginalAndSavesNewCopy(t *testing.T) {
	d := t.TempDir()
	target, staged := filepath.Join(d, "result.pdf"), filepath.Join(d, "staged.pdf")
	writeRegressionFile(t, target, "original PDF")
	writeRegressionFile(t, staged, "new PDF")
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil })
	if err != nil || alt == target || filepath.Dir(alt) != d || filepath.Ext(alt) != ".pdf" {
		t.Fatalf("expected a separate PDF, got %q, %v", alt, err)
	}
	for path, want := range map[string]string{target: "original PDF", alt: "new PDF"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("wrong PDF at %q: %q, %v", path, data, err)
		}
	}
}

func TestPublishPDFDoesNotHideInvalidDestination(t *testing.T) {
	d := t.TempDir()
	target, staged := filepath.Join(d, "result.pdf"), filepath.Join(d, "staged.pdf")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRegressionFile(t, staged, "new PDF")
	if alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil }); err == nil || alt != "" {
		t.Fatalf("invalid destination disguised as successful export: %q, %v", alt, err)
	}
	if files, err := filepath.Glob(filepath.Join(d, "result_*.pdf")); err != nil || len(files) != 0 {
		t.Fatalf("unexpected destination: %v, %v", files, err)
	}
}
