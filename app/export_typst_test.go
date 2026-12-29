package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
	"literature-translation/internal/pipeline"
)

// TestFontPresetsParityWithFrontendJS 核对 Go config.FontPresets() 与前端 main.js FONT_PRESETS
// 的键集合、顺序、展示名、CSS 字体栈与 Typst 可选标记逐项完全一致。
func TestFontPresetsParityWithFrontendJS(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "frontend", "dist", "main.js"))
	if err != nil {
		t.Fatalf("read main.js: %v", err)
	}
	blockRe := regexp.MustCompile(`(?s)const FONT_PRESETS\s*=\s*\{(.*?)\n\};`)
	bm := blockRe.FindSubmatch(raw)
	if bm == nil {
		t.Fatal("FONT_PRESETS block not found in frontend/dist/main.js")
	}
	entryRe := regexp.MustCompile(`(?m)^\s*([a-z0-9_]+)\s*:\s*\{\s*label:\s*"([^"]+)",\s*stack:\s*'([^']+)',\s*typst:\s*(true|false)\s*\},?\s*$`)
	matches := entryRe.FindAllSubmatch(bm[1], -1)
	want := config.FontPresets()
	if len(matches) != len(want) {
		t.Fatalf("FONT_PRESETS count = %d, want %d (raw block:\n%s)", len(matches), len(want), string(bm[1]))
	}
	for i, w := range want {
		key := string(matches[i][1])
		label := string(matches[i][2])
		stack := string(matches[i][3])
		allowTypst := string(matches[i][4]) == "true"
		if key != w.Key {
			t.Errorf("preset[%d].key = %q, want %q", i, key, w.Key)
		}
		if label != w.Label {
			t.Errorf("preset[%s].label = %q, want %q", key, label, w.Label)
		}
		if stack != w.CSSStack {
			t.Errorf("preset[%s].stack = %q, want %q", key, stack, w.CSSStack)
		}
		if allowTypst != w.AllowTypst {
			t.Errorf("preset[%s].typst = %v, want %v", key, allowTypst, w.AllowTypst)
		}
	}
	if strings.Contains(string(bm[1]), "yahei") {
		t.Errorf("FONT_PRESETS must not expose deprecated yahei preset")
	}
}

// TestWailsBindingsConsistency 核对 App 新增导出方法与 frontend/wailsjs/go/ 声明、分发桩和模型字段同步。
func TestWailsBindingsConsistency(t *testing.T) {
	dtsRaw, err := os.ReadFile(filepath.Join("..", "frontend", "wailsjs", "go", "app", "App.d.ts"))
	if err != nil {
		t.Fatalf("read App.d.ts: %v", err)
	}
	jsRaw, err := os.ReadFile(filepath.Join("..", "frontend", "wailsjs", "go", "app", "App.js"))
	if err != nil {
		t.Fatalf("read App.js: %v", err)
	}
	modelsRaw, err := os.ReadFile(filepath.Join("..", "frontend", "wailsjs", "go", "models.ts"))
	if err != nil {
		t.Fatalf("read models.ts: %v", err)
	}
	dts, js, models := string(dtsRaw), string(jsRaw), string(modelsRaw)

	appType := reflect.TypeOf(&App{})
	for _, spec := range []struct {
		name   string
		params int
	}{
		{"CheckTypstStatus", 0},
		{"FontRemoveChecked", 2},
		{"QueueRetryWithWebView2", 1},
		{"SetFontPresetForEngine", 4},
		{"StockRulePresets", 0},
	} {
		m, ok := appType.MethodByName(spec.name)
		if !ok {
			t.Fatalf("App missing exported method %s", spec.name)
		}
		// m.Type.NumIn() includes receiver *App
		if got := m.Type.NumIn() - 1; got != spec.params {
			t.Errorf("App.%s param count = %d, want %d", spec.name, got, spec.params)
		}
		if !strings.Contains(dts, "export function "+spec.name+"(") {
			t.Errorf("App.d.ts missing export function %s", spec.name)
		}
		wantDispatch := "window['go']['app']['App']['" + spec.name + "']("
		if !strings.Contains(js, "export function "+spec.name+"(") || !strings.Contains(js, wantDispatch) {
			t.Errorf("App.js missing wrapper/dispatch for %s", spec.name)
		}
	}

	for _, field := range []string{
		"font_preset_typst", "user_font_typst", "typst_formula_fallback",
		"export_engine", "export_report", "export_options",
		"can_retry_webview2", "retry_webview2_why",
		"retried_to_task_id", "retry_from_task_id",
		"retry_override", "retry_only_export", "retry_snapshot",
		"stock_version", "glossary_version",
	} {
		if !strings.Contains(models, field) {
			t.Errorf("models.ts missing field %q", field)
		}
	}
}

func TestExportFontMethodsRespectConfigBlocked(t *testing.T) {
	a := settingsApp(t)
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	a.webview2AvailableFn = func() bool { return true }
	a.configBlocked.Store(true)

	if _, err := a.SetFontPresetForEngine("typst", "heiti", "", ""); err == nil || !strings.Contains(err.Error(), "恢复配置") {
		t.Fatalf("SetFontPresetForEngine should reject when blocked, got %v", err)
	}
	if _, err := a.FontRemoveChecked("UserFont1", "UserFont1.ttf"); err == nil || !strings.Contains(err.Error(), "恢复配置") {
		t.Fatalf("FontRemoveChecked should reject when blocked, got %v", err)
	}
	if _, err := a.QueueRetryWithWebView2("T1"); err == nil || !strings.Contains(err.Error(), "恢复配置") {
		t.Fatalf("QueueRetryWithWebView2 should reject when blocked, got %v", err)
	}
}

