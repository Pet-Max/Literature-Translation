package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/fonts"
)

func TestMain(m *testing.M) {
	if handled, code := export.HandleWorker(os.Args[1:]); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestCLIFontTwoSlotsAndSharedRemove(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	src := filepath.Join(os.Getenv("WINDIR"), "Fonts", "simhei.ttf")
	if _, err := os.Stat(src); err != nil {
		t.Skip("系统无 simhei.ttf，跳过")
	}

	uf, err := fonts.Add(src)
	if err != nil {
		t.Fatal(err)
	}

	// 默认 font use 操作 WebView2 槽位
	if _, err := captureStdout(t, func() error { return fontCmd([]string{"use", uf.InternalName}) }); err != nil {
		t.Fatalf("font use webview2 failed: %v", err)
	}
	out1, err := captureStdout(t, func() error { return fontCmd([]string{"list"}) })
	if err != nil || !strings.Contains(out1, "WebView2/浏览器当前使用") || strings.Contains(out1, "自研（Typst）") {
		t.Fatalf("unexpected list output after webview2 use: out=%q err=%v", out1, err)
	}

	// font use -engine typst 操作自研槽位
	if _, err := captureStdout(t, func() error { return fontCmd([]string{"use", "-engine", "typst", uf.InternalName}) }); err != nil {
		t.Fatalf("font use typst failed: %v", err)
	}
	out2, err := captureStdout(t, func() error { return fontCmd([]string{"list"}) })
	if err != nil || !strings.Contains(out2, "WebView2/浏览器、自研（Typst）当前使用") {
		t.Fatalf("unexpected list output with both slots active: out=%q err=%v", out2, err)
	}

	// font use -engine typst none 仅复位 Typst 槽位，不影响 WebView2 槽位
	if _, err := captureStdout(t, func() error { return fontCmd([]string{"use", "-engine", "typst", "none"}) }); err != nil {
		t.Fatalf("font use -engine typst none failed: %v", err)
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Export.UserFont != uf.InternalName || c.Export.FontPreset != "custom" || c.Export.UserFontTypst != "" || c.Export.FontPresetTypst != "songti" {
		t.Fatalf("typst none reset affected wrong slot: %+v", c.Export)
	}

	// 两槽同时引用后，font remove 从共用库删除并复位两槽
	if err := fonts.SelectSlot("typst", uf.InternalName, uf.FileName); err != nil {
		t.Fatal(err)
	}
	if _, err := captureStdout(t, func() error { return fontCmd([]string{"remove", "-file", "wrong-file.ttf", uf.InternalName}) }); err == nil {
		t.Fatal("font remove with wrong -file identity must fail")
	}
	if _, err := captureStdout(t, func() error { return fontCmd([]string{"remove", "-file", uf.FileName, uf.InternalName}) }); err != nil {
		t.Fatalf("font remove valid identity failed: %v", err)
	}
	c, _ = config.Load()
	if len(c.UserFonts) != 0 || c.Export.UserFont != "" || c.Export.FontPreset != "lxgw" || c.Export.UserFontTypst != "" || c.Export.FontPresetTypst != "songti" {
		t.Fatalf("shared remove did not reset both slots: %+v fonts=%+v", c.Export, c.UserFonts)
	}
}

func TestCLIPrintTwoColumnTriStateUnderTypst(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	cfg := config.Default()
	cfg.Export.TwoColumn = true
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(t.TempDir(), "sample.md")
	if err := os.WriteFile(md, []byte("# 标题\n\n正文内容。\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 显式 -twocolumn / -twocolumn=true 在 -engine typst 下必须立即报错
	if err := printCmd([]string{"-engine", "typst", "-twocolumn", md}); err == nil || !strings.Contains(err.Error(), "暂不支持双栏") {
		t.Fatalf("explicit -twocolumn under typst must error, got %v", err)
	}
	if err := printCmd([]string{"-engine", "typst", "-twocolumn=true", md}); err == nil || !strings.Contains(err.Error(), "暂不支持双栏") {
		t.Fatalf("explicit -twocolumn=true under typst must error, got %v", err)
	}

	// 2. 未知引擎（含 auto）必须报错
	if err := printCmd([]string{"-engine", "auto", md}); err == nil {
		t.Fatal("-engine auto must be rejected")
	}

	// 3. 若测试环境配有真实 Typst，验证 -twocolumn=false 不报错，省略时按单栏导出且保留原配置 TwoColumn=true
	// （英文 runner 缺 SimSun 且非 strict 时临时导入 arial.ttf 切 custom 槽位，保持真实编译验证）。
	if bin := os.Getenv("TYPST_BIN"); bin != "" {
		t.Setenv("LIT_TYPST_BIN", bin)
		strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
		var te *export.TypstError
		if preErr := export.CheckTypstAvailable(context.Background(), "songti", "", ""); preErr != nil {
			if strict || !errors.As(preErr, &te) || te.Category != "missing_primary_font" {
				t.Fatalf("CheckTypstAvailable(songti) failed unexpectedly: %v", preErr)
			}
			arial := filepath.Join(os.Getenv("WINDIR"), "Fonts", "arial.ttf")
			if _, statErr := os.Stat(arial); statErr != nil {
				t.Skipf("系统缺少 SimSun 与 arial.ttf，跳过 CLI 真实 Typst 编译: %v", preErr)
			}
			uf, addErr := fonts.Add(arial)
			if addErr != nil {
				t.Fatalf("import fallback arial.ttf failed: %v", addErr)
			}
			if selErr := fonts.SelectSlot("typst", uf.InternalName, uf.FileName); selErr != nil {
				t.Fatalf("select fallback typst font failed: %v", selErr)
			}
		}
		out1 := filepath.Join(t.TempDir(), "false.pdf")
		if _, err := captureStdout(t, func() error {
			return printCmd([]string{"-engine", "typst", "-twocolumn=false", "-o", out1, md})
		}); err != nil {
			t.Fatalf("-twocolumn=false under typst failed: %v", err)
		}
		out2 := filepath.Join(t.TempDir(), "default.pdf")
		stdout, err := captureStdout(t, func() error {
			return printCmd([]string{"-engine", "typst", "-o", out2, md})
		})
		if err != nil {
			t.Fatalf("omitted -twocolumn with config TwoColumn=true under typst failed: %v", err)
		}
		if !strings.Contains(stdout, "自研（Typst）暂不支持双栏") {
			t.Fatalf("expected single-column warning when omitting -twocolumn under typst, stdout=%q", stdout)
		}
		reloaded, err := config.Load()
		if err != nil || !reloaded.Export.TwoColumn {
			t.Fatalf("saved config TwoColumn must remain true, got %+v err=%v", reloaded, err)
		}
	}
}
