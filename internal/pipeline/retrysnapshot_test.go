package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
)

func TestCreateAndExportRetrySnapshotExportTaskSurvivesMutations(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	fdir, err := fonts.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	fontBytes := []byte("ORIGINAL-CUSTOM-FONT-BYTES")
	fontPath := filepath.Join(fdir, "UserFont-1.ttf")
	if err := os.WriteFile(fontPath, fontBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts = []config.UserFont{{
			InternalName: "UserFont-1",
			DisplayName:  "Click Snapshot Font",
			FileName:     "UserFont-1.ttf",
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	origOut := filepath.Join(work, "orig-out")
	srcDir := filepath.Join(work, "src")
	imgDir := filepath.Join(srcDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origImg := []byte("PNG-ORIGINAL-IMAGE-DATA")
	imgPath := filepath.Join(imgDir, "fig1.png")
	if err := os.WriteFile(imgPath, origImg, 0o644); err != nil {
		t.Fatal(err)
	}
	origMD := "# 原始标题\n\n点击重导瞬间的内容。\n\n![图1](images/fig1.png)\n"
	srcMD := filepath.Join(srcDir, "paper_zh.md")
	if err := os.WriteFile(srcMD, []byte(origMD), 0o644); err != nil {
		t.Fatal(err)
	}

	snapDir := filepath.Join(work, "snap-1")
	snap, err := CreateRetrySnapshot(context.Background(), snapDir, "export", srcMD, origOut, "", "UserFont-1", "UserFont-1.ttf")
	if err != nil {
		t.Fatalf("CreateRetrySnapshot: %v", err)
	}

	// 排队期间：改写源 Markdown、删除原始图片、并从共享库与磁盘彻底删除原导入字体。
	if err := os.WriteFile(srcMD, []byte("# 被篡改后的标题\n\n不应被重导使用。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(imgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fontPath); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	plan, err := NewArchivePlan(origOut, srcMD)
	if err != nil {
		t.Fatal(err)
	}
	var gotMD, gotFontBytes, gotImgBytes string
	var gotEngine string
	var gotTwoCol bool
	p := &Pipeline{
		Cfg: config.Default(),
		OverrideExport: &EffectiveExportOptions{
			Engine:       export.EngineWebView2,
			FontPreset:   "custom",
			FontCSS:      `"Times New Roman", "SimSun", serif`,
			UserFont:     "UserFont-1",
			UserFontFile: "UserFont-1.ttf",
			TOC:          true,
			TwoColumn:    false,
			OutputDir:    origOut,
		},
		printMarkdownFn: func(_ context.Context, mdPath, renderDir, outPDF string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
			b, rerr := os.ReadFile(mdPath)
			if rerr != nil {
				return export.ExportReport{}, rerr
			}
			gotMD = string(b)
			ib, rerr := os.ReadFile(filepath.Join(renderDir, "images", "fig1.png"))
			if rerr != nil {
				return export.ExportReport{}, rerr
			}
			gotImgBytes = string(ib)
			fb, rerr := os.ReadFile(filepath.Join(opts.UserFontsDir, "UserFont-1.ttf"))
			if rerr != nil {
				return export.ExportReport{}, rerr
			}
			gotFontBytes = string(fb)
			gotEngine = opts.Engine
			gotTwoCol = opts.Render.TwoColumn
			if werr := os.WriteFile(outPDF, []byte("%PDF-1.4 mock\n"), 0o644); werr != nil {
				return export.ExportReport{}, werr
			}
			return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
		},
	}

	res, err := p.ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil {
		t.Fatalf("ExportRetrySnapshot failed: %v", err)
	}
	if gotEngine != export.EngineWebView2 || gotTwoCol {
		t.Fatalf("unexpected engine/twocol: engine=%q twoCol=%v", gotEngine, gotTwoCol)
	}
	if gotMD != origMD {
		t.Fatalf("rendered MD did not match click-time snapshot:\ngot:  %q\nwant: %q", gotMD, origMD)
	}
	if gotImgBytes != string(origImg) {
		t.Fatalf("rendered image did not match click-time snapshot: %q", gotImgBytes)
	}
	if gotFontBytes != string(fontBytes) {
		t.Fatalf("rendered font did not match click-time snapshot: %q", gotFontBytes)
	}
	if _, err := os.Stat(res.OutPDF); err != nil {
		t.Fatalf("expected published PDF at %s: %v", res.OutPDF, err)
	}
	// 快照目录生命周期由上层队列托管，ExportRetrySnapshot 本身不提前删除。
	if _, err := os.Stat(snapDir); err != nil {
		t.Fatalf("expected snapDir retained for queue ownership: %v", err)
	}
}

func TestArchiveRetrySnapshotIgnoresChangedTranslationSettings(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	work := t.TempDir()
	outDir := filepath.Join(work, "archive-root")
	srcMD := filepath.Join(work, "en_paper.md")
	enContent := "# English Title\n\nBody paragraph.\n"
	zhContent := "# 中文标题\n\n已翻译正文。\n"
	if err := os.WriteFile(srcMD, []byte(enContent), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := NewArchivePlan(outDir, srcMD)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.EnMDPath, []byte(enContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.ZhMDPath, []byte(zhContent), 0o644); err != nil {
		t.Fatal(err)
	}
	oldCfg := config.Default()
	oldCfg.Export.OutputDir = outDir
	oldCfg.LLM.Model = "old-model"
	oldCfg.Export.Bilingual = false

	srcHash, _ := fileHash(srcMD)
	enHash, _ := fileHash(plan.EnMDPath)
	zhHash, _ := fileHash(plan.ZhMDPath)
	meta := runMeta{
		Schema:               2,
		SourceHash:           srcHash,
		ConfigFingerprint:    (&Pipeline{Cfg: oldCfg}).runFingerprintInputs().fingerprint(),
		InputHash:            enHash,
		InputResources:       map[string]string{},
		TranslationHash:      zhHash,
		TranslationResources: map[string]string{},
		Complete:             true,
		Total:                5,
		Done:                 5,
		References:           1,
	}
	if err := writeRunMeta(context.Background(), metadataPath(plan.ZhMDPath, plan), meta); err != nil {
		t.Fatal(err)
	}

	// 用户后续更改了模型、规则、术语表与双语开关。
	newCfg := oldCfg.Clone()
	newCfg.LLM.Model = "brand-new-model"
	newCfg.Export.Bilingual = true
	newCfg.Glossary = []config.Term{{En: "qubit", Zh: "量子比特"}}

	if CanResumeArchivedExport(newCfg, srcMD) {
		t.Fatal("normal CanResumeArchivedExport should still detect changed translation settings")
	}
	if err := CanResumeArchivedExportForRetry(newCfg, srcMD, zhHash); err != nil {
		t.Fatalf("dedicated retry check should allow unchanged archive despite changed translation config: %v", err)
	}
	if err := CanResumeArchivedExportForRetry(newCfg, srcMD, "deadbeef"); err == nil || !strings.Contains(err.Error(), "不是原失败任务时的版本") {
		t.Fatalf("expected version mismatch error for wrong expectedZhHash, got %v", err)
	}

	snapDir := filepath.Join(work, "snap-arch")
	snap, err := CreateRetrySnapshot(context.Background(), snapDir, "md", srcMD, outDir, zhHash, "", "")
	if err != nil {
		t.Fatalf("CreateRetrySnapshot archive: %v", err)
	}
	if !snap.IsArchive || snap.Done != 5 || snap.Total != 5 || snap.References != 1 {
		t.Fatalf("unexpected archive snapshot metadata: %+v", snap)
	}

	// 点击后删除归档译文，快照仍能独立完成 WebView2 导出。
	_ = os.Remove(plan.ZhMDPath)
	var rendered string
	p := &Pipeline{
		Cfg: newCfg,
		OverrideExport: &EffectiveExportOptions{
			Engine:     export.EngineWebView2,
			FontPreset: "songti",
			FontCSS:    config.FontPresets()[1].CSSStack,
			TwoColumn:  false,
			OutputDir:  outDir,
		},
		printMarkdownFn: func(_ context.Context, mdPath, _, outPDF string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
			b, rerr := os.ReadFile(mdPath)
			if rerr != nil {
				return export.ExportReport{}, rerr
			}
			rendered = string(b)
			if werr := os.WriteFile(outPDF, []byte("%PDF-1.4 arch\n"), 0o644); werr != nil {
				return export.ExportReport{}, werr
			}
			return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
		},
	}
	res, err := p.ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil {
		t.Fatalf("ExportRetrySnapshot archive failed: %v", err)
	}
	if rendered != zhContent || res.Done != 5 || res.KeptReferences != 1 {
		t.Fatalf("unexpected rendered archive result: rendered=%q res=%+v", rendered, res)
	}
	// 删除原归档译文后，重导必须把快照持久化到独立子目录且不复活原 plan.ZhMDPath。
	if res.ZHMD == plan.ZhMDPath {
		t.Fatalf("deleted archive ZhMDPath should not be returned or resurrected, got %s", res.ZHMD)
	}
	if _, statErr := os.Stat(plan.ZhMDPath); !os.IsNotExist(statErr) {
		t.Fatalf("deleted plan.ZhMDPath should remain absent, statErr=%v", statErr)
	}
	persisted, rErr := os.ReadFile(res.ZHMD)
	if rErr != nil || string(persisted) != zhContent {
		t.Fatalf("persisted retry ZHMD mismatch: path=%s err=%v got=%q", res.ZHMD, rErr, string(persisted))
	}

	// 若原归档被较新译文覆盖，重导不得覆盖新版且需持久化旧快照到新子目录。
	newerZh := "# 新版译文\n"
	if err := os.WriteFile(plan.ZhMDPath, []byte(newerZh), 0o644); err != nil {
		t.Fatal(err)
	}
	resDrifted, err := p.ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil {
		t.Fatalf("drifted archive ExportRetrySnapshot failed: %v", err)
	}
	if resDrifted.ZHMD == plan.ZhMDPath || resDrifted.ZHMD == res.ZHMD {
		t.Fatalf("expected unique retry subdir for drifted archive, got %s", resDrifted.ZHMD)
	}
	if cur, _ := os.ReadFile(plan.ZhMDPath); string(cur) != newerZh {
		t.Fatalf("newer archive ZhMDPath overwritten: got %q", string(cur))
	}
	if got, rErr := os.ReadFile(resDrifted.ZHMD); rErr != nil || string(got) != zhContent {
		t.Fatalf("drifted persisted archive mismatch: err=%v got=%q", rErr, string(got))
	}

	// 若原归档与快照一致，直接复用 plan.ZhMDPath。
	if err := os.WriteFile(plan.ZhMDPath, []byte(zhContent), 0o644); err != nil {
		t.Fatal(err)
	}
	resSame, err := p.ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil || resSame.ZHMD != plan.ZhMDPath {
		t.Fatalf("matching archive ZhMDPath should be reused: res=%+v err=%v", resSame, err)
	}
}

func TestRetrySnapshotFontHashAndFileIdentityGuards(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	work := t.TempDir()
	srcMD := filepath.Join(work, "doc.md")
	_ = os.WriteFile(srcMD, []byte("# 标题\n\n正文。\n"), 0o644)

	fontsDir, err := fonts.Dir()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(fontsDir, 0o755)
	_ = os.WriteFile(filepath.Join(fontsDir, "UserFont-1-a.ttf"), []byte("font-bytes-a"), 0o644)
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts = []config.UserFont{{InternalName: "UserFont-1", DisplayName: "Demo", FileName: "UserFont-1-a.ttf"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := CreateRetrySnapshot(context.Background(), filepath.Join(work, "snap"), "export", srcMD, work, "", "UserFont-1", "UserFont-1-a.ttf")
	if err != nil {
		t.Fatalf("CreateRetrySnapshot: %v", err)
	}
	noHash := snap.Clone()
	noHash.FontHash = ""
	if err := noHash.Verify(context.Background()); err == nil || !strings.Contains(err.Error(), "哈希") {
		t.Fatalf("Verify must reject FontFile without FontHash, got %v", err)
	}

	plan, err := NewArchivePlan(filepath.Join(work, "out"), srcMD)
	if err != nil {
		t.Fatal(err)
	}
	for _, badFile := range []string{"", "UserFont-1-other.ttf"} {
		p := &Pipeline{
			Cfg: config.Default(),
			OverrideExport: &EffectiveExportOptions{
				Engine:       export.EngineWebView2,
				FontPreset:   "custom",
				UserFont:     "UserFont-1",
				UserFontFile: badFile,
				OutputDir:    filepath.Join(work, "out"),
			},
		}
		if _, err := p.ExportRetrySnapshot(context.Background(), snap, srcMD, plan); err == nil || !strings.Contains(err.Error(), "私有快照") {
			t.Fatalf("ExportRetrySnapshot with UserFontFile=%q must fail, got %v", badFile, err)
		}
	}
}

func TestPersistRetryArchiveMDAndCleanupIncompletePropagation(t *testing.T) {
	work := t.TempDir()
	outDir := filepath.Join(work, "out")
	srcMD := filepath.Join(work, "doc.md")
	origMD := "# V1\n\n![f](images/f.png)\n"
	if err := os.MkdirAll(filepath.Join(work, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "images", "f.png"), []byte("img-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcMD, []byte(origMD), 0o644); err != nil {
		t.Fatal(err)
	}

	snapDir := filepath.Join(work, "snap")
	snap, err := CreateRetrySnapshot(context.Background(), snapDir, "export", srcMD, outDir, "", "", "")
	if err != nil {
		t.Fatalf("CreateRetrySnapshot: %v", err)
	}
	plan, err := NewArchivePlan(outDir, srcMD)
	if err != nil {
		t.Fatal(err)
	}
	stubPrinter := func(_ context.Context, _, _, outPDF string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		if werr := os.WriteFile(outPDF, []byte("%PDF-1.4\n%%EOF\n"), 0o644); werr != nil {
			return export.ExportReport{}, werr
		}
		return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
	}
	newPipe := func(fn func(context.Context, string, string, string, export.MarkdownOptions, func(string)) (export.ExportReport, error)) *Pipeline {
		return &Pipeline{
			Cfg: config.Default(),
			OverrideExport: &EffectiveExportOptions{
				Engine:     export.EngineWebView2,
				FontPreset: "songti",
				FontCSS:    config.FontPresets()[1].CSSStack,
				OutputDir:  outDir,
			},
			printMarkdownFn: fn,
		}
	}

	// 1. 首次仅排版重导写入主目标；再次一致时直接复用主目标不建 retry-1。
	res1, err := newPipe(stubPrinter).ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil {
		t.Fatalf("first export failed: %v", err)
	}
	wantPrimary := filepath.Join(plan.ZhMDDir, filepath.Base(srcMD))
	if res1.ZHMD != wantPrimary {
		t.Fatalf("expected primary ZHMD %s, got %s", wantPrimary, res1.ZHMD)
	}
	res2, err := newPipe(stubPrinter).ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil || res2.ZHMD != wantPrimary {
		t.Fatalf("unchanged primary should be reused: res=%+v err=%v", res2, err)
	}
	if _, sErr := os.Stat(filepath.Join(plan.ZhMDDir, "retry-1")); !os.IsNotExist(sErr) {
		t.Fatalf("should not create retry-1 when primary already matches, stat=%v", sErr)
	}

	// 2. 主目标已被较新版本改写 -> 保留新版不动，旧快照落盘到 retry-1/。
	newerContent := "# V2 newer\n"
	if err := os.WriteFile(wantPrimary, []byte(newerContent), 0o644); err != nil {
		t.Fatal(err)
	}
	res3, err := newPipe(stubPrinter).ExportRetrySnapshot(context.Background(), snap, srcMD, plan)
	if err != nil {
		t.Fatalf("drifted export failed: %v", err)
	}
	if res3.ZHMD == wantPrimary {
		t.Fatalf("drifted export must not overwrite primary %s", wantPrimary)
	}
	gotNewer, _ := os.ReadFile(wantPrimary)
	if string(gotNewer) != newerContent {
		t.Fatalf("newer primary overwritten: got %q", string(gotNewer))
	}
	gotRetry, rErr := os.ReadFile(res3.ZHMD)
	if rErr != nil || string(gotRetry) != origMD {
		t.Fatalf("retry archived MD mismatch: path=%s err=%v got=%q", res3.ZHMD, rErr, string(gotRetry))
	}
	gotImg, iErr := os.ReadFile(filepath.Join(filepath.Dir(res3.ZHMD), "images", "f.png"))
	if iErr != nil || string(gotImg) != "img-v1" {
		t.Fatalf("retry archived image mismatch: err=%v got=%q", iErr, string(gotImg))
	}

	// 3. report.CleanupIncomplete 必须合入 p.CleanupIncomplete（即使返回非 ErrCleanup 错误）。
	pCleanup := newPipe(func(_ context.Context, _, _, _ string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		return export.ExportReport{
			Engine:            opts.Engine,
			CleanupIncomplete: true,
		}, &export.TypstError{Category: "compile_timeout", Message: "boom", AllowManualRetry: true}
	})
	if _, err := pCleanup.ExportRetrySnapshot(context.Background(), snap, srcMD, plan); err == nil {
		t.Fatal("expected error from failing printer")
	}
	if !pCleanup.CleanupIncomplete {
		t.Fatal("expected report.CleanupIncomplete to propagate into Pipeline.CleanupIncomplete")
	}
}

func TestOverrideExportBlankFontCSSWithUserFont(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	fdir, err := fonts.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "uf1.ttf"), []byte("UF1-BYTES"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts = []config.UserFont{{
			InternalName: "UF1",
			DisplayName:  "UF1 Display",
			FileName:     "uf1.ttf",
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	outDir := filepath.Join(work, "out")
	srcMD := filepath.Join(work, "doc.md")
	if err := os.WriteFile(srcMD, []byte("# Title\n\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := CreateRetrySnapshot(context.Background(), filepath.Join(work, "snap"), "export", srcMD, outDir, "", "UF1", "uf1.ttf")
	if err != nil {
		t.Fatalf("CreateRetrySnapshot: %v", err)
	}
	plan, err := NewArchivePlan(outDir, srcMD)
	if err != nil {
		t.Fatal(err)
	}

	var gotCSS string
	p := &Pipeline{
		Cfg: &config.Config{},
		OverrideExport: &EffectiveExportOptions{
			Engine:       export.EngineWebView2,
			FontPreset:   "songti",
			FontCSS:      "   ",
			UserFont:     "UF1",
			UserFontFile: "uf1.ttf",
			OutputDir:    outDir,
		},
		printMarkdownFn: func(_ context.Context, _, _, outPDF string, opts export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
			gotCSS = opts.Render.FontCSS
			if werr := os.WriteFile(outPDF, []byte("%PDF-1.4\n"), 0o644); werr != nil {
				return export.ExportReport{}, werr
			}
			return export.ExportReport{Engine: opts.Engine, FormulaErrorsKnown: true}, nil
		},
	}
	if _, err := p.ExportRetrySnapshot(context.Background(), snap, srcMD, plan); err != nil {
		t.Fatalf("ExportRetrySnapshot failed: %v", err)
	}
	wantCSS := `"UF1", "Times New Roman", "SimSun", serif`
	if gotCSS != wantCSS {
		t.Fatalf("got Render.FontCSS=%q, want %q", gotCSS, wantCSS)
	}
}
