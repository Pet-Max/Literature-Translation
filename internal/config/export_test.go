package config

import "testing"

func TestDefaultExportEngineIsWebView2(t *testing.T) {
	if got := Default().Export.Engine; got != "webview2" {
		t.Fatalf("default export engine = %q, want webview2", got)
	}
}

func TestExportEngineDefaultsAndExplicitSelectionSurviveReload(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"new-config", "", "webview2"},
		{"missing-export", `{}`, "webview2"},
		{"missing-engine", `{"export":{"bilingual":true}}`, "webview2"},
		{"empty-engine", `{"export":{"engine":""}}`, "webview2"},
		{"explicit-legacy", `{"export":{"engine":"legacy"}}`, "legacy"},
		{"explicit-webview2", `{"export":{"engine":"webview2"}}`, "webview2"},
		{"explicit-typst", `{"export":{"engine":"typst"}}`, "typst"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("APPDATA", t.TempDir())
			cfg, err := decodeConfig([]byte(tc.raw))
			if err != nil {
				t.Fatal(err)
			}
			cfg.Normalize()
			if cfg.Export.Engine != tc.want {
				t.Fatalf("normalized engine = %q, want %q", cfg.Export.Engine, tc.want)
			}
			if err := cfg.Save(); err != nil {
				t.Fatal(err)
			}
			reloaded, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if reloaded.Export.Engine != tc.want {
				t.Fatalf("reloaded engine = %q, want %q", reloaded.Export.Engine, tc.want)
			}
		})
	}
}

