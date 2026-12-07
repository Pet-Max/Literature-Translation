package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"literature-translation/internal/config"
	"literature-translation/internal/export"
	"literature-translation/internal/winpath"
)

func TestPublishPDFKeepsLockedOriginalAndSavesNewCopy(t *testing.T) {
	d := t.TempDir()
	target, staged := filepath.Join(d, "result.pdf"), filepath.Join(d, "staged.pdf")
	writeRegressionFile(t, target, "original PDF")
	writeRegressionFile(t, staged, "new PDF")
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil })
	if err != nil || alt == target || filepath.Dir(alt) != d || filepath.Ext(alt) != ".pdf" {
		t.Fatalf("expected a separate PDF, got %q, %v", alt, err)
	}
	for path, want := range map[string]string{target: "original PDF", alt: "new PDF"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("wrong PDF at %q: %q, %v", path, data, err)
		}
	}
}

func TestPublishPDFDoesNotHideInvalidDestination(t *testing.T) {
	d := t.TempDir()
	target, staged := filepath.Join(d, "result.pdf"), filepath.Join(d, "staged.pdf")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRegressionFile(t, staged, "new PDF")
	if alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil }); err == nil || alt != "" {
		t.Fatalf("invalid destination disguised as successful export: %q, %v", alt, err)
	}
	if files, err := filepath.Glob(filepath.Join(d, "result_*.pdf")); err != nil || len(files) != 0 {
		t.Fatalf("unexpected destination: %v, %v", files, err)
	}
}

func makeLongDir(t *testing.T, base string, minUTF16 int) string {
	t.Helper()
	dir := base
	for len(utf16.Encode([]rune(dir))) < minUTF16 {
		dir = filepath.Join(dir, strings.Repeat("LongArchiveSegment_", 3)+"dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建长路径测试目录失败: %v", err)
	}
	return dir
}

func denyCurrentUserAccess(t *testing.T, target string, perms windows.ACCESS_MASK) {
	t.Helper()
	ext := winpath.ExtendedPath(target)
	origSD, err := windows.GetNamedSecurityInfo(ext, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("读取原始安全描述符失败: %v", err)
	}
	origDACL, _, err := origSD.DACL()
	if err != nil {
		t.Fatalf("读取原始 DACL 失败: %v", err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("获取当前用户 SID 失败: %v", err)
	}
	denyACL, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: perms,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(tu.User.Sid),
		},
	}}, origDACL)
	if err != nil {
		t.Fatalf("构造拒绝 ACL 失败: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(ext, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, denyACL, nil); err != nil {
		t.Fatalf("应用拒绝 ACL 失败: %v", err)
	}
	t.Cleanup(func() {
		_ = windows.SetNamedSecurityInfo(ext, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, origDACL, nil)
	})
}

