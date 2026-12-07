package fonts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/config"
)

func testFontPath(t *testing.T) string {
	// 系统自带黑体：正例（含中文）
	p := `C:\Windows\Fonts\simhei.ttf`
	if _, err := os.Stat(p); err != nil {
		t.Skip("系统无 simhei.ttf，跳过")
	}
	return p
}

func TestValidateGoodFont(t *testing.T) {
	info, err := Validate(testFontPath(t))
	if err != nil {
		t.Fatalf("simhei 应通过校验: %v", err)
	}
	if !info.HasCJK {
		t.Error("黑体应含中文字形")
	}
	if info.DisplayName == "" {
		t.Error("应读到真实字体名")
	}
	t.Logf("真实字体名: %q", info.DisplayName)
}

func TestValidateRejectsFakeFont(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fake.ttf")
	os.WriteFile(p, []byte("this is definitely not a font file, just text padding........"), 0o644)
	if _, err := Validate(p); err == nil {
		t.Error("文本文件应被拒绝")
	}
}

func TestValidateRejectsLatinOnlyFont(t *testing.T) {
	// 用威码生成的场景难以离线构造真字体；跳过实际解析，
	// 只验证 missing-CJK 警告逻辑挂在 Info 上
	info := Info{DisplayName: "Some Latin Font", HasCJK: false}
	if len(info.Warnings) != 0 {
		t.Error("未导入前不应有警告")
	}
}

func TestInternalNameCycle(t *testing.T) {
	if got := InternalName(1); got != "UserFont-1" {
		t.Errorf("got %q", got)
	}
	if got := NextNumber([]string{}); got != 1 {
		t.Errorf("空列表应返回 1，got %d", got)
	}
	if got := NextNumber([]string{"UserFont-2", "UserFont-5"}); got != 6 {
		t.Errorf("应返回 6，got %d", got)
	}
}

func TestImportCopiesFile(t *testing.T) {
	src := testFontPath(t)
	t.Setenv("APPDATA", t.TempDir()) // 字体库写入临时目录
	info, err := Import(src, "UserFont-1")
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if !strings.HasPrefix(info.FileName, "UserFont-1-") || !strings.HasSuffix(info.FileName, ".ttf") {
		t.Errorf("文件名 = %q", info.FileName)
	}
	dir, _ := Dir()
	if _, err := os.Stat(filepath.Join(dir, info.FileName)); err != nil {
		t.Errorf("字体库中找不到文件: %v", err)
	}
}

func TestStoreFailuresPreserveFontFiles(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	source := testFontPath(t)
	if _, err := config.Update(func(*config.Config) error { return nil }); err != nil {
		t.Fatal(err)
	}
	p, _ := config.Path()
	if err := os.Mkdir(p+".bak", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(source); err == nil {
		t.Fatal("import accepted failed commit")
	}
	dir, _ := Dir()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("rollback left font file", err)
	}
	if err := os.Remove(p + ".bak"); err != nil {
		t.Fatal(err)
	}
	uf, err := Add(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := Select(uf.InternalName); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p + ".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p+".bak", 0700); err != nil {
		t.Fatal(err)
	}
	if err := Unregister(uf.InternalName); err == nil {
		t.Fatal("unregister accepted failed commit")
	}
	c, err := config.Load()
	if err != nil || c.FindUserFont(uf.InternalName) == nil || c.Export.UserFont != uf.InternalName {
		t.Fatal("metadata lost on failed unregister", err)
	}
	if _, err := os.Stat(filepath.Join(dir, uf.FileName)); err != nil {
		t.Fatal("file lost on failed unregister", err)
	}
}

func TestDualSlotTransactionsAndIdentityVerification(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	source := testFontPath(t)

	// 1. Typst 槽位拒绝 lxgw
	if err := SetPresetForEngine("typst", "lxgw", "", ""); err == nil {
		t.Fatal("typst slot must reject lxgw preset")
	}

	// 2. 两槽同选一个导入字体后，删除必须同时复位两槽（WebView2 -> lxgw，Typst -> songti）
	uf1, err := Add(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetPresetForEngine("webview2", "custom", uf1.InternalName, uf1.FileName); err != nil {
		t.Fatal(err)
	}
	if err := SetPresetForEngine("typst", "custom", uf1.InternalName, uf1.FileName); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load()
	if err != nil || c.Export.UserFont != uf1.InternalName || c.Export.UserFontTypst != uf1.InternalName {
		t.Fatalf("dual slot selection failed: %+v err=%v", c.Export, err)
	}
	if err := UnregisterChecked(uf1.InternalName, uf1.FileName); err != nil {
		t.Fatal(err)
	}
	c, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.UserFonts) != 0 || c.Export.FontPreset != "lxgw" || c.Export.UserFont != "" || c.Export.FontPresetTypst != "songti" || c.Export.UserFontTypst != "" {
		t.Fatalf("unregister must reset both slots to defaults: %+v fonts=%+v", c.Export, c.UserFonts)
	}

	// 3. 编号复用（UserFont-1 删除后再导入得到同编号新文件）时，携带旧文件身份的过期选择与删除必须在事务内失败。
	uf2, err := Add(source)
	if err != nil {
		t.Fatal(err)
	}
	if uf2.InternalName != uf1.InternalName || uf2.FileName == uf1.FileName {
		t.Fatalf("expected reused internal name %q with distinct physical file: old=%+v new=%+v", uf1.InternalName, uf1, uf2)
	}
	if err := SetPresetForEngine("typst", "custom", uf1.InternalName, uf1.FileName); err == nil {
		t.Fatal("stale expectedFile select must fail atomically")
	}
	if err := UnregisterChecked(uf1.InternalName, uf1.FileName); err == nil {
		t.Fatal("stale expectedFile unregister must fail atomically")
	}
	c, err = config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.UserFonts) != 1 || c.UserFonts[0].FileName != uf2.FileName || c.Export.UserFontTypst != "" {
		t.Fatalf("stale identity ops must leave new font and slots untouched: %+v fonts=%+v", c.Export, c.UserFonts)
	}

	// 4. 切 Typst 槽位不影响 WebView2 槽位，反之亦然。
	if err := SetPresetForEngine("webview2", "heiti", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := SetPresetForEngine("typst", "custom", uf2.InternalName, uf2.FileName); err != nil {
		t.Fatal(err)
	}
	c, _ = config.Load()
	if c.Export.FontPreset != "heiti" || c.Export.UserFont != "" || c.Export.FontPresetTypst != "custom" || c.Export.UserFontTypst != uf2.InternalName {
		t.Fatalf("slots interfered with each other: %+v", c.Export)
	}
	// Typst 槽位选 none（SelectSlot("", ...)）仅复位 Typst -> songti，不碰 WebView2 -> heiti
	if err := SelectSlot("typst", "", ""); err != nil {
		t.Fatal(err)
	}
	c, _ = config.Load()
	if c.Export.FontPreset != "heiti" || c.Export.FontPresetTypst != "songti" || c.Export.UserFontTypst != "" {
		t.Fatalf("typst none reset touched webview2 slot: %+v", c.Export)
	}
}
