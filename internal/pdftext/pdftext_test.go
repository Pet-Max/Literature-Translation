package pdftext

import (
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
