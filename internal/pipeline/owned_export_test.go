package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
)

func TestOwnedExportUsesDefaultOrExplicitEngine(t *testing.T) {
	for _, tc := range []struct{ name, engine, want string }{
		{"default", config.Default().Export.Engine, export.EngineWebView2},
		{"unspecified", "", export.EngineWebView2},
		{"explicit-legacy", export.EngineLegacy, export.EngineLegacy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			md, target := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf")
			writeRegressionFile(t, md, "中文正文")
			cfg := config.Default()
			cfg.Export.Engine = tc.engine
			p, err := New(cfg, Callbacks{})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			p.printMarkdownFn = func(_ context.Context, _, _, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
				if opts.Engine != tc.want {
					t.Fatalf("worker engine = %q, want %q", opts.Engine, tc.want)
				}
				writeRegressionFile(t, staged, "complete PDF")
				return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
			}
			if _, err := p.ExportMD(context.Background(), md, target, nil, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOwnedExportPreservesPreviousPDFOnFailureOrCancel(t *testing.T) {
	for _, mode := range []string{"printer-failure", "cancel", "resource-changed"} {
		t.Run(mode, func(t *testing.T) {
			d := t.TempDir()
			md, target, image := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf"), filepath.Join(d, "image.png")
			writeRegressionFile(t, md, "中文 ![image](image.png)")
			writeRegressionFile(t, image, "original image")
			writeRegressionFile(t, target, "previous PDF")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p, _ := New(config.Default(), Callbacks{})
			calls := 0
			p.printMarkdownFn = func(_ context.Context, input, workDir, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
				calls++
				if input == md || staged == target || workDir == d {
					t.Fatal("worker was not given isolated input/staging")
				}
				writeRegressionFile(t, staged, "partial PDF")
				switch mode {
				case "printer-failure":
					return export.ExportReport{}, errors.New("printer failure")
				case "cancel":
					cancel()
				case "resource-changed":
					writeRegressionFile(t, image, "changed image")
				}
				return export.ExportReport{FormulaErrorsKnown: true}, nil
			}
			_, err := p.ExportMD(ctx, md, target, nil, nil)
			if err == nil || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if mode == "resource-changed" && !strings.Contains(err.Error(), "原文图片发生变化") {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(target); string(data) != "previous PDF" {
				t.Fatal("previous output overwritten")
			}
			if paths, _ := filepath.Glob(filepath.Join(d, ".lit-print-*")); len(paths) != 0 {
				t.Fatal("staging retained", paths)
			}
		})
	}
}

func TestOwnedExportForwardsWarningLevelsOnce(t *testing.T) {
	d := t.TempDir()
	md, target := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf")
	writeRegressionFile(t, md, "中文")
	warnings := map[string]int{}
	p, _ := New(config.Default(), Callbacks{Log: func(level, msg string) {
		if level == "warn" {
			warnings[msg]++
		}
	}})
	p.printMarkdownFn = func(_ context.Context, _, _, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		if opts.OnLog == nil {
			t.Fatal("no structured log forwarding")
		}
		for _, s := range []string{"公式窄清洗提示", "原始HTML安全过滤", "临时文件清理异常"} {
			opts.OnLog("warn", s)
		}
		writeRegressionFile(t, staged, "complete PDF")
		return export.ExportReport{FormulaErrors: 2, FormulaErrorsKnown: true, Warnings: []string{"公式窄清洗提示", "原始HTML安全过滤", "临时文件清理异常"}}, nil
	}
	if _, err := p.ExportMD(context.Background(), md, target, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"公式窄清洗提示", "原始HTML安全过滤", "临时文件清理异常"} {
		if warnings[s] != 1 {
			t.Fatal("warning lost or duplicated", s, warnings)
		}
	}
	found := false
	for s, n := range warnings {
		if strings.Contains(s, "2条公式") && n == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("formula degradation summary missing", warnings)
	}
}
