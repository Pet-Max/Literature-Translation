package pipeline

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

	"literature-translation/internal/config"
	"literature-translation/internal/mineru"
	"literature-translation/internal/pdftext"
)

func writeRegressionFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestArchivePreservesUnownedSameNameFolder(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "paper", dirZhPDF, "paper_zh.pdf")
	writeRegressionFile(t, old, "old paper contents")
	src := filepath.Join(t.TempDir(), "paper.pdf")
	writeRegressionFile(t, src, "new source")
	p, err := NewArchivePlan(root, src)
	if err != nil || filepath.Base(p.Dir) != "paper-2" {
		t.Fatalf("archive collision not isolated: %+v, %v", p, err)
	}
	if b, err := os.ReadFile(old); err != nil || string(b) != "old paper contents" {
		t.Fatalf("old archive changed: %s, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(root, "paper", dirProcess, "source.txt")); !os.IsNotExist(err) {
		t.Fatalf("existing unknown folder was claimed: %v", err)
	}
}

func TestSplitPrintFallbackPreservesWindowsLineEndings(t *testing.T) {
	for _, blank := range []string{"\r\n\r\n", "\r\n\n", "\n\r\n"} {
		fenced := "```text\r\ninside code" + blank + "still inside\r\n```"
		md := strings.Repeat("paragraph of readable prose"+blank, 400) + fenced + blank + strings.Repeat("another paragraph"+blank, 400)
		chunks := splitMarkdownChunks(md, 1500, 12)
		if len(chunks) < 2 || len(chunks) > 12 || strings.Join(chunks, "") != md {
			t.Fatalf("invalid split for %q: %d chunks", blank, len(chunks))
		}
		foundFence := false
		for _, c := range chunks {
			foundFence = foundFence || strings.Contains(c, fenced)
		}
		if !foundFence {
			t.Fatalf("split inside fenced code with %q", blank)
		}
	}
}

func TestPrintFallbackDoesNotRepeatUnsplitDocument(t *testing.T) {
	for _, size := range []int{chunkTargetBytes, chunkTargetBytes + 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			d := t.TempDir()
			md, target := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf")
			writeRegressionFile(t, md, strings.Repeat("x", size))
			p, _ := New(config.Default(), Callbacks{})
			calls := 0
			p.printPDFFn = func(context.Context, string, string, string, string, func(string)) (string, error) {
				calls++
				return "", fmt.Errorf("initial print: %w", context.DeadlineExceeded)
			}
			_, err := p.ExportMD(context.Background(), md, target, nil, nil)
			if !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
				t.Fatalf("unsplit fallback retried: calls=%d, err=%v", calls, err)
			}
		})
	}
}