func TestAppFontDualSlotAndIdentityChecks(t *testing.T) {
	a := settingsApp(t)
	// 写入一个假的已注册字体记录及对应物理文件，隔离在临时 APPDATA 中。
	fdir, err := fonts.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, "UserFont1_v1.ttf"), []byte("dummy-ttf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts = append(c.UserFonts, config.UserFont{
			InternalName: "UserFont1",
			DisplayName:  "Demo Serif",
			FileName:     "UserFont1_v1.ttf",
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 双槽独立切换：Typst 选 UserFont1，WebView2 选 heiti。
	cfg, err := a.SetFontPresetForEngine("typst", "custom", "UserFont1", "UserFont1_v1.ttf")
	if err != nil {
		t.Fatalf("set typst custom font: %v", err)
	}
	if cfg.Export.FontPresetTypst != "custom" || cfg.Export.UserFontTypst != "UserFont1" {
		t.Fatalf("unexpected typst slot: %+v", cfg.Export)
	}
	if cfg.Export.FontPreset != "lxgw" || cfg.Export.UserFont != "" {
		t.Fatalf("webview2 slot should remain untouched: %+v", cfg.Export)
	}

	// 同编号文件身份不匹配时拒绝切换与删除。
	if _, err := a.SetFontPresetForEngine("webview2", "custom", "UserFont1", "UserFont1_OLD.ttf"); err == nil {
		t.Fatal("expected identity mismatch error on SetFontPresetForEngine")
	}
	if _, err := a.FontRemoveChecked("UserFont1", "UserFont1_OLD.ttf"); err == nil {
		t.Fatal("expected identity mismatch error on FontRemoveChecked")
	}
	// 删除不存在的字体不得被静默吞错。
	if _, err := a.FontRemoveChecked("UserFont999", ""); err == nil {
		t.Fatal("expected error when removing missing font")
	}

	// 两槽共同引用 UserFont1 后执行删除，验证双槽原子复位。
	if _, err := a.SetFontPresetForEngine("webview2", "custom", "UserFont1", "UserFont1_v1.ttf"); err != nil {
		t.Fatalf("set webview2 custom font: %v", err)
	}
	after, err := a.FontRemoveChecked("UserFont1", "UserFont1_v1.ttf")
	if err != nil {
		t.Fatalf("FontRemoveChecked failed: %v", err)
	}
	if len(after.UserFonts) != 0 {
		t.Fatalf("expected user_fonts empty, got %+v", after.UserFonts)
	}
	if after.Export.FontPreset != "lxgw" || after.Export.UserFont != "" {
		t.Fatalf("webview2 slot not reset to lxgw: %+v", after.Export)
	}
	if after.Export.FontPresetTypst != "songti" || after.Export.UserFontTypst != "" {
		t.Fatalf("typst slot not reset to songti: %+v", after.Export)
	}
}

