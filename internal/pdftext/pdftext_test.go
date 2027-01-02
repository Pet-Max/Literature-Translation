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
	samplesDir := filepath.Join("..", "..", "docs")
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

func TestIsScannedPDFAndExtractTextForRepair_FormXObject(t *testing.T) {
	dir := t.TempDir()
	scannedPath := filepath.Join(dir, "scanned_form.pdf")
	writePDFWithFormImage(t, scannedPath, 612, 792)

	scanned, err := IsScannedPDF(scannedPath)
	if err != nil {
		t.Fatalf("IsScannedPDF(form) failed: %v", err)
	}
	if !scanned {
		t.Fatalf("expected Form XObject full-page raster PDF to be detected as scanned")
	}

	txt, scanned2, err := ExtractTextForRepair(scannedPath)
	if err != nil || !scanned2 || strings.TrimSpace(txt) != "" {
		t.Fatalf("ExtractTextForRepair(form) = (%q, %v, %v), want (\"\", true, nil)", txt, scanned2, err)
	}

	logoPath := filepath.Join(dir, "small_logo_form.pdf")
	writePDFWithFormImage(t, logoPath, 48, 48)
	logoScanned, err := IsScannedPDF(logoPath)
	if err != nil {
		t.Fatalf("IsScannedPDF(small logo) failed: %v", err)
	}
	if logoScanned {
		t.Fatalf("expected small Form XObject image not to be flagged as scanned")
	}
}

// 含 /Rotate 90 的页面会交换展示宽高，而底层图像对象仍位于未旋转页面坐标系；
// 近全页光栅图在这类旋转页面上仍应识别为扫描件，小标志则不应误判。
func TestIsScannedPDF_RotatedPage(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name                string
		rotate              int
		pageW, pageH, scale float64
		want                bool
	}{
		{"A4 full-bleed", 0, 595, 842, 1.0, true},
		{"A4 full-bleed rotated 90", 90, 595, 842, 1.0, true},
		{"A4 97% image", 0, 595, 842, 0.97, true},
		{"A4 97% image rotated 90", 90, 595, 842, 0.97, true},
		{"A4 97% image rotated 270", 270, 595, 842, 0.97, true},
		{"A4 logo rotated 90", 90, 595, 842, 0.10, false},
	}
	for i, c := range cases {
		path := filepath.Join(dir, fmt.Sprintf("rotated_%d.pdf", i))
		writePDFWithRotatedImage(t, path, c.rotate, c.pageW, c.pageH, c.scale)
		scanned, err := IsScannedPDF(path)
		if err != nil {
			t.Fatalf("%s: IsScannedPDF failed: %v", c.name, err)
		}
		if scanned != c.want {
			t.Errorf("%s: IsScannedPDF = %v, want %v", c.name, scanned, c.want)
		}
	}
	// 非零 MediaBox 原点 + /Rotate 90：通过 FPDF_GetPageBoundingBox 按实际边界框裁剪，覆盖率仍应准确判定。
	shiftedPath := filepath.Join(dir, "shifted_rotated.pdf")
	writePDFWithShiftedRotatedImage(t, shiftedPath, 100, 200, 595, 842, 90, 0.97)
	scanned, err := IsScannedPDF(shiftedPath)
	if err != nil {
		t.Fatalf("shifted rotated: IsScannedPDF failed: %v", err)
	}
	if !scanned {
		t.Errorf("shifted rotated: IsScannedPDF = false, want true")
	}
}

func writePDFWithShiftedRotatedImage(t *testing.T, path string, ox, oy, pageW, pageH float64, rotate int, scale float64) {
	t.Helper()
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	iw, ih := pageW*scale, pageH*scale
	content := fmt.Sprintf("q %g 0 0 %g %g %g cm /Im1 Do Q\n", iw, ih, ox+(pageW-iw)/2, oy+(pageH-ih)/2)
	buf.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [%g %g %g %g] /Rotate %d /Resources << /XObject << /Im1 5 0 R >> >> /Contents 4 0 R >>",
		ox, oy, ox+pageW, oy+pageH, rotate))
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	obj("<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>\nstream\n\x80\nendstream")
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

// writePDFWithFormImage 构造单页测试 PDF：在 Form XObject 内绘制缩放到 (w, h) 的 Image XObject。
func writePDFWithFormImage(t *testing.T, path string, w, h int) {
	t.Helper()
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	formContent := "q 1 0 0 1 0 0 cm /Im1 Do Q\n"
	pageContent := fmt.Sprintf("q %d 0 0 %d 0 0 cm /Fm1 Do Q\n", w, h)
	buf.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /XObject << /Fm1 5 0 R >> >> /Contents 4 0 R >>")
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(pageContent), pageContent))
	obj(fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 1 1] /Resources << /XObject << /Im1 6 0 R >> >> /Length %d >>\nstream\n%sendstream", len(formContent), formContent))
	obj("<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>\nstream\n\x80\nendstream")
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

