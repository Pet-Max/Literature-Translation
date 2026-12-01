package pdftext

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectPDFSamples(t *testing.T) {
	samplesDir := filepath.Join("..", "..", "samples")
	for _, name := range []string{"example-document-en.pdf", "example-document-cn.pdf"} {
		path := filepath.Join(samplesDir, name)
		pages, sample, err := InspectPDF(path)
		if err != nil {
			t.Fatalf("%s InspectPDF failed: %v", name, err)
		}
		if pages <= 0 {
			t.Fatalf("%s expected positive pages, got %d", name, pages)
		}
		if strings.TrimSpace(sample) == "" {
			t.Fatalf("%s expected non-empty sample text", name)
		}
		cnt, err := PageCount(path)
		if err != nil || cnt != pages {
			t.Fatalf("%s PageCount=%d err=%v, want %d", name, cnt, err, pages)
		}
		full, err := ExtractText(path)
		if err != nil || strings.TrimSpace(full) == "" {
			t.Fatalf("%s ExtractText failed: %v", name, err)
		}
	}
}

func TestInspectPDFNoTextLayer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scan.pdf")
	writeBlankPDF(t, path)
	pages, sample, err := InspectPDF(path)
	if err != nil || pages != 1 || strings.TrimSpace(sample) != "" {
		t.Fatalf("expected one page without text: pages=%d sample=%q err=%v", pages, sample, err)
	}
}

func TestInspectPDFInvalid(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid.pdf")
	if err := os.WriteFile(invalid, []byte("%PDF-1.4 invalid"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{invalid, filepath.Join(dir, "missing.pdf")} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if pages, sample, err := InspectPDF(path); err == nil {
				t.Fatalf("invalid PDF should return an error: pages=%d sample=%q", pages, sample)
			}
		})
	}
}

// writeBlankPDF 生成无文本层的单页 PDF，模拟扫描件。
func writeBlankPDF(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	buf.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>")
	obj("<< /Length 0 >>\nstream\n\nendstream")
	xrefStart := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefStart)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSamplePageIndices(t *testing.T) {
	if got := samplePageIndices(1); len(got) != 1 || got[0] != 0 {
		t.Fatalf("1-page indices = %v, want [0]", got)
	}
	big := samplePageIndices(502)
	if len(big) != 17 {
		t.Fatalf("502-page indices len = %d, want 17 (%v)", len(big), big)
	}
	seen := make(map[int]bool)
	for _, idx := range big {
		if idx < 0 || idx >= 502 || seen[idx] {
			t.Fatalf("invalid or duplicate index %d in %v", idx, big)
		}
		seen[idx] = true
	}
}