func TestQueueRetryWithWebView2SixConditionsAndCrossCases(t *testing.T) {
	a := settingsApp(t)
	a.queueCtx, a.queueCancel = context.WithCancel(context.Background())
	t.Cleanup(a.queueCancel)
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	a.webview2AvailableFn = func() bool { return true }

	tmpDir := t.TempDir()
	origOutDir := filepath.Join(tmpDir, "orig-out")
	newOutDir := filepath.Join(tmpDir, "new-out")
	srcMD := filepath.Join(tmpDir, "paper_zh.md")
	if err := os.WriteFile(srcMD, []byte("# 标题\n\n正文内容。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fdir, err := fonts.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fdir, 0o755); err != nil {
		t.Fatal(err)
	}
	fontPath := filepath.Join(fdir, "UserFont1_a.ttf")
	if err := os.WriteFile(fontPath, []byte("font-a"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 全局配置故意设为：WebView2 槽=heiti、双栏=true、新归档目录=newOutDir、含敏感密钥。
	secretKey := "sk-must-not-leak-into-retry-opts"
	secretToken := "mineru-token-must-not-leak"
	if _, err := config.Update(func(c *config.Config) error {
		c.LLM.APIKey = secretKey
		c.MinerU.Token = secretToken
		c.Export.Engine = export.EngineTypst
		c.Export.FontPreset = "heiti"
		c.Export.TwoColumn = true
		c.Export.TOC = false
		c.Export.OutputDir = newOutDir
		c.UserFonts = []config.UserFont{{
			InternalName: "UserFont1",
			DisplayName:  "Paper Custom",
			FileName:     "UserFont1_a.ttf",
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	latest, err := a.latestConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfgBeforeJSON, _ := json.Marshal(latest)

	typstCustomStack := `"Times New Roman", "SimSun", serif`
	failedTask := Task{
		ID:           "T-fail-1",
		Code:         "P001",
		Kind:         "export",
		Mode:         "export",
		SourceLang:   "zh",
		SourcePath:   srcMD,
		WorkDir:      filepath.Join(origOutDir, "paper_zh"),
		Status:       StatusFailed,
		Stage:        "排版中",
		Err:          "公式超出宽度",
		ExportEngine: export.EngineTypst,
		ExportReport: &export.ExportReport{
			Engine: export.EngineTypst,
			Typst:  &export.TypstReport{ErrorCategory: "formula_unsupported", AllowManualRetry: true},
		},
		ExportOptions: &pipeline.EffectiveExportOptions{
			Engine:          export.EngineTypst,
			FontPreset:      "custom",
			FontCSS:         typstCustomStack,
			UserFont:        "UserFont1",
			UserFontFile:    "UserFont1_a.ttf",
			UserFontDisplay: "Paper Custom",
			TOC:             true,
			TwoColumn:       false,
			EnBg:            "sand",
			ZhBg:            "paper",
			OutputDir:       origOutDir,
		},
		CanRetryWebView2: true,
	}
	ineligibleTask := Task{
		ID:               "T-fail-cleanup",
		Code:             "P002",
		Kind:             "export",
		SourcePath:       srcMD,
		Status:           StatusFailed,
		Stage:            "排版中",
		ExportEngine:     export.EngineTypst,
		ExportOptions:    failedTask.ExportOptions,
		CanRetryWebView2: false,
		RetryWebView2Why: "上次导出清理未完成，暂不允许自动/一键重导",
	}
	a.queue.setTasks([]Task{failedTask, ineligibleTask})

	// 条件 6：WebView2 不可用时明确失败，不回退 legacy。
	a.webview2AvailableFn = func() bool { return false }
	if _, err := a.QueueRetryWithWebView2("T-fail-1"); err == nil || !strings.Contains(err.Error(), "WebView2") {
		t.Fatalf("expected WebView2 unavailable error, got %v", err)
	}
	a.webview2AvailableFn = func() bool { return true }

	// 清理异常/不可重导任务被拒绝并透出原因。
	if _, err := a.QueueRetryWithWebView2("T-fail-cleanup"); err == nil || !strings.Contains(err.Error(), "清理未完成") {
		t.Fatalf("expected cleanup refusal, got %v", err)
	}

	// 同编号字体被替换为另一文件时明确失败。
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts[0].FileName = "UserFont1_b.ttf"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.QueueRetryWithWebView2("T-fail-1"); err == nil || !strings.Contains(err.Error(), "替换为另一文件") {
		t.Fatalf("expected replaced font error, got %v", err)
	}

	// 原导入字体物理文件缺失时明确失败。
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts[0].FileName = "UserFont1_a.ttf"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(fontPath)
	if _, err := a.QueueRetryWithWebView2("T-fail-1"); err == nil || !strings.Contains(err.Error(), "缺失") {
		t.Fatalf("expected missing font file error, got %v", err)
	}
	if err := os.WriteFile(fontPath, []byte("font-a"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 并发防重：并发 5 次点击仅允许派生 1 条新任务。
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created []Task
		errs    []error
	)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tk, rerr := a.QueueRetryWithWebView2("T-fail-1")
			mu.Lock()
			defer mu.Unlock()
			if rerr != nil {
				errs = append(errs, rerr)
			} else {
				created = append(created, tk)
			}
		}()
	}
	wg.Wait()
	if len(created) != 1 || len(errs) != 4 {
		t.Fatalf("concurrent retry got created=%d errs=%d (%v)", len(created), len(errs), errs)
	}

	// 沿用原失败任务有效选项（custom+SimSun 回退栈、单栏 false、原 OutputDir、TOC/配色），
	// 不借用当前 WebView2 槽位（heiti），不改动全局配置，且零密钥泄露。
	nt := created[0]
	if nt.ID == failedTask.ID || nt.RetryFromTaskID != failedTask.ID || !nt.RetryOnlyExport || nt.RetryOverride == nil {
		t.Fatalf("unexpected derived task header: %+v", nt)
	}
	ov := nt.RetryOverride
	if ov.Engine != export.EngineWebView2 || ov.FontCSS != typstCustomStack || ov.UserFont != "UserFont1" ||
		ov.UserFontFile != "UserFont1_a.ttf" || ov.TwoColumn || !ov.TOC || ov.EnBg != "sand" || ov.OutputDir != origOutDir {
		t.Fatalf("unexpected retry override: %+v", ov)
	}
	if strings.Contains(ov.FontCSS, "SimHei") {
		t.Fatalf("retry override must not borrow WebView2 heiti slot: %s", ov.FontCSS)
	}
	ntJSON, _ := json.Marshal(nt)
	if strings.Contains(string(ntJSON), secretKey) || strings.Contains(string(ntJSON), secretToken) {
		t.Fatal("derived task JSON leaked API credentials")
	}

	// 原失败任务记录仍保留且记录了 RetriedToTaskID。
	var origAfter *Task
	for _, item := range a.queue.List() {
		if item.ID == failedTask.ID {
			cp := item
			origAfter = &cp
		}
	}
	if origAfter == nil || origAfter.Status != StatusFailed || origAfter.RetriedToTaskID != nt.ID {
		t.Fatalf("original failed task altered unexpectedly: %+v", origAfter)
	}

	// 全局配置未被改写。
	afterCfg, err := a.latestConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfgAfterJSON, _ := json.Marshal(afterCfg)
	if string(cfgAfterJSON) != string(cfgBeforeJSON) {
		t.Fatalf("global config mutated by QueueRetryWithWebView2:\nbefore=%s\nafter=%s", cfgBeforeJSON, cfgAfterJSON)
	}

	// validateQueuedTask 对专用重导任务（即使 pdf/md 且无 API 凭据）放行。
	emptyCredCfg := config.Default()
	mdRetryTask := Task{
		ID:              "T-md-retry",
		Code:            "P003",
		Kind:            "md",
		SourcePath:      srcMD,
		Status:          StatusPending,
		RetryOnlyExport: true,
		RetryOverride: &pipeline.EffectiveExportOptions{
			Engine:     export.EngineWebView2,
			FontPreset: "songti",
			FontCSS:    config.FontPresets()[1].CSSStack,
			TwoColumn:  false,
			OutputDir:  origOutDir,
		},
		RetrySnapshot: &pipeline.RetrySnapshot{
			Dir: filepath.Join(filepath.Dir(origOutDir), "missing-snap"),
		},
	}
	if err := validateQueuedTask(mdRetryTask, emptyCredCfg); err != nil {
		t.Fatalf("dedicated retry should skip API credential check, got %v", err)
	}

	// 交叉用例：已翻译任务缺失完整归档译文时，runTask 必须直接失败，严禁回落重触发解析/翻译。
	a.cfg.Store(emptyCredCfg)
	a.queue.setTasks([]Task{mdRetryTask})
	a.queue.mu.Lock()
	a.queue.current = a.queue.tasks[0]
	a.queue.mu.Unlock()
	runErr := a.runTask(a.queue.tasks[0])
	if runErr == nil || !strings.Contains(runErr.Error(), "不会重新触发解析和翻译") {
		t.Fatalf("expected dedicated md retry without archive to refuse fallback to translation, got %v", runErr)
	}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// TestDedicatedRetryNormalRetryPreservesConstraints 验证：专用 WebView2 重导任务失败后，
// 用户点击普通「重试」仍保留锁定引擎、有效选项、仅导出标记与点击时快照，绝不切回 Typst 或触发翻译。
func TestDedicatedRetryNormalRetryPreservesConstraints(t *testing.T) {
	a := settingsApp(t)
	a.queueCtx, a.queueCancel = context.WithCancel(context.Background())
	t.Cleanup(a.queueCancel)
	a.queue = NewTaskQueue(func(*Task) error { return nil })

	tmp := t.TempDir()
	origOut := filepath.Join(tmp, "orig-out")
	otherOut := filepath.Join(tmp, "other-out")
	srcMD := filepath.Join(tmp, "doc.md")
	_ = os.WriteFile(srcMD, []byte("# Title\n\nBody.\n"), 0o644)

	snapDir := filepath.Join(retrySnapshotsRoot(), "retry-keep-1")
	_ = os.MkdirAll(snapDir, 0o755)
	snapMD := filepath.Join(snapDir, "doc.md")
	snapData := []byte("# Snapshot Title\n\nSnapshot body.\n")
	_ = os.WriteFile(snapMD, snapData, 0o644)

	origSnap := &pipeline.RetrySnapshot{
		Dir:       snapDir,
		MDPath:    snapMD,
		MDHash:    sha256Hex(snapData),
		Resources: map[string]string{},
		IsArchive: true,
		Total:     3,
		Done:      3,
	}
	failedDerived := Task{
		ID:              "T-derived-1",
		Code:            "R001",
		Kind:            "md",
		SourcePath:      srcMD,
		WorkDir:         filepath.Join(origOut, "doc"),
		Status:          StatusFailed,
		Stage:           string(StatusRendering),
		Err:             "模拟上次 WebView2 瞬时失败",
		ExportEngine:    export.EngineWebView2,
		RetryFromTaskID: "T-orig-typst",
		RetryOnlyExport: true,
		RetryOverride: &pipeline.EffectiveExportOptions{
			Engine:     export.EngineWebView2,
			FontPreset: "songti",
			FontCSS:    config.FontPresets()[1].CSSStack,
			TOC:        true,
			TwoColumn:  false,
			EnBg:       "cool",
			ZhBg:       "cream",
			OutputDir:  origOut,
		},
		RetrySnapshot: origSnap,
	}
	a.queue.setTasks([]Task{failedDerived})

	// 修改全局配置为 Typst + 黑体 + 双栏 + 新归档目录。
	mutCfg := config.Default()
	mutCfg.Export.Engine = export.EngineTypst
	mutCfg.Export.FontPreset = "heiti"
	mutCfg.Export.TwoColumn = true
	mutCfg.Export.OutputDir = otherOut
	a.cfg.Store(mutCfg)

	retried, err := a.QueueRetry("T-derived-1")
	if err != nil {
		t.Fatalf("QueueRetry failed: %v", err)
	}
	if !retried.RetryOnlyExport || retried.RetryOverride == nil || retried.ExportEngine != export.EngineWebView2 {
		t.Fatalf("dedicated retry constraints lost on normal Retry: %+v", retried)
	}
	if retried.RetryOverride.Engine != export.EngineWebView2 || retried.RetryOverride.FontPreset != "songti" ||
		retried.RetryOverride.TwoColumn || !retried.RetryOverride.TOC || retried.RetryOverride.OutputDir != origOut {
		t.Fatalf("dedicated retry override mutated: %+v", retried.RetryOverride)
	}
	if retried.RetrySnapshot == nil || retried.RetrySnapshot.Dir != snapDir {
		t.Fatalf("dedicated retry snapshot lost on normal Retry: %+v", retried.RetrySnapshot)
	}
	if retried.RetryFromTaskID != "T-orig-typst" || retried.WorkDir != filepath.Join(origOut, "doc") {
		t.Fatalf("dedicated retry provenance lost: %+v", retried)
	}

	// 若快照被外部破坏，runTask 必须明确失败且绝不回落触发翻译或换回 Typst。
	_ = os.Remove(snapMD)
	a.queue.mu.Lock()
	a.queue.current = a.queue.tasks[0]
	a.queue.mu.Unlock()
	runErr := a.runTask(a.queue.tasks[0])
	if runErr == nil || !strings.Contains(runErr.Error(), "不会重新触发解析和翻译") {
		t.Fatalf("expected dedicated retry with missing snapshot to refuse translation fallback, got %v", runErr)
	}

	// 已完成且快照已清理的一次性重导任务直接拒绝重跑。
	a.queue.mu.Lock()
	a.queue.current = nil
	a.queue.tasks[0].Status = StatusDone
	a.queue.tasks[0].RetrySnapshot = nil
	a.queue.mu.Unlock()
	if _, err := a.QueueRetry("T-derived-1"); err == nil || !strings.Contains(err.Error(), "快照已清理") {
		t.Fatalf("expected completed dedicated retry without snapshot to refuse rerun, got %v", err)
	}
}

// TestQueueRetryWithWebView2ClickTimeSnapshotAndCleanup 验证：
// 1. 前面有任务运行时点击重导，立刻复制 Markdown、图片与导入字体快照；
// 2. 随后修改源文件、删除图片、删除共享字体，排队中的快照仍完整通过校验；
// 3. 并发防重回滚、QueueRemove、QueueClearFinished 与启动 restoreQueue 孤儿清理均无目录残留；
// 4. removeRetrySnapshot 拒绝删除 retry-snapshots 根目录之外的路径。
func TestQueueRetryWithWebView2ClickTimeSnapshotAndCleanup(t *testing.T) {
	a := settingsApp(t)
	a.queueCtx, a.queueCancel = context.WithCancel(context.Background())
	t.Cleanup(a.queueCancel)
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	a.webview2AvailableFn = func() bool { return true }

	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	imgDir := filepath.Join(srcDir, "images")
	_ = os.MkdirAll(imgDir, 0o755)
	origImg := []byte("IMG-V1")
	imgPath := filepath.Join(imgDir, "a.png")
	_ = os.WriteFile(imgPath, origImg, 0o644)
	origMD := []byte("# V1\n\n![a](images/a.png)\n")
	srcMD := filepath.Join(srcDir, "p_zh.md")
	_ = os.WriteFile(srcMD, origMD, 0o644)

	fdir, _ := fonts.Dir()
	_ = os.MkdirAll(fdir, 0o755)
	origFont := []byte("TTF-V1")
	fontPath := filepath.Join(fdir, "UserFont-1.ttf")
	_ = os.WriteFile(fontPath, origFont, 0o644)
	if _, err := config.Update(func(c *config.Config) error {
		c.UserFonts = []config.UserFont{{InternalName: "UserFont-1", DisplayName: "SnapFont", FileName: "UserFont-1.ttf"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	busyTask := Task{ID: "T-busy", Code: "B001", Kind: "md", SourcePath: filepath.Join(tmp, "busy.md"), Status: StatusTranslating, Stage: "翻译中"}
	failTask := Task{
		ID: "T-fail-snap", Code: "S010", Kind: "export", SourcePath: srcMD, Status: StatusFailed, Stage: "排版中",
		ExportEngine:     export.EngineTypst,
		CanRetryWebView2: true,
		ExportOptions: &pipeline.EffectiveExportOptions{
			Engine:       export.EngineTypst,
			FontPreset:   "custom",
			FontCSS:      `"Times New Roman", "SimSun", serif`,
			UserFont:     "UserFont-1",
			UserFontFile: "UserFont-1.ttf",
			OutputDir:    filepath.Join(tmp, "out"),
		},
	}
	a.queue.setTasks([]Task{busyTask, failTask})
	a.queue.mu.Lock()
	a.queue.current = a.queue.tasks[0] // 模拟前方任务正在运行
	a.queue.mu.Unlock()

	// 并发点击 4 次：只生成 1 条任务，且磁盘仅存 1 个快照目录（其余回滚清理）。
	var wg sync.WaitGroup
	var mu sync.Mutex
	var created []Task
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tk, err := a.QueueRetryWithWebView2("T-fail-snap"); err == nil {
				mu.Lock()
				created = append(created, tk)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(created) != 1 || created[0].RetrySnapshot == nil {
		t.Fatalf("expected 1 created task with snapshot, got %+v", created)
	}
	snap := created[0].RetrySnapshot
	entries, _ := os.ReadDir(retrySnapshotsRoot())
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 snapshot dir after concurrent clicks, got %d", len(entries))
	}

	// 排队期间篡改原 MD、删除原图、删除共享字体：快照仍完整通过校验且内容为 V1。
	_ = os.WriteFile(srcMD, []byte("# V2 MUTATED\n"), 0o644)
	_ = os.Remove(imgPath)
	_ = os.Remove(fontPath)
	_, _ = config.Update(func(c *config.Config) error { c.UserFonts = nil; return nil })

	if err := snap.Verify(context.Background()); err != nil {
		t.Fatalf("click-time snapshot should survive external mutations: %v", err)
	}
	gotMD, _ := os.ReadFile(snap.MDPath)
	gotFont, _ := os.ReadFile(filepath.Join(snap.FontsDir, snap.FontFile))
	gotImg, _ := os.ReadFile(filepath.Join(filepath.Dir(snap.MDPath), "images", "a.png"))
	if string(gotMD) != string(origMD) || string(gotFont) != string(origFont) || string(gotImg) != string(origImg) {
		t.Fatal("snapshot contents differ from click-time originals")
	}

	// 路径越界保护：removeRetrySnapshot 绝不删除根目录之外的目录。
	outside := filepath.Join(tmp, "do-not-delete")
	_ = os.MkdirAll(outside, 0o755)
	a.removeRetrySnapshot(outside)
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("removeRetrySnapshot deleted directory outside retry-snapshots root")
	}

	// QueueRemove 回收对应快照目录。
	if err := a.QueueRemove(created[0].ID); err != nil {
		t.Fatalf("QueueRemove: %v", err)
	}
	if _, err := os.Stat(snap.Dir); !os.IsNotExist(err) {
		t.Fatalf("expected snapshot dir removed on QueueRemove, err=%v", err)
	}

	// QueueClearFinished 回收已结束任务快照，保留等待中任务快照。
	dirFail := filepath.Join(retrySnapshotsRoot(), "retry-finished")
	dirKeep := filepath.Join(retrySnapshotsRoot(), "retry-pending")
	_ = os.MkdirAll(dirFail, 0o755)
	_ = os.MkdirAll(dirKeep, 0o755)
	a.queue.mu.Lock()
	a.queue.current = nil
	a.queue.mu.Unlock()
	a.queue.setTasks([]Task{
		{ID: "TF", Status: StatusFailed, RetrySnapshot: &pipeline.RetrySnapshot{Dir: dirFail}},
		{ID: "TP", Status: StatusPending, RetrySnapshot: &pipeline.RetrySnapshot{Dir: dirKeep}},
	})
	a.QueueClearFinished()
	if _, err := os.Stat(dirFail); !os.IsNotExist(err) {
		t.Fatal("expected finished task snapshot cleaned by QueueClearFinished")
	}
	if _, err := os.Stat(dirKeep); err != nil {
		t.Fatal("expected pending task snapshot kept by QueueClearFinished")
	}

	// restoreQueue 清理未被引用的孤儿快照，同时保留 queue.json 中仍引用的快照。
	dirOrphan := filepath.Join(retrySnapshotsRoot(), "retry-orphan")
	_ = os.MkdirAll(dirOrphan, 0o755)
	if err := writeQueue(queuePath(), []Task{{ID: "TP", Status: StatusPending, SourcePath: srcMD, RetrySnapshot: &pipeline.RetrySnapshot{Dir: dirKeep}}}); err != nil {
		t.Fatal(err)
	}
	a.restoreQueue()
	if _, err := os.Stat(dirOrphan); !os.IsNotExist(err) {
		t.Fatal("expected orphan snapshot pruned on restoreQueue")
	}
	if _, err := os.Stat(dirKeep); err != nil {
		t.Fatal("expected persisted task snapshot preserved on restoreQueue")
	}
}

// TestDedicatedRetryIgnoresChangedTranslationSettings 验证：翻译完成但导出失败的任务，
// 在用户修改模型/规则/术语/双语设置后，仍可点击「用 WebView2 重新导出」并固定归档译文快照。
func TestDedicatedRetryIgnoresChangedTranslationSettings(t *testing.T) {
	a := settingsApp(t)
	a.queueCtx, a.queueCancel = context.WithCancel(context.Background())
	t.Cleanup(a.queueCancel)
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	a.webview2AvailableFn = func() bool { return true }

	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "out")
	srcMD := filepath.Join(tmp, "en.md")
	enBytes := []byte("# Hello\n\nWorld.\n")
	zhBytes := []byte("# 你好\n\n世界。\n")
	_ = os.WriteFile(srcMD, enBytes, 0o644)
	plan, err := pipeline.NewArchivePlan(outDir, srcMD)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(plan.EnMDPath, enBytes, 0o644)
	_ = os.WriteFile(plan.ZhMDPath, zhBytes, 0o644)

	zhHash := sha256Hex(zhBytes)
	metaJSON, _ := json.Marshal(map[string]any{
		"schema":                2,
		"source_sha256":         sha256Hex(enBytes),
		"config_fingerprint":    "old-translation-config-fingerprint",
		"input_sha256":          sha256Hex(enBytes),
		"input_resources":       map[string]string{},
		"translation_sha256":    zhHash,
		"translation_resources": map[string]string{},
		"complete":              true,
		"total":                 4,
		"done":                  4,
		"references":            1,
	})
	_ = os.WriteFile(filepath.Join(plan.ProcessDir, "run.json"), metaJSON, 0o644)

	// 当前全局配置使用完全不同的模型与双语开关。
	_, _ = config.Update(func(c *config.Config) error {
		c.LLM.Model = "new-model-v2"
		c.Export.Bilingual = true
		c.Export.OutputDir = filepath.Join(tmp, "unrelated-out")
		return nil
	})

	a.queue.setTasks([]Task{{
		ID: "T-tr-fail", Code: "M001", Kind: "md", SourcePath: srcMD, WorkDir: plan.Dir,
		Status: StatusFailed, Stage: "排版中", ExportEngine: export.EngineTypst, CanRetryWebView2: true,
		ExportOptions: &pipeline.EffectiveExportOptions{
			Engine:       export.EngineTypst,
			FontPreset:   "songti",
			FontCSS:      config.FontPresets()[1].CSSStack,
			TwoColumn:    false,
			OutputDir:    outDir,
			SourceMDHash: zhHash,
		},
	}})

	derived, err := a.QueueRetryWithWebView2("T-tr-fail")
	if err != nil {
		t.Fatalf("QueueRetryWithWebView2 should not be blocked by changed translation settings: %v", err)
	}
	if derived.RetrySnapshot == nil || !derived.RetrySnapshot.IsArchive || derived.RetrySnapshot.MDHash != zhHash {
		t.Fatalf("expected valid archive snapshot, got %+v", derived.RetrySnapshot)
	}
	// 点击后破坏原归档译文，快照仍完好。
	_ = os.Remove(plan.ZhMDPath)
	if err := derived.RetrySnapshot.Verify(context.Background()); err != nil {
		t.Fatalf("archive snapshot failed verification after original removed: %v", err)
	}
}

func TestCorruptRetryOnlyExportMissingOverrideRejected(t *testing.T) {
	a := settingsApp(t)
	a.queueCtx = context.Background()
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	corrupt := Task{
		ID:              "T-corrupt-retry",
		Code:            "M009",
		Kind:            "md",
		SourcePath:      filepath.Join(t.TempDir(), "src.md"),
		Status:          StatusFailed,
		RetryOnlyExport: true,
		RetryOverride:   nil,
	}
	if err := validateQueuedTask(corrupt, a.GetConfig()); err == nil || !strings.Contains(err.Error(), "选项快照") {
		t.Fatalf("validateQueuedTask must reject RetryOnlyExport without RetryOverride, got %v", err)
	}
	a.queue.setTasks([]Task{corrupt})
	if _, err := a.queue.Retry(corrupt.ID); err == nil || !strings.Contains(err.Error(), "选项快照") {
		t.Fatalf("queue.Retry must reject RetryOnlyExport without RetryOverride, got %v", err)
	}
	if err := a.runTask(&corrupt); err == nil || !strings.Contains(err.Error(), "选项快照") {
		t.Fatalf("runTask must reject RetryOnlyExport without RetryOverride, got %v", err)
	}

	missingSnap := corrupt
	missingSnap.ID = "T-corrupt-retry-nosnap"
	missingSnap.RetryOverride = &pipeline.EffectiveExportOptions{Engine: export.EngineWebView2}
	missingSnap.RetrySnapshot = nil
	if err := validateQueuedTask(missingSnap, a.GetConfig()); err == nil || !strings.Contains(err.Error(), "输入快照") {
		t.Fatalf("validateQueuedTask must reject RetryOnlyExport without RetrySnapshot, got %v", err)
	}
	a.queue.setTasks([]Task{missingSnap})
	if _, err := a.queue.Retry(missingSnap.ID); err == nil || !strings.Contains(err.Error(), "输入快照") {
		t.Fatalf("queue.Retry must reject RetryOnlyExport without RetrySnapshot, got %v", err)
	}
	if err := a.runTask(&missingSnap); err == nil || !strings.Contains(err.Error(), "输入快照") {
		t.Fatalf("runTask must reject RetryOnlyExport without RetrySnapshot, got %v", err)
	}
}

func TestDedicatedRetryQueueDedupBackfillStageAndRestorePruning(t *testing.T) {
	a := settingsApp(t)
	a.queueCtx = context.Background()
	a.queue = NewTaskQueue(func(*Task) error { return nil })

	// 1. AddWithLang 不得命中 pending 或 running 的 RetryOnlyExport 专用快照任务。
	srcPath := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(srcPath, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dedicated := Task{
		ID:              "T-ded-1",
		Code:            "P001",
		Kind:            "pdf",
		SourcePath:      srcPath,
		Status:          StatusPending,
		Stage:           "待开始（WebView2 重导）",
		RetryOnlyExport: true,
		RetryOverride:   &pipeline.EffectiveExportOptions{Engine: export.EngineWebView2, OutputDir: t.TempDir()},
	}
	a.queue.setTasks([]Task{dedicated})
	added, err := a.queue.AddWithLang("pdf", srcPath, "auto", "")
	if err != nil {
		t.Fatalf("AddWithLang failed: %v", err)
	}
	if added.ID == dedicated.ID || added.RetryOnlyExport {
		t.Fatalf("AddWithLang must not collide with RetryOnlyExport task: got %+v", added)
	}

	// running 态同样不得命中。
	a.queue.mu.Lock()
	a.queue.current = a.queue.tasks[0]
	a.queue.tasks = a.queue.tasks[:1]
	a.queue.mu.Unlock()
	added2, err := a.queue.AddWithLang("pdf", srcPath, "auto", "")
	if err != nil || added2.ID == dedicated.ID {
		t.Fatalf("AddWithLang must not collide with running RetryOnlyExport task: added=%+v err=%v", added2, err)
	}
	a.queue.mu.Lock()
	a.queue.current = nil
	a.queue.mu.Unlock()

	// 2. backfillRestoredTasks 跳过 RetryOnlyExport（不扫描外部 SourcePath）。
	inspected := false
	a.pdfInspector = func(string) (int, string, error) {
		inspected = true
		return 10, "中文测试", nil
	}
	a.queue.setTasks([]Task{dedicated})
	a.backfillRestoredTasks([]Task{dedicated})
	if inspected {
		t.Fatal("backfillRestoredTasks must skip RetryOnlyExport PDF task")
	}

	// 3. 专用重导在进入 p.export() 前失败（快照损坏）时，Stage 必须是标准「排版中」。
	badSnapDir := filepath.Join(retrySnapshotsRoot(), "retry-bad")
	if err := os.MkdirAll(badSnapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	failTask := Task{
		ID:              "T-ded-fail",
		Code:            "P002",
		Kind:            "pdf",
		SourcePath:      srcPath,
		Status:          StatusPending,
		Stage:           "待开始（WebView2 重导）",
		RetryOnlyExport: true,
		RetryOverride:   &pipeline.EffectiveExportOptions{Engine: export.EngineWebView2, OutputDir: t.TempDir()},
		RetrySnapshot:   &pipeline.RetrySnapshot{Dir: badSnapDir, MDPath: filepath.Join(badSnapDir, "missing.md"), MDHash: "deadbeef"},
	}
	a.queue.setTasks([]Task{failTask})
	a.queue.mu.Lock()
	a.queue.current = a.queue.tasks[0]
	a.queue.mu.Unlock()
	if err := a.runTask(&failTask); err == nil {
		t.Fatal("expected runTask to fail on missing retry snapshot")
	}
	a.queue.mu.Lock()
	a.queue.current = nil
	gotStage := a.queue.tasks[0].Stage
	gotStatus := a.queue.tasks[0].Status
	a.queue.mu.Unlock()
	if gotStatus != StatusFailed || gotStage != string(StatusRendering) {
		t.Fatalf("expected Status=%q Stage=%q, got Status=%q Stage=%q", StatusFailed, StatusRendering, gotStatus, gotStage)
	}

	// 4. restoreQueue 在 queue.json 损坏或读取失败时保留 retry-snapshots/*；仅在文件缺失或正常恢复后清理孤儿。
	orphanDir := filepath.Join(retrySnapshotsRoot(), "retry-keep-on-corrupt")
	if err := os.MkdirAll(orphanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	qPath := queuePath()
	if err := os.WriteFile(qPath, []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.queue = NewTaskQueue(func(*Task) error { return nil })
	a.restoreQueue()
	if _, sErr := os.Stat(orphanDir); sErr != nil {
		t.Fatalf("corrupt queue.json must NOT prune retry snapshots: %v", sErr)
	}

	// queue.json 为目录（模拟非 ErrNotExist 读取错误）也不得清理。
	_ = os.Remove(qPath)
	if err := os.MkdirAll(qPath, 0o755); err != nil {
		t.Fatal(err)
	}
	a.restoreQueue()
	if _, sErr := os.Stat(orphanDir); sErr != nil {
		t.Fatalf("non-ErrNotExist read failure must NOT prune retry snapshots: %v", sErr)
	}
	_ = os.RemoveAll(qPath)

	// queue.json 明确不存在（ErrNotExist）时清理孤儿。
	a.restoreQueue()
	if _, sErr := os.Stat(orphanDir); !os.IsNotExist(sErr) {
		t.Fatalf("missing queue.json should prune orphan snapshot, stat=%v", sErr)
	}
}

func TestStartOneIfIdleConcurrencyAndNilSnapshotValidation(t *testing.T) {
	// 1. paused 且 current==nil：单锁内提到队首并以单跑模式启动
	q := NewTaskQueue(func(*Task) error { return nil })
	q.setTasks([]Task{
		{ID: "T1", Status: StatusPending, SourcePath: "a.pdf"},
		{ID: "T2", Status: StatusPending, SourcePath: "b.pdf"},
	})
	started, err := q.StartOneIfIdle("T2")
	if err != nil || !started {
		t.Fatalf("expected StartOneIfIdle to start idle paused queue, got started=%v err=%v", started, err)
	}
	if list := q.List(); list[0].ID != "T2" || q.soloID != "T2" || q.IsPaused() {
		t.Fatalf("unexpected queue state after StartOneIfIdle: list[0]=%q soloID=%q paused=%v", list[0].ID, q.soloID, q.IsPaused())
	}

	// 2. 自动推进态（!paused, current==nil）：绝不篡改 soloID 或重排顺序
	q2 := NewTaskQueue(func(*Task) error { return nil })
	q2.setTasks([]Task{
		{ID: "T1", Status: StatusPending, SourcePath: "a.pdf"},
		{ID: "T2", Status: StatusPending, SourcePath: "b.pdf"},
	})
	q2.Start()
	started, err = q2.StartOneIfIdle("T2")
	if err != nil || started {
		t.Fatalf("expected StartOneIfIdle not to hijack running Start mode, got started=%v err=%v", started, err)
	}
	if list := q2.List(); list[0].ID != "T1" || q2.soloID != "" || q2.IsPaused() {
		t.Fatalf("Start mode disrupted by StartOneIfIdle: list[0]=%q soloID=%q paused=%v", list[0].ID, q2.soloID, q2.IsPaused())
	}

	// 3. 已有 current 运行中：仅排队不篡改状态
	q3 := NewTaskQueue(func(*Task) error { return nil })
	tRun := &Task{ID: "T1", Status: StatusRendering, SourcePath: "a.pdf"}
	tWait := &Task{ID: "T2", Status: StatusPending, SourcePath: "b.pdf"}
	q3.mu.Lock()
	q3.tasks = []*Task{tRun, tWait}
	q3.current = tRun
	q3.paused = false
	q3.mu.Unlock()
	started, err = q3.StartOneIfIdle("T2")
	if err != nil || started {
		t.Fatalf("expected StartOneIfIdle to return false while current!=nil, got started=%v err=%v", started, err)
	}

	// 4. 失败或等待状态的专用重导任务缺少 RetrySnapshot 时，Retry 与 validateQueuedTask 均必须在入口拒绝
	failedNilSnap := Task{
		ID:              "T-nil-snap",
		Kind:            "export",
		SourcePath:      "a.md",
		Status:          StatusFailed,
		RetryOnlyExport: true,
		RetryOverride:   &pipeline.EffectiveExportOptions{Engine: export.EngineWebView2, OutputDir: t.TempDir()},
	}
	q3.setTasks([]Task{failedNilSnap})
	if _, err := q3.Retry("T-nil-snap"); err == nil || !strings.Contains(err.Error(), "缺少输入快照") {
		t.Fatalf("expected Retry to reject failed dedicated task with nil snapshot, got %v", err)
	}
	failedNilSnap.Status = StatusPending
	if err := validateQueuedTask(failedNilSnap, config.Default()); err == nil || !strings.Contains(err.Error(), "快照") {
		t.Fatalf("expected validateQueuedTask to reject nil snapshot, got %v", err)
	}
}