func TestExportKeepsPreviousPDFWhenSourceChangesDuringPrint(t *testing.T) {
	d := t.TempDir()
	md, target := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf")
	writeRegressionFile(t, md, "source used to generate this PDF")
	writeRegressionFile(t, target, "original PDF")
	p, _ := New(config.Default(), Callbacks{})
	p.printPDFFn = func(_ context.Context, _, _, staged, _ string, _ func(string)) (string, error) {
		if staged == target {
			t.Fatal("printer was given the live output path")
		}
		writeRegressionFile(t, md, "source changed while printing")
		writeRegressionFile(t, staged, "stale staged PDF")
		return staged, nil
	}
	if _, err := p.ExportMD(context.Background(), md, target, nil, nil); err == nil || !strings.Contains(err.Error(), "源文件发生变化") {
		t.Fatalf("source change was not rejected: %v", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "original PDF" {
		t.Fatalf("old file was overwritten: %q, %v", b, err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(d, ".lit-print-*")); len(leftovers) != 0 {
		t.Fatalf("staging files were not cleaned: %v", leftovers)
	}
}

func TestPDFScannedChineseStopsAndExplicitOutputDirectoryWins(t *testing.T) {
	for _, zh := range []bool{true, false} {
		t.Run(fmt.Sprint("Chinese=", zh), func(t *testing.T) {
			d := t.TempDir()
			pdf := filepath.Join(d, "scanned.pdf")
			if zh {
				// A PDF whose only readable text is a page label still needs OCR language detection.
				writeTestPDF(t, pdf, 12)
				text, err := pdftext.ExtractText(pdf)
				if err != nil || !strings.Contains(text, "Page 1") || !strings.Contains(text, "Page 12") {
					t.Fatalf("fixture must have a sparse text layer: %q, %v", text, err)
				}
			} else {
				writeRegressionFile(t, pdf, "%PDF-1.4\n%not-extractable")
			}
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				fmt.Fprint(w, `{"choices":[{"message":{"content":"这是一段用于测试完整导出流程的本地模拟译文。"}}]}`)
			}))
			defer srv.Close()
			cfg := config.Default()
			cfg.Export.OutputDir = filepath.Join(d, "config-default")
			cfg.LLM.BaseURL, cfg.LLM.APIKey, cfg.LLM.Model = srv.URL, "local", "mock"
			cfg.Export.Bilingual = false
			p, _ := New(cfg, Callbacks{})
			p.parseOneFn = func(_ context.Context, _, workDir string, _ func(string)) (*mineru.Result, error) {
				md := filepath.Join(workDir, "full.md")
				text := "This is a short scanned document used to test the local translation and export pipeline."
				if zh {
					text = "这是一篇只有扫描图片的中文文献。识别完成后不应调用任何翻译模型。"
				}
				writeRegressionFile(t, md, text)
				return &mineru.Result{MDPath: md}, nil
			}
			p.printPDFFn = func(_ context.Context, _, _, staged, _ string, _ func(string)) (string, error) {
				if zh {
					t.Fatal("Chinese scanned PDF reached printing")
				}
				writeRegressionFile(t, staged, "mock complete PDF")
				return staged, nil
			}
			override := filepath.Join(d, "explicit-out")
			res, err := p.RunPDF(context.Background(), pdf, override, nil)
			if zh {
				if err == nil || !strings.Contains(err.Error(), "中文扫描 PDF") || calls.Load() != 0 {
					t.Fatalf("Chinese OCR was routed to translation: calls=%d, err=%v", calls.Load(), err)
				}
				return
			}
			want := filepath.Join(override, "scanned_zh.pdf")
			if err != nil || res.OutPDF != want || calls.Load() == 0 {
				t.Fatalf("explicit -o ignored: result=%+v, err=%v, calls=%d", res, err, calls.Load())
			}
			if _, err := os.Stat(want); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestArchiveExportNormalizesLegacyRootImages(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	md := filepath.Join(root, "paper.md")
	writeRegressionFile(t, md, "![legacy](/images/legacy.png)\n\n![relative](images/ordinary.png)")
	writeRegressionFile(t, filepath.Join(root, "images", "legacy.png"), "legacy image")
	writeRegressionFile(t, filepath.Join(root, "images", "ordinary.png"), "relative image")
	plan, err := NewArchivePlan(filepath.Join(root, "archive"), md)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := New(config.Default(), Callbacks{})
	p.printPDFFn = func(_ context.Context, workDir, html, staged, _ string, _ func(string)) (string, error) {
		if workDir != plan.ZhMDDir || !strings.Contains(html, `src="./images/legacy.png"`) || !strings.Contains(html, `src="images/ordinary.png"`) {
			t.Fatal("HTML image URLs do not resolve under the document route")
		}
		for _, image := range []string{"legacy.png", "ordinary.png"} {
			if _, err := os.Stat(filepath.Join(workDir, "images", image)); err != nil {
				t.Fatal(err)
			}
		}
		writeRegressionFile(t, staged, "staged PDF")
		return staged, nil
	}
	res, err := p.ExportMDPlan(ctx, md, plan)
	if err != nil || res.OutPDF == "" {
		t.Fatalf("legacy images prevented export: %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(res.ZHMD); !strings.Contains(string(b), "(/images/legacy.png)") {
		t.Fatal("export should not rewrite Markdown image URLs on disk")
	}
}

func TestCanResumeArchivedExportWithoutCredentials(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	root := t.TempDir()
	cfg.Export.OutputDir = filepath.Join(root, "archive")
	cfg.LLM.APIKey, cfg.MinerU.Token = "api-key", "mineru-token"
	source := filepath.Join(root, "src", "paper.pdf")
	writeRegressionFile(t, source, "PDF source fixture")
	if CanResumeArchivedExport(cfg, source) {
		t.Fatal("missing archive should not qualify")
	}
	if _, err := os.Stat(cfg.Export.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("preflight created a directory: %v", err)
	}
	writeRegressionFile(t, filepath.Join(cfg.Export.OutputDir, "paper", "unrelated.md"), "existing unrelated archive")
	plan, err := NewArchivePlan(cfg.Export.OutputDir, source)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := New(cfg, Callbacks{})
	writeRegressionFile(t, plan.EnMDPath, "English text")
	writeRegressionFile(t, plan.ZhMDPath, "中文译文")
	if _, err := p.beginRun(ctx, source, plan.EnMDPath, plan.ZhMDPath, plan); err != nil {
		t.Fatal(err)
	}
	if err := p.finishRun(ctx, source, plan.EnMDPath, plan.ZhMDPath, plan, &translateOutcome{Total: 1, Done: 1}); err != nil {
		t.Fatal(err)
	}
	cfg.LLM.APIKey, cfg.MinerU.Token = "", ""
	if !CanResumeArchivedExport(cfg, source) {
		t.Fatal("complete local archive should be reusable without credentials")
	}
	writeRegressionFile(t, plan.ZhMDPath, "changed translation")
	if CanResumeArchivedExport(cfg, source) {
		t.Fatal("a changed translation must not bypass cloud validation")
	}
}
