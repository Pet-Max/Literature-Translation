package export

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingPDFReader struct{}

func (failingPDFReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestWriteStagedPDFPreservesExistingAndCleansPartial(t *testing.T) {
	d := t.TempDir()
	out := filepath.Join(d, "old.pdf")
	if err := os.WriteFile(out, []byte("old PDF"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeStagedPDF(out, strings.NewReader("new PDF")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing output should not be opened for writing: %v", err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "old PDF" {
		t.Fatalf("old output changed: %q, %v", b, err)
	}
	staged := filepath.Join(d, "staged.pdf")
	if err := writeStagedPDF(staged, io.MultiReader(strings.NewReader("partial"), failingPDFReader{})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected injected write failure, got %v", err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("partial file was not removed: %v", err)
	}
}

func TestPrintDocumentResourcesHaveSeparateNamespace(t *testing.T) {
	d := t.TempDir()
	fonts := t.TempDir()
	for _, sub := range []string{"assets", "userfonts"} {
		if err := os.Mkdir(filepath.Join(d, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, sub, "figure.svg"), []byte("document-"+sub), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	page, h := printHandler(d, "<html>document</html>", fonts, "test-token")
	base, err := url.Parse("http://localhost" + page)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"assets", "userfonts"} {
		rel, _ := url.Parse(sub + "/figure.svg")
		req := httptest.NewRequest(http.MethodGet, base.ResolveReference(rel).String(), nil)
		req.Header.Set("X-Lit-Token", "test-token")
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK || resp.Body.String() != "document-"+sub {
			t.Fatalf("document image routed elsewhere: status=%d body=%q", resp.Code, resp.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/assets/katex/katex.min.js", nil)
	req.Header.Set("X-Lit-Token", "test-token")
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("built-in resources no longer load: %d", resp.Code)
	}
}