// writePDFWithRotatedImage 构造单页测试 PDF：页面仅含覆盖 scale² 面积且带指定 /Rotate 的光栅图。
func writePDFWithRotatedImage(t *testing.T, path string, rotate int, pageW, pageH, scale float64) {
	t.Helper()
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	iw, ih := pageW*scale, pageH*scale
	content := fmt.Sprintf("q %g 0 0 %g %g %g cm /Im1 Do Q\n", iw, ih, (pageW-iw)/2, (pageH-ih)/2)
	buf.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %g %g] /Rotate %d /Resources << /XObject << /Im1 5 0 R >> >> /Contents 4 0 R >>", pageW, pageH, rotate))
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	obj("<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>\nstream\n\x80\nendstream")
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

func TestIsScannedPDF_ZOrderOccludedUnderlayOCR(t *testing.T) {
	dir := t.TempDir()

	// 正例：底层 OCR 文本（0 Tr，20 个对象）先绘制，随后不透明全页光栅图覆盖其上 → 应判为扫描件。
	underlayPath := filepath.Join(dir, "underlay_ocr_scan.pdf")
	writePDFWithTextAndRaster(t, underlayPath, true, false)
	scanned, err := IsScannedPDF(underlayPath)
	if err != nil {
		t.Fatalf("IsScannedPDF(underlay) failed: %v", err)
	}
	if !scanned {
		t.Fatalf("expected underlay-OCR scan (opaque raster above text) to be detected as scanned")
	}
	txt, scanned2, err := ExtractTextForRepair(underlayPath)
	if err != nil || !scanned2 || !strings.Contains(txt, "Line 1 sample text") {
		t.Fatalf("ExtractTextForRepair(underlay) = (%q, %v, %v), want underlay OCR text with scanned=true", txt, scanned2, err)
	}

	// 反例 1：全页不透明背景图先绘制，20 个前景文本对象在其后绘制 → 文本可见，非扫描件。
	fgTextPath := filepath.Join(dir, "foreground_text_over_bg.pdf")
	writePDFWithTextAndRaster(t, fgTextPath, false, false)
	fgScanned, err := IsScannedPDF(fgTextPath)
	if err != nil {
		t.Fatalf("IsScannedPDF(foreground text) failed: %v", err)
	}
	if fgScanned {
		t.Fatalf("expected foreground text over full-page background image NOT to be flagged as scanned")
	}

	// 反例 2：20 个文本对象先绘制，随后半透明全页水印图像（ca=0.2）盖在其上 → 文本仍透过可见，非扫描件。
	watermarkPath := filepath.Join(dir, "transparent_watermark_over_text.pdf")
	writePDFWithTextAndRaster(t, watermarkPath, true, true)
	wmScanned, err := IsScannedPDF(watermarkPath)
	if err != nil {
		t.Fatalf("IsScannedPDF(watermark) failed: %v", err)
	}
	if wmScanned {
		t.Fatalf("expected transparent full-page watermark over text NOT to be flagged as scanned")
	}
}

// writePDFWithTextAndRaster 生成包含 20 个可见文本对象与一张全页光栅图的单页 PDF：
// textFirst=true 表示文本在图像之前绘制（底层），transparentImage=true 表示图像带半透明 ExtGState。
func writePDFWithTextAndRaster(t *testing.T, path string, textFirst, transparentImage bool) {
	t.Helper()
	var buf bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	var textStream strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&textStream, "BT /F1 12 Tf 0 Tr 72 %d Td (Line %d sample text) Tj ET\n", 700-i*24, i+1)
	}
	imgStream := "q 612 0 0 792 0 0 cm /Im1 Do Q\n"
	if transparentImage {
		imgStream = "q /GS1 gs 612 0 0 792 0 0 cm /Im1 Do Q\n"
	}
	var content string
	if textFirst {
		content = textStream.String() + imgStream
	} else {
		content = imgStream + textStream.String()
	}
	buf.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> /XObject << /Im1 5 0 R >> /ExtGState << /GS1 7 0 R >> >> /Contents 4 0 R >>")
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	obj("<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>\nstream\n\x80\nendstream")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	obj("<< /Type /ExtGState /ca 0.2 /CA 0.2 >>")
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