func TestFontMigrationDualSlotsFontForAndTwoColumnFor(t *testing.T) {
	heitiDef, ok := LookupFontPreset("heiti")
	if !ok {
		t.Fatal("missing heiti preset")
	}
	songtiDef, ok := LookupFontPreset("songti")
	if !ok {
		t.Fatal("missing songti preset")
	}
	lxgwDef, ok := LookupFontPreset("lxgw")
	if !ok {
		t.Fatal("missing lxgw preset")
	}

	// 1. 旧版 font_preset=yahei -> heiti + 系统黑体栈
	t.Run("yahei-preset-migrates-to-heiti", func(t *testing.T) {
		cfg, err := decodeConfig([]byte(`{"export":{"font_preset":"yahei","font":"\"Arial\", \"Microsoft YaHei\", \"PingFang SC\", sans-serif"}}`))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Normalize()
		if cfg.Export.FontPreset != "heiti" || cfg.Export.Font != heitiDef.CSSStack {
			t.Fatalf("got preset=%q font=%q, want heiti / %q", cfg.Export.FontPreset, cfg.Export.Font, heitiDef.CSSStack)
		}
		// 重复归一化保持幂等
		cfg.Normalize()
		if cfg.Export.FontPreset != "heiti" || cfg.Export.Font != heitiDef.CSSStack {
			t.Fatalf("repeat normalize broke heiti: preset=%q font=%q", cfg.Export.FontPreset, cfg.Export.Font)
		}
	})

	// 2. 无 font_preset 字段、只有精确旧黑体栈（含紧凑空格写法）-> 迁移为 heiti
	for _, rawStack := range []string{
		`\"Arial\", \"Microsoft YaHei\", \"PingFang SC\", sans-serif`,
		`\"Arial\",\"Microsoft YaHei\",\"PingFang SC\",sans-serif`,
	} {
		t.Run("missing-preset-exact-legacy-yahei-stack", func(t *testing.T) {
			cfg, err := decodeConfig([]byte(`{"export":{"font":"` + rawStack + `"}}`))
			if err != nil {
				t.Fatal(err)
			}
			cfg.Normalize()
			if cfg.Export.FontPreset != "heiti" || cfg.Export.Font != heitiDef.CSSStack {
				t.Fatalf("got preset=%q font=%q, want heiti / %q", cfg.Export.FontPreset, cfg.Export.Font, heitiDef.CSSStack)
			}
		})
	}

	// 3. 含 Microsoft YaHei 的默认霞鹜文楷栈与用户自定义栈不得被误迁移
	t.Run("preserve-lxgw-and-custom-yahei-fallback", func(t *testing.T) {
		cfg1, _ := decodeConfig([]byte(`{"export":{"font":"\"Times New Roman\", \"LXGW WenKai\", \"Microsoft YaHei\", serif"}}`))
		cfg1.Normalize()
		if cfg1.Export.FontPreset != "lxgw" || cfg1.Export.Font != lxgwDef.CSSStack {
			t.Fatalf("lxgw default falsely migrated: %+v", cfg1.Export)
		}
		customStack := `"My Serif", "Microsoft YaHei", serif`
		cfg2, _ := decodeConfig([]byte(`{"export":{"font":"\"My Serif\", \"Microsoft YaHei\", serif"}}`))
		cfg2.Normalize()
		if cfg2.Export.FontPreset != "lxgw" || cfg2.Export.Font != customStack {
			t.Fatalf("custom fallback stack clobbered: preset=%q font=%q", cfg2.Export.FontPreset, cfg2.Export.Font)
		}
	})

	// 4. 缺失 font 字段的内置预设对齐权威栈
	t.Run("builtin-preset-with-empty-font-aligns-stack", func(t *testing.T) {
		cfgH, _ := decodeConfig([]byte(`{"export":{"font_preset":"heiti"}}`))
		cfgH.Normalize()
		if cfgH.Export.Font != heitiDef.CSSStack {
			t.Fatalf("heiti with missing font got %q, want %q", cfgH.Export.Font, heitiDef.CSSStack)
		}
		cfgS, _ := decodeConfig([]byte(`{"export":{"font_preset":"songti"}}`))
		cfgS.Normalize()
		if cfgS.Export.Font != songtiDef.CSSStack {
			t.Fatalf("songti with missing font got %q, want %q", cfgS.Export.Font, songtiDef.CSSStack)
		}
	})

	// 5. 旧配置里残留内置 preset + 有效已注册 UserFont：保留用户实际生效的 custom 选择与自定义基础栈
	t.Run("residual-builtin-preset-with-valid-user-font-preserved", func(t *testing.T) {
		raw := `{"export":{"font_preset":"songti","font":"\"My Custom Base\", serif","user_font":"UserFont-1"},"user_fonts":[{"internal_name":"UserFont-1","display_name":"Test","file_name":"UserFont-1-abc.ttf"}]}`
		cfg, err := decodeConfig([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Normalize()
		if cfg.Export.FontPreset != "custom" || cfg.Export.UserFont != "UserFont-1" || cfg.Export.Font != `"My Custom Base", serif` {
			t.Fatalf("active user font or custom base stack lost: %+v", cfg.Export)
		}
		sel := cfg.FontFor("webview2")
		if sel.Preset != "custom" || sel.UserFont != "UserFont-1" || sel.CSSStack != `"My Custom Base", serif` || sel.FullCSSStack != `"UserFont-1", "My Custom Base", serif` {
			t.Fatalf("FontFor(webview2) lost custom base stack: %+v", sel)
		}
	})

	// 6. 悬空 UserFont（两槽）各自安全退回默认并清除悬空引用；Typst 槽位不认 lxgw
	t.Run("dangling-user-fonts-and-typst-slot-rules", func(t *testing.T) {
		raw := `{"export":{"font_preset":"custom","font":"\"Times New Roman\", \"SimSun\", serif","user_font":"UserFont-99","font_preset_typst":"custom","user_font_typst":"UserFont-88"}}`
		cfg, _ := decodeConfig([]byte(raw))
		cfg.Normalize()
		if cfg.Export.FontPreset != "lxgw" || cfg.Export.UserFont != "" || cfg.Export.Font != lxgwDef.CSSStack {
			t.Fatalf("dangling webview2 custom did not reset: %+v", cfg.Export)
		}
		if cfg.Export.FontPresetTypst != "songti" || cfg.Export.UserFontTypst != "" {
			t.Fatalf("dangling typst custom did not reset: %+v", cfg.Export)
		}
		cfg.Export.FontPresetTypst = "lxgw"
		cfg.Normalize()
		if cfg.Export.FontPresetTypst != "songti" {
			t.Fatalf("typst slot must reject lxgw and fallback to songti, got %q", cfg.Export.FontPresetTypst)
		}
	})

	// 7. 两槽独立性与备份恢复后再次加载一致性
	t.Run("dual-slots-backup-restore-and-twocolumn", func(t *testing.T) {
		t.Setenv("APPDATA", t.TempDir())
		cfg := Default()
		cfg.UserFonts = []UserFont{{InternalName: "UserFont-1", DisplayName: "MyFont", FileName: "UserFont-1-xyz.ttf"}}
		cfg.Export.Engine = "typst"
		cfg.Export.TwoColumn = true
		cfg.Export.FontPreset = "heiti"
		cfg.Export.Font = heitiDef.CSSStack
		cfg.Export.FontPresetTypst = "custom"
		cfg.Export.UserFontTypst = "UserFont-1"
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}
		// 再次写入以生成 .bak，再触发恢复验证
		cfg.Export.TOC = true
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}
		reloaded, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		wSel := reloaded.FontFor("webview2")
		tSel := reloaded.FontFor("typst")
		if wSel.Preset != "heiti" || wSel.UserFont != "" {
			t.Fatalf("webview2 slot corrupted: %+v", wSel)
		}
		if tSel.Preset != "custom" || tSel.UserFont != "UserFont-1" || tSel.UserFontInfo == nil || tSel.UserFontInfo.FileName != "UserFont-1-xyz.ttf" {
			t.Fatalf("typst slot corrupted: %+v", tSel)
		}
		if tSel.CSSStack != typstCustomFallbackCSSStack {
			t.Fatalf("typst custom fallback stack must not borrow webview2 heiti stack, got %q", tSel.CSSStack)
		}
		// TwoColumnFor：Typst 恒单栏且返回提示，不改写原字段；WebView2 保留原 true
		if tcTypst, msg := reloaded.TwoColumnFor("typst"); tcTypst || msg == "" || !reloaded.Export.TwoColumn {
			t.Fatalf("TwoColumnFor(typst) = (%v, %q), stored=%v", tcTypst, msg, reloaded.Export.TwoColumn)
		}
		if tcWeb, msg := reloaded.TwoColumnFor("webview2"); !tcWeb || msg != "" {
			t.Fatalf("TwoColumnFor(webview2) = (%v, %q)", tcWeb, msg)
		}
	})

	// 8. yahei 迁移保留手写自定义 CSS 基础栈，与 FontFor 一致
	t.Run("yahei-migration-preserves-custom-base-stack", func(t *testing.T) {
		raw := `{"export":{"font_preset":"yahei","font":"\"CustomSerif\", serif"}}`
		cfg, err := decodeConfig([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Normalize()
		if cfg.Export.FontPreset != "heiti" || cfg.Export.Font != `"CustomSerif", serif` {
			t.Fatalf("yahei migration overwrote custom CSS base stack: %+v", cfg.Export)
		}
	})

	// 9. 存在有效导入字体时，旧版 yahei 栈仍应迁移为系统 heiti 基础栈
	t.Run("yahei-migration-with-valid-user-font", func(t *testing.T) {
		raw := `{"user_fonts":[{"internal_name":"UF1","display_name":"F1","file_name":"f1.ttf"}],"export":{"font_preset":"yahei","user_font":"UF1","font":"\"Arial\", \"Microsoft YaHei\", \"PingFang SC\", sans-serif"}}`
		cfg, err := decodeConfig([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Normalize()
		if cfg.Export.FontPreset != "custom" || cfg.Export.UserFont != "UF1" || isKnownYaheiStack(cfg.Export.Font) || cfg.Export.Font != mustFontPreset("heiti").CSSStack {
			t.Fatalf("yahei stack not migrated alongside valid UserFont: %+v", cfg.Export)
		}
	})
}
