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
	"literature-translation/internal/fonts"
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

func TestOwnedExportTypstCheckAndSnapshotIsolation(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())

	cfg := config.Default()
	cfg.Export.Engine = export.EngineTypst

	// 1. 没有可用的 typst.exe 时，Check() 必须明确失败且不得回退到 WebView2。
	t.Run("missing-typst-bin", func(t *testing.T) {
		t.Setenv("LIT_TYPST_BIN", "")
		t.Setenv("TYPST_BIN", "")
		t.Setenv("PATH", t.TempDir())
		p, err := New(cfg, Callbacks{})
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		if chkErr := p.Check(); chkErr == nil || !strings.Contains(chkErr.Error(), "自研引擎预检失败") {
			t.Fatalf("expected typst preflight failure when bin missing, got %v", chkErr)
		}
	})

	// 2. 若本机或环境有合法 Typst，Check() 通过（英文 runner 缺 SimSun 且非 strict 时改用隔离 custom arial.ttf 实跑）。
	if bin := os.Getenv("TYPST_BIN"); bin != "" {
		t.Run("valid-typst-bin", func(t *testing.T) {
			t.Setenv("APPDATA", t.TempDir())
			t.Setenv("LIT_TYPST_BIN", bin)
			chkCfg := cfg
			strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
			var te *export.TypstError
			if preErr := export.CheckTypstAvailable(context.Background(), "songti", "", ""); preErr != nil {
				if strict || !errors.As(preErr, &te) || te.Category != "missing_primary_font" {
					t.Fatalf("CheckTypstAvailable(songti) failed unexpectedly: %v", preErr)
				}
				arial := filepath.Join(os.Getenv("WINDIR"), "Fonts", "arial.ttf")
				if _, statErr := os.Stat(arial); statErr != nil {
					t.Skipf("系统缺少 SimSun 与 arial.ttf，跳过真实 Check(): %v", preErr)
				}
				uf, addErr := fonts.Add(arial)
				if addErr != nil {
					t.Fatalf("import fallback arial.ttf failed: %v", addErr)
				}
				chkCfg.UserFonts = []config.UserFont{uf}
				chkCfg.Export.FontPresetTypst = "custom"
				chkCfg.Export.UserFontTypst = uf.InternalName
			}
			p, err := New(chkCfg, Callbacks{})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			if chkErr := p.Check(); chkErr != nil {
				t.Fatalf("Check with real typst bin failed: %v", chkErr)
			}
		})
	}

	// 验证任务选项快照：PrepareTask 后修改磁盘配置，已启动任务仍沿用原 Engine 与 TypstPreset。
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	taskP, err := New(cfg, Callbacks{})
	if err != nil {
		t.Fatal(err)
	}
	if err := taskP.PrepareTask(true); err != nil {
		t.Fatal(err)
	}
	defer taskP.Close()
	if _, err := config.Update(func(next *config.Config) error {
		next.Export.Engine = export.EngineWebView2
		next.Export.FontPreset = "heiti"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	d := t.TempDir()
	md, target := filepath.Join(d, "paper.md"), filepath.Join(d, "result.pdf")
	writeRegressionFile(t, md, "中文正文")
	taskP.printMarkdownFn = func(_ context.Context, _, _, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		if opts.Engine != export.EngineTypst || opts.Typst == nil || opts.Typst.FontPreset != "songti" {
			t.Fatalf("task snapshot mutated by subsequent config save: opts=%+v typst=%+v", opts, opts.Typst)
		}
		writeRegressionFile(t, staged, "complete PDF")
		return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
	}
	if _, err := taskP.ExportMD(context.Background(), md, target, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTypstSlotFontSnapshotTwoColumnAndOverrideIsolation(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	source := filepath.Join(os.Getenv("WINDIR"), "Fonts", "simhei.ttf")
	if _, err := os.Stat(source); err != nil {
		t.Skip("系统无 simhei.ttf，跳过")
	}

	// 1. WebView2 槽位保持 heiti（自定义基础栈），Typst 槽位选导入字体 UserFont-1。
	uf, err := fonts.Add(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.Update(func(c *config.Config) error {
		c.Export.Engine = export.EngineTypst
		c.Export.TwoColumn = true
		c.Export.FontPreset = "heiti"
		c.Export.Font = `"MyWebView2Base", serif`
		c.Export.FontPresetTypst = "custom"
		c.Export.UserFontTypst = uf.InternalName
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var warns []string
	p, _ := New(config.Default(), Callbacks{Log: func(level, msg string) {
		if level == "warn" {
			warns = append(warns, msg)
		}
	}})
	if err := p.PrepareTask(true); err != nil {
		t.Fatalf("PrepareTask for typst custom slot failed: %v", err)
	}
	defer p.Close()
	if _, err := os.Stat(filepath.Join(p.fontsDir, uf.FileName)); err != nil {
		t.Fatalf("typst custom font file was not snapshotted: %v", err)
	}

	// 运行中删除共享字体，当前任务仍保有副本且不受影响。
	if err := fonts.UnregisterChecked(uf.InternalName, uf.FileName); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.fontsDir, uf.FileName)); err != nil {
		t.Fatalf("snapshot lost after Unregister: %v", err)
	}

	// Typst 下显式 twoCol=true 拒绝；twoCol=false 通过且不告警；twoCol=nil 沿用配置默认 -> 单栏+告警且不改配置。
	d := t.TempDir()
	md := filepath.Join(d, "doc.md")
	writeRegressionFile(t, md, "# 标题\n\n正文。")
	p.printMarkdownFn = func(_ context.Context, _, _, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		if opts.Render.TwoColumn {
			t.Fatal("Typst worker received TwoColumn=true")
		}
		if opts.Typst == nil || opts.Typst.FontPreset != "custom" || opts.Typst.CustomFontFile != uf.FileName {
			t.Fatalf("unexpected TypstOptions: %+v", opts.Typst)
		}
		writeRegressionFile(t, staged, "PDF")
		return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true, Typst: &export.TypstReport{SmallFormulasKnown: true}}, nil
	}

	tr := true
	if _, err := p.ExportMD(context.Background(), md, filepath.Join(d, "bad.pdf"), nil, &tr); err == nil {
		t.Fatal("explicit twoCol=true under typst must fail")
	}
	fa := false
	warns = nil
	if _, err := p.ExportMD(context.Background(), md, filepath.Join(d, "explicit_false.pdf"), nil, &fa); err != nil {
		t.Fatalf("explicit twoCol=false under typst failed: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("explicit twoCol=false should not warn, got %v", warns)
	}
	if _, err := p.ExportMD(context.Background(), md, filepath.Join(d, "default_single.pdf"), nil, nil); err != nil {
		t.Fatalf("default twoCol=nil under typst failed: %v", err)
	}
	if !strings.Contains(strings.Join(warns, "|"), "自研（Typst）暂不支持双栏") {
		t.Fatalf("expected single-column warning when config two_column=true, got %v", warns)
	}
	if !p.Cfg.Export.TwoColumn {
		t.Fatal("export must not mutate saved config TwoColumn")
	}
	if p.LastExportOptions == nil || p.LastExportOptions.TwoColumn || p.LastExportOptions.FontCSS != `"Times New Roman", "SimSun", serif` {
		t.Fatalf("unexpected LastExportOptions: %+v", p.LastExportOptions)
	}

	// 2. 原导入字体已删除时 CreateRetrySnapshot 明确失败；
	// 同编号重新导入新字体（不同物理文件名）时仍因身份不符明确失败；
	// 用新字体身份建立快照后，ExportRetrySnapshot 沿用原 Typst 回退栈且不借用 WebView2 槽位的 MyWebView2Base。
	if _, err := CreateRetrySnapshot(context.Background(), filepath.Join(d, "snap-deleted"), "export", md, d, "", uf.InternalName, uf.FileName); err == nil {
		t.Fatal("CreateRetrySnapshot must fail after original font deleted")
	}
	ufReused, err := fonts.Add(source)
	if err != nil {
		t.Fatal(err)
	}
	if ufReused.InternalName != uf.InternalName || ufReused.FileName == uf.FileName {
		t.Fatalf("expected reused InternalName with new FileName: old=%+v new=%+v", uf, ufReused)
	}
	if _, err := CreateRetrySnapshot(context.Background(), filepath.Join(d, "snap-reused"), "export", md, d, "", uf.InternalName, uf.FileName); err == nil {
		t.Fatal("CreateRetrySnapshot must reject reused InternalName with different FileName")
	}

	// 验证基于快照的 WebView2 重导不借用 WebView2 槽位基础栈，也不启用双栏，且在共享字体随后被删时仍可导出。
	snap, err := CreateRetrySnapshot(context.Background(), filepath.Join(d, "snap-valid"), "export", md, d, "", ufReused.InternalName, ufReused.FileName)
	if err != nil {
		t.Fatalf("CreateRetrySnapshot valid identity failed: %v", err)
	}
	if err := fonts.UnregisterChecked(ufReused.InternalName, ufReused.FileName); err != nil {
		t.Fatal(err)
	}
	retryP, _ := New(p.Cfg.Clone(), Callbacks{})
	defer retryP.Close()
	ov := *p.LastExportOptions
	ov.Engine = export.EngineWebView2
	ov.UserFont = ufReused.InternalName
	ov.UserFontFile = ufReused.FileName
	retryP.OverrideExport = &ov
	var capturedOpts export.MarkdownOptions
	retryP.printMarkdownFn = func(_ context.Context, _, _, staged string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		capturedOpts = opts
		writeRegressionFile(t, staged, "PDF")
		return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
	}
	plan, err := NewArchivePlan(filepath.Join(d, "retry-out"), md)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := retryP.ExportRetrySnapshot(context.Background(), snap, md, plan); err != nil {
		t.Fatalf("ExportRetrySnapshot webview2 retry failed: %v", err)
	}
	if capturedOpts.Engine != export.EngineWebView2 || capturedOpts.Render.TwoColumn {
		t.Fatalf("unexpected retry opts: %+v", capturedOpts)
	}
	if strings.Contains(capturedOpts.Render.FontCSS, "MyWebView2Base") || !strings.Contains(capturedOpts.Render.FontCSS, `"Times New Roman", "SimSun", serif`) {
		t.Fatalf("retry used WebView2 slot stack or lost Typst fallback: %q", capturedOpts.Render.FontCSS)
	}
	if !strings.Contains(capturedOpts.Render.UserFontCSS, ufReused.FileName) {
		t.Fatalf("retry missing @font-face for original font: %q", capturedOpts.Render.UserFontCSS)
	}
}
