package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
)

func TestBatchDP22PipelineFormulaStatusConsistency(t *testing.T) {
	cases := []struct {
		name      string
		rep       export.ExportReport
		wantSub   string
		forbidSub string
	}{
		{
			name:      "clean_zero",
			rep:       export.ExportReport{Engine: export.EngineTypst, FormulaErrors: 0, FormulaErrorsKnown: true},
			forbidSub: "条公式",
		},
		{
			name:      "red_only_webview2",
			rep:       export.ExportReport{Engine: export.EngineWebView2, FormulaErrors: 2, FormulaErrorsKnown: true},
			wantSub:   "有2条公式显示错误提示",
			forbidSub: "保留源码",
		},
		{
			name: "typst_mixed_subset_not_added",
			rep: export.ExportReport{
				Engine:             export.EngineTypst,
				FormulaErrors:      5,
				FormulaErrorsKnown: true,
				Typst:              &export.TypstReport{FormulaFallbacks: 3},
			},
			wantSub:   "有5条公式显示错误提示（其中3条保留源码）",
			forbidSub: "8条",
		},
		{
			name:      "unknown_stats_legacy",
			rep:       export.ExportReport{Engine: export.EngineLegacy, FormulaErrors: 0, FormulaErrorsKnown: false},
			wantSub:   "未返回完整公式错误统计",
			forbidSub: "有0条公式",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			md := filepath.Join(dir, "sample.md")
			target := filepath.Join(dir, "sample.pdf")
			writeRegressionFile(t, md, "中文正文")
			var warns []string
			p, err := New(config.Default(), Callbacks{Log: func(level, msg string) {
				if level == "warn" {
					warns = append(warns, msg)
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			rep := tc.rep
			p.printMarkdownFn = func(_ context.Context, _, _, staged string, _ export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
				writeRegressionFile(t, staged, "%PDF-1.4\n%%EOF\n")
				return rep, nil
			}
			if _, err := p.ExportMD(context.Background(), md, target, nil, nil); err != nil {
				t.Fatalf("ExportMD failed: %v", err)
			}
			joined := strings.Join(warns, "\n")
			if tc.wantSub != "" && !strings.Contains(joined, tc.wantSub) {
				t.Fatalf("expected warning containing %q, got:\n%s", tc.wantSub, joined)
			}
			if tc.forbidSub != "" && strings.Contains(joined, tc.forbidSub) {
				t.Fatalf("forbidden substring %q found in warnings:\n%s", tc.forbidSub, joined)
			}
			if p.LastExportReport == nil || p.LastExportReport.FormulaErrors != rep.FormulaErrors || p.LastExportReport.FormulaErrorsKnown != rep.FormulaErrorsKnown {
				t.Fatalf("LastExportReport mismatch: %+v vs %+v", p.LastExportReport, rep)
			}
		})
	}
}
