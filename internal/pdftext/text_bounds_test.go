package pdftext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type textPDFPage struct{ boxes, content string }

func writeTextBoundsPDF(t *testing.T, path string, pages ...textPDFPage) {
	t.Helper()
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	buf.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	kids := ""
	for i := range pages {
		kids += fmt.Sprintf("%d 0 R ", 4+i*2)
	}
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages)))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i, page := range pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R %s /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", page.boxes, 5+i*2))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(page.content), page.content))
	}
	xrefStart := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xrefStart)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckTextBounds(t *testing.T) {
	for _, tc := range []struct {
		name, boxes, content string
		overflow             bool
	}{
		{"inside", "/MediaBox [0 0 200 200]", "BT /F1 12 Tf 20 100 Td (Inside page) Tj ET", false},
		{"right", "/MediaBox [0 0 200 200]", "BT /F1 12 Tf 190 100 Td (Outside page) Tj ET", true},
		{"left", "/MediaBox [0 0 200 200]", "BT /F1 12 Tf -20 100 Td (Outside page) Tj ET", true},
		{"top", "/MediaBox [0 0 200 200]", "BT /F1 12 Tf 20 201 Td (Outside page) Tj ET", true},
		{"bottom", "/MediaBox [0 0 200 200]", "BT /F1 12 Tf 20 -20 Td (Outside page) Tj ET", true},
		{"crop-outside", "/MediaBox [0 0 300 300] /CropBox [10 10 200 200]", "BT /F1 12 Tf 210 100 Td (Cropped text) Tj ET", true},
		{"offset-inside", "/MediaBox [100 100 300 300]", "BT /F1 12 Tf 120 180 Td (Inside page) Tj ET", false},
		{"offset-outside", "/MediaBox [100 100 300 300]", "BT /F1 12 Tf 120 60 Td (Outside page) Tj ET", true},
		{"rotated-inside", "/MediaBox [0 0 200 200] /Rotate 90", "BT /F1 12 Tf 20 100 Td (Inside page) Tj ET", false},
		{"rotated-outside", "/MediaBox [0 0 200 200] /Rotate 90", "BT /F1 12 Tf 190 100 Td (Outside page) Tj ET", true},
		{"landscape", "/MediaBox [0 0 300 150]", "BT /F1 12 Tf 20 100 Td (Landscape page) Tj ET", false},
		{"trailing-spaces", "/MediaBox [0 0 200 200]", "BT /F1 12 Tf 20 100 Td (OK                                                            ) Tj ET", false},
		{"blank", "/MediaBox [0 0 200 200]", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "page.pdf")
			writeTextBoundsPDF(t, path, textPDFPage{tc.boxes, tc.content})
			err := CheckTextBounds(context.Background(), path)
			var overflow *TextBoundsError
			if tc.overflow {
				if !errors.As(err, &overflow) || overflow.Page != 1 || overflow.Overflow <= textBoundsTolerance {
					t.Fatalf("expected page 1 overflow, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("valid page must pass, got %v", err)
			}
		})
	}
}

func TestCheckTextBoundsMixedPagesAndFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mixed.pdf")
	inside := textPDFPage{"/MediaBox [0 0 200 300]", "BT /F1 12 Tf 20 100 Td (Portrait page) Tj ET"}
	landscape := textPDFPage{"/MediaBox [0 0 300 200]", "BT /F1 12 Tf 20 100 Td (Landscape page) Tj ET"}
	writeTextBoundsPDF(t, path, inside, landscape)
	if err := CheckTextBounds(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	writeTextBoundsPDF(t, path, inside, landscape, textPDFPage{"/MediaBox [0 0 200 300]", "BT /F1 12 Tf 210 100 Td (Clipped text) Tj ET"})
	var overflow *TextBoundsError
	if err := CheckTextBounds(context.Background(), path); !errors.As(err, &overflow) || overflow.Page != 3 {
		t.Fatalf("expected page 3 overflow, got %v", err)
	}
	if err := CheckTextBounds(context.Background(), filepath.Join(t.TempDir(), "missing.pdf")); err == nil {
		t.Fatal("missing PDF must fail")
	}
	if err := os.WriteFile(path, []byte("%PDF-invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTextBounds(context.Background(), path); err == nil {
		t.Fatal("invalid PDF must fail")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckTextBounds(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled check must preserve cancellation, got %v", err)
	}
}

func TestTextBoundsToleranceAndInvalidGeometry(t *testing.T) {
	page := textBounds{0, 0, 200, 300}
	for _, b := range []textBounds{{0, 0, 200.25, 300}, {-0.25, 0, 200, 300}, {0, -0.25, 200, 300.25}} {
		if b.overflow(page) > textBoundsTolerance {
			t.Fatalf("rounding within tolerance must pass, %v", b)
		}
	}
	if (textBounds{0, 0, 201, 300}).overflow(page) <= textBoundsTolerance {
		t.Fatal("visible overflow must fail")
	}
	for _, b := range []textBounds{{math.NaN(), 0, 200, 300}, {0, 0, math.Inf(1), 300}, {2, 0, 1, 300}} {
		if b.valid() {
			t.Fatalf("invalid bounds accepted, %v", b)
		}
	}
}