func TestPublishPDFKeepsLockedLongPathOriginalAndSavesNewCopy(t *testing.T) {
	longDir := makeLongDir(t, t.TempDir(), 252)
	target := filepath.Join(longDir, "Quantum_Mechanics_zh.pdf")
	staged := filepath.Join(longDir, "staged.pdf")
	if len(utf16.Encode([]rune(target))) <= 260 {
		t.Fatalf("测试路径长度应超过 260 UTF-16 码元，实际=%d", len(utf16.Encode([]rune(target))))
	}
	writeRegressionFile(t, target, "original long PDF")
	writeRegressionFile(t, staged, "new long PDF")

	name, err := windows.UTF16PtrFromString(winpath.ExtendedPath(target))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("模拟阅读器占用长路径 PDF 失败: %v", err)
	}
	defer windows.CloseHandle(handle)

	alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil })
	if err != nil {
		t.Fatalf("超长路径被阅读器占用时应另存新文件，实际失败: %v", err)
	}
	if alt == target || strings.HasPrefix(alt, `\\?\`) || filepath.Dir(alt) != longDir || filepath.Ext(alt) != ".pdf" {
		t.Fatalf("另存返回的实际路径不符合预期: alt=%q target=%q", alt, target)
	}
	for path, want := range map[string]string{target: "original long PDF", alt: "new long PDF"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatalf("长路径另存后内容异常 %q: got=%q err=%v", path, string(data), err)
		}
	}
}

func TestPublishPDFDoesNotMisclassifyReadOnlyOrDeniedAsLocked(t *testing.T) {
	t.Run("只读属性长路径文件不误判为占用", func(t *testing.T) {
		longDir := makeLongDir(t, t.TempDir(), 252)
		target := filepath.Join(longDir, "readonly_zh.pdf")
		staged := filepath.Join(longDir, "staged.pdf")
		writeRegressionFile(t, target, "readonly PDF")
		writeRegressionFile(t, staged, "new PDF")

		extPtr, err := windows.UTF16PtrFromString(winpath.ExtendedPath(target))
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetFileAttributes(extPtr, windows.FILE_ATTRIBUTE_READONLY); err != nil {
			t.Fatalf("设置只读属性失败: %v", err)
		}
		t.Cleanup(func() {
			_ = windows.SetFileAttributes(extPtr, windows.FILE_ATTRIBUTE_NORMAL)
		})

		if isLockedPDF(target, windows.ERROR_ACCESS_DENIED) {
			t.Fatal("只读文件不应被 isLockedPDF 误判为阅读器占用")
		}
		if alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil }); err == nil || alt != "" {
			t.Fatalf("只读文件不应被当作占用另存: alt=%q err=%v", alt, err)
		}
		if data, err := os.ReadFile(target); err != nil || string(data) != "readonly PDF" {
			t.Fatalf("原始只读文件不应被改写: got=%q err=%v", string(data), err)
		}
	})

	t.Run("ACL拒绝删除的长路径文件不误判为占用", func(t *testing.T) {
		longDir := makeLongDir(t, t.TempDir(), 252)
		target := filepath.Join(longDir, "denied_zh.pdf")
		staged := filepath.Join(longDir, "staged.pdf")
		writeRegressionFile(t, target, "denied PDF")
		writeRegressionFile(t, staged, "new PDF")

		// NTFS 上父目录的 FILE_DELETE_CHILD (0x40) 可绕过子文件自身的 DENY DELETE；
		// 同时拒绝父目录的 FILE_DELETE_CHILD（保留建新文件权限）与目标文件的 DELETE，
		// 即可真实复现「覆盖目标因权限被拒、但目录本身仍可新建另存文件」的边界场景。
		const fileDeleteChild windows.ACCESS_MASK = 0x00000040
		denyCurrentUserAccess(t, longDir, fileDeleteChild)
		denyCurrentUserAccess(t, target, windows.DELETE|windows.FILE_WRITE_DATA)

		if isLockedPDF(target, windows.ERROR_ACCESS_DENIED) {
			t.Fatal("权限不足（ACL 拒绝）不应被 isLockedPDF 误判为阅读器占用")
		}
		if alt, err := publishPDF(context.Background(), staged, target, func(context.Context) error { return nil }); err == nil || alt != "" {
			t.Fatalf("权限不足不应触发占用另存: alt=%q err=%v", alt, err)
		}
		entries, err := os.ReadDir(longDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "denied_zh_") {
				t.Fatalf("权限不足时不应生成另存副本: %s", e.Name())
			}
		}
	})
}

func TestExportMDPlanPropagatesSavedAsPathOnLockedLongPDF(t *testing.T) {
	root := t.TempDir()
	srcMD := filepath.Join(root, "Quantum_Book_Sample_zh.md")
	writeRegressionFile(t, srcMD, "# 测试文档\n\n中文内容。\n")

	// 根据 NewArchivePlan 生成的实际目标 PDF 路径动态补齐目录深度，避免较短 TEMP 下不足 260 UTF-16 码元。
	archiveRoot := makeLongDir(t, filepath.Join(root, "lib"), 205)
	plan, err := NewArchivePlan(archiveRoot, srcMD)
	if err != nil {
		t.Fatalf("建立归档方案失败: %v", err)
	}
	targetPDF := filepath.Join(plan.ZhPDFDir, "Quantum_Book_Sample_zh.pdf")
	for i := 0; i < 8 && len(utf16.Encode([]rune(targetPDF))) <= 260; i++ {
		archiveRoot = makeLongDir(t, archiveRoot, len(utf16.Encode([]rune(archiveRoot)))+1)
		plan, err = NewArchivePlan(archiveRoot, srcMD)
		if err != nil {
			t.Fatalf("建立归档方案失败: %v", err)
		}
		targetPDF = filepath.Join(plan.ZhPDFDir, "Quantum_Book_Sample_zh.pdf")
	}
	if len(utf16.Encode([]rune(targetPDF))) <= 260 {
		t.Fatalf("ExportMDPlan 测试目标 PDF 长度应超过 260，实际=%d (%s)", len(utf16.Encode([]rune(targetPDF))), targetPDF)
	}
	writeRegressionFile(t, targetPDF, "locked old export")

	name, err := windows.UTF16PtrFromString(winpath.ExtendedPath(targetPDF))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("锁定目标 PDF 失败: %v", err)
	}
	defer windows.CloseHandle(handle)

	p, err := New(config.Default(), Callbacks{})
	if err != nil {
		t.Fatal(err)
	}
	p.printMarkdownFn = func(_ context.Context, _, _, staged string, _ export.MarkdownOptions, _ func(string)) (export.ExportReport, error) {
		writeRegressionFile(t, staged, "fresh saved-as export")
		return export.ExportReport{FormulaErrorsKnown: true}, nil
	}

	res, err := p.ExportMDPlan(context.Background(), srcMD, plan)
	if err != nil {
		t.Fatalf("目标超长 PDF 被占用时 ExportMDPlan 应另存成功，实际失败: %v", err)
	}
	if res.OutPDF == targetPDF || res.OutPDF == "" || strings.HasPrefix(res.OutPDF, `\\?\`) {
		t.Fatalf("ExportMDPlan 应返回真实另存路径且不含 \\\\?\\ 前缀: got=%q target=%q", res.OutPDF, targetPDF)
	}
	if data, err := os.ReadFile(targetPDF); err != nil || string(data) != "locked old export" {
		t.Fatalf("原被占用 PDF 应保持不变: got=%q err=%v", string(data), err)
	}
	if data, err := os.ReadFile(res.OutPDF); err != nil || string(data) != "fresh saved-as export" {
		t.Fatalf("返回的 OutPDF 应指向真实另存文件: path=%q got=%q err=%v", res.OutPDF, string(data), err)
	}
}

func TestIsLockedPDFDetectsLongPathUnderAccessDeniedProbe(t *testing.T) {
	longDir := makeLongDir(t, t.TempDir(), 252)
	target := filepath.Join(longDir, "AccessDeniedProbe_zh.pdf")
	if len(utf16.Encode([]rune(target))) <= 260 {
		t.Fatalf("测试路径长度应超过 260 UTF-16 码元，实际=%d", len(utf16.Encode([]rune(target))))
	}
	writeRegressionFile(t, target, "locked long pdf")

	extName, err := windows.UTF16PtrFromString(winpath.ExtendedPath(target))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(extName, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("锁定超长路径 PDF 失败: %v", err)
	}
	defer windows.CloseHandle(handle)

	// 记录实际传入 CreateFile 的路径并继续执行真实 Win32 探测，确保即使测试进程启用了长路径，
	// 去掉 winpath.ExtendedPath 适配时本用例也必然失败。
	var probedPath string
	origProbe := probeDeleteAccessFn
	probeDeleteAccessFn = func(p string) error {
		probedPath = p
		return origProbe(p)
	}
	t.Cleanup(func() { probeDeleteAccessFn = origProbe })

	// 显式走 ERROR_ACCESS_DENIED 分支，验证 isLockedPDF 经 \\?\ 扩展路径探测后返回 true
	if !isLockedPDF(target, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("超长路径 PDF 被占用时，显式进入 ERROR_ACCESS_DENIED 探测分支必须判定为已占用")
	}
	wantExtended := `\\?\` + filepath.Clean(target)
	if probedPath != wantExtended {
		t.Fatalf("CreateFile 探测必须传入 \\\\?\\ 扩展路径: got=%q want=%q", probedPath, wantExtended)
	}
}
