//go:build windows

package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestLocateTargetHandlesDotNamedDirsAndNormalizesPaths(t *testing.T) {
	root := t.TempDir()
	dotDir := filepath.Join(root, "Sample Book (v1.0, ed.2)")
	if err := os.MkdirAll(dotDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "中文, Sample (v1.0, ed.2) 译文_zh.pdf")
	if err := os.WriteFile(file, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}

	var openedDir, selectedFile string
	ops := openTargetOps{
		stat: os.Stat,
		openDir: func(p string) error {
			openedDir = p
			return nil
		},
		selectFile: func(p string) error {
			selectedFile = p
			return nil
		},
	}

	slashDir := filepath.ToSlash(dotDir)
	resDir := locateTarget(slashDir, "dir", "", ops)
	if resDir.Status != "ok" || resDir.Kind != "dir" || openedDir != dotDir || selectedFile != "" {
		t.Fatalf("带点号与逗号目录应规范化后直接打开而非选中父目录: res=%+v opened=%q selected=%q", resDir, openedDir, selectedFile)
	}

	extendedFile := `\\?\` + filepath.ToSlash(file)
	resFile := locateTarget(extendedFile, "file", dotDir, ops)
	if resFile.Status != "ok" || resFile.Kind != "file" || selectedFile != file || resFile.Path != file {
		t.Fatalf("文件应去掉 \\\\?\\ 与正斜杠后走原生选中: res=%+v selected=%q", resFile, selectedFile)
	}
}

func TestLocateTargetRejectsEmptyAndMissingPathsWithoutParentJump(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "work")
	pdfDir := filepath.Join(workDir, "04_zh_pdf")
	if err := os.MkdirAll(pdfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missingPDF := filepath.Join(pdfDir, "gone_zh.pdf")
	missingDir := filepath.Join(root, "deleted_dir")

	ops := openTargetOps{
		stat: os.Stat,
		openDir: func(p string) error {
			t.Fatalf("缺失路径不应调用 openDir: %s", p)
			return nil
		},
		selectFile: func(p string) error {
			t.Fatalf("缺失路径不应调用 selectFile: %s", p)
			return nil
		},
	}

	emptyRes := locateTarget("   ", "file", workDir, ops)
	if emptyRes.Status != "missing" || emptyRes.FallbackDir != workDir {
		t.Fatalf("空路径应拒绝并返回可用兜底目录: %+v", emptyRes)
	}

	missingFileRes := locateTarget(missingPDF, "file", workDir, ops)
	if missingFileRes.Status != "missing" || missingFileRes.Path != missingPDF || missingFileRes.FallbackDir != pdfDir {
		t.Fatalf("缺失文件应返回 missing 与 04_zh_pdf 兜底目录: %+v", missingFileRes)
	}

	missingDirRes := locateTarget(missingDir, "dir", "", ops)
	if missingDirRes.Status != "missing" || missingDirRes.FallbackDir != "" {
		t.Fatalf("缺失目录不应回退到上级目录: %+v", missingDirRes)
	}
}

func TestLocateTargetSelectFailureAndExplicitFallbackDistinct(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "book")
	pdfDir := filepath.Join(workDir, "04_zh_pdf")
	if err := os.MkdirAll(pdfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(pdfDir, "book_zh.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var openedDirs []string
	a := NewApp()
	a.openOps = &openTargetOps{
		stat: os.Stat,
		selectFile: func(p string) error {
			return errors.New("mock SHOpenFolderAndSelectItems failed")
		},
		openDir: func(p string) error {
			openedDirs = append(openedDirs, p)
			return nil
		},
	}

	res := a.LocatePath(pdfPath, "file", workDir)
	if res.Status != "select_failed" || res.Path != pdfPath || res.FallbackDir != pdfDir {
		t.Fatalf("原生定位失败应返回 select_failed 与所在文件夹，不得悄悄打开目录: %+v", res)
	}
	if len(openedDirs) != 0 {
		t.Fatalf("未征得确认前不应自动打开文件夹: %v", openedDirs)
	}

	fb := a.OpenFallbackDir(res.FallbackDir, res.Path)
	if fb.Status != "opened_folder_only" || fb.Path != pdfDir {
		t.Fatalf("兜底打开所在文件夹必须标记 opened_folder_only，不得伪装成 ok: %+v", fb)
	}
	if len(openedDirs) != 1 || openedDirs[0] != pdfDir {
		t.Fatalf("兜底应直接打开 04_zh_pdf 目录: %v", openedDirs)
	}

	logs := a.GetLogTail()
	if len(logs) < 2 || !strings.Contains(logs[len(logs)-1].Msg, "未能选中") {
		t.Fatalf("诊断日志应记录定位失败与仅打开文件夹提示: %+v", logs)
	}
}

func TestLocateTargetInaccessibleAndTypeMismatch(t *testing.T) {
	root := t.TempDir()
	pdfDir := filepath.Join(root, "04_zh_pdf")
	if err := os.MkdirAll(pdfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockedFile := filepath.Join(pdfDir, "locked_zh.pdf")

	ops := openTargetOps{
		stat: func(p string) (os.FileInfo, error) {
			if strings.EqualFold(p, lockedFile) {
				return nil, &os.PathError{Op: "stat", Path: p, Err: fs.ErrPermission}
			}
			return os.Stat(p)
		},
		selectFile: func(string) error { t.Fatal("无权限不应调 selectFile"); return nil },
		openDir:    func(string) error { t.Fatal("无权限不应调 openDir"); return nil },
	}

	res := locateTarget(lockedFile, "file", root, ops)
	if res.Status != "inaccessible" || res.FallbackDir != pdfDir {
		t.Fatalf("无权限路径应返回 inaccessible: %+v", res)
	}

	dirAsFile := locateTarget(pdfDir, "file", "", ops)
	if dirAsFile.Status != "inaccessible" || dirAsFile.Kind != "dir" {
		t.Fatalf("期望文件却遇到目录时应拒绝并标明类型不匹配: %+v", dirAsFile)
	}
}

func TestOpenPathCompatibilityPreservesError(t *testing.T) {
	a := NewApp()
	a.openOps = &openTargetOps{
		stat:       os.Stat,
		selectFile: func(string) error { return nil },
		openDir:    func(string) error { return nil },
	}
	if err := a.OpenPath(filepath.Join(t.TempDir(), "missing.pdf")); err == nil {
		t.Fatal("缺失路径应通过 OpenPath 返回错误")
	}
}

func TestNativeShellParseDisplayNameHandlesCommaAndLongPath(t *testing.T) {
	root := t.TempDir()
	// 1) 中文 + 空格 + 英文逗号组合
	commaDir := filepath.Join(root, "量子力学, Vol. 1 (ed. 2)")
	if err := os.MkdirAll(commaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	commaFile := filepath.Join(commaDir, "Quantum, 导论_zh.pdf")
	if err := os.WriteFile(commaFile, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2) > 260 字符长路径（测试无 \\?\ 前缀的 SHParseDisplayName 解析，不弹窗）
	subDir := filepath.Join(root, strings.Repeat("LongArchiveFolder_", 5)+"end", "04_zh_pdf")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	need := 266 - len(subDir) - len(`\_zh.pdf`)
	if need < 20 {
		need = 20
	}
	longFile := filepath.Join(subDir, strings.Repeat("A", need)+"_zh.pdf")
	if len(longFile) <= 260 {
		t.Fatalf("测试长路径长度不足 261: len=%d", len(longFile))
	}
	if err := os.WriteFile(longFile, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"comma+cjk+space", commaFile},
		{"long>260", longFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clean, err := normalizeOpenPath(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			ptr, err := windows.UTF16PtrFromString(clean)
			if err != nil {
				t.Fatal(err)
			}
			err = runOnSTAThread(func() error {
				defer runtime.KeepAlive(ptr)
				if err := procSHParseDisplayName.Find(); err != nil {
					return err
				}
				if err := procILFree.Find(); err != nil {
					return err
				}
				var pidl uintptr
				r0, _, _ := syscall.SyscallN(
					procSHParseDisplayName.Addr(),
					uintptr(unsafe.Pointer(ptr)),
					0,
					uintptr(unsafe.Pointer(&pidl)),
					0,
					0,
				)
				if hr := int32(r0); hr < 0 {
					return formatShellError("SHParseDisplayName", hr)
				}
				if pidl == 0 {
					return errors.New("null pidl")
				}
				syscall.SyscallN(procILFree.Addr(), pidl)
				return nil
			})
			if err != nil {
				t.Fatalf("SHParseDisplayName(%s) 失败: %v", clean, err)
			}
		})
	}
}

func TestLocatePathRejectsRelativeAndMalformedPaths(t *testing.T) {
	a := NewApp()
	a.openOps = &openTargetOps{
		stat:       func(p string) (os.FileInfo, error) { t.Fatalf("非法路径不应触发 stat: %s", p); return nil, nil },
		selectFile: func(p string) error { t.Fatalf("非法路径不应触发 selectFile: %s", p); return nil },
		openDir:    func(p string) error { t.Fatalf("非法路径不应触发 openDir: %s", p); return nil },
	}

	invalidCases := []string{
		"licenses",
		"..",
		".",
		`relative\sub\dir`,
		"D:folder",
		"D:",
		`\Windows`,
		`/Windows`,
		`\\server`,
		`\\server\`,
		`\\server\..`,
		`\\.\PhysicalDrive0`,
		`\\?\relative\book_zh.pdf`,
		"D:\\Demo\\bad\npath.pdf",
	}
	for _, raw := range invalidCases {
		res := a.LocatePath(raw, "dir", "")
		if res.Status != "invalid_path" || res.FallbackDir != "" {
			t.Fatalf("非法路径 %q 应返回 invalid_path 且不附带兜底目录: %+v", raw, res)
		}
	}

	// 合法 UNC 与 \\?\UNC\ 路径应能通过严格绝对路径规范化
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{`\\fileserver\share\dir\book_zh.pdf`, `\\fileserver\share\dir\book_zh.pdf`},
		{`\\?\UNC\fileserver\share\dir\book_zh.pdf`, `\\fileserver\share\dir\book_zh.pdf`},
		{`//fileserver/share/dir/book_zh.pdf`, `\\fileserver\share\dir\book_zh.pdf`},
	} {
		got, err := normalizeOpenPath(tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("合法 UNC 规范化失败 raw=%q got=%q err=%v want=%q", tc.raw, got, err, tc.want)
		}
	}
}

func TestLocatePathTimeoutAndInFlightBusyGate(t *testing.T) {
	root := t.TempDir()
	workDir := filepath.Join(root, "book")
	pdfDir := filepath.Join(workDir, "04_zh_pdf")
	if err := os.MkdirAll(pdfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(pdfDir, "book_zh.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var selectCalls, openCalls atomic.Int32

	a := NewApp()
	a.openOps = &openTargetOps{
		stat:    os.Stat,
		timeout: 60 * time.Millisecond,
		selectFile: func(p string) error {
			n := selectCalls.Add(1)
			if n == 1 {
				close(started)
				<-release
				defer close(finished)
			}
			return nil
		},
		openDir: func(p string) error {
			openCalls.Add(1)
			return nil
		},
	}

	res := a.LocatePath(pdfPath, "file", workDir)
	if res.Status != "timeout" || res.Path != pdfPath || res.FallbackDir != "" {
		t.Fatalf("阻塞超时应返回独立 timeout 状态且不提供竞争兜底目录: %+v", res)
	}
	<-started

	// 后台系统调用未返回前，新定位与兜底打开均应被门禁拒绝，不再堆积并发调用
	busy1 := a.LocatePath(pdfPath, "file", workDir)
	if busy1.Status != "busy" {
		t.Fatalf("在途操作未结束时重复 LocatePath 应返回 busy: %+v", busy1)
	}
	busy2 := a.OpenFallbackDir(pdfDir, pdfPath)
	if busy2.Status != "busy" {
		t.Fatalf("在途操作未结束时 OpenFallbackDir 应返回 busy: %+v", busy2)
	}
	if selectCalls.Load() != 1 || openCalls.Load() != 0 {
		t.Fatalf("在途门禁生效时不应重复触发底层调用: select=%d open=%d", selectCalls.Load(), openCalls.Load())
	}

	// 放行首次调用，确认门禁释放后可恢复正常调用并记录延迟完成日志
	close(release)
	<-finished
	deadline := time.Now().Add(2 * time.Second)
	for a.openInFlight.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if a.openInFlight.Load() {
		t.Fatal("延迟调用结束后未释放在途门禁")
	}

	after := a.LocatePath(pdfPath, "file", workDir)
	if after.Status != "ok" || selectCalls.Load() != 2 {
		t.Fatalf("门禁释放后后续定位应恢复正常: res=%+v calls=%d", after, selectCalls.Load())
	}

	var sawLateLog bool
	for _, l := range a.GetLogTail() {
		if strings.Contains(l.Msg, "延迟完成") && strings.Contains(l.Msg, pdfPath) {
			sawLateLog = true
			break
		}
	}
	if !sawLateLog {
		t.Fatalf("超时后迟到完成应写入诊断日志: %+v", a.GetLogTail())
	}
}

func TestLocatePathSlowStatHitsTimeout(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "slow.pdf")
	if err := os.WriteFile(target, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	var statCalls atomic.Int32
	a := NewApp()
	a.openOps = &openTargetOps{
		timeout: 60 * time.Millisecond,
		stat: func(p string) (os.FileInfo, error) {
			if statCalls.Add(1) == 1 {
				<-release
			}
			return os.Stat(p)
		},
		selectFile: func(string) error { return nil },
		openDir:    func(string) error { return nil },
	}

	res := a.LocatePath(target, "file", root)
	if res.Status != "timeout" || res.FallbackDir != "" {
		t.Fatalf("慢 stat 应被纳入总超时窗口并返回 timeout: %+v", res)
	}
	if busy := a.LocatePath(target, "file", root); busy.Status != "busy" {
		t.Fatalf("慢 stat 尚未返回前新请求应返回 busy: %+v", busy)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for a.openInFlight.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if after := a.LocatePath(target, "file", root); after.Status != "ok" {
		t.Fatalf("慢 stat 释放后应恢复正常: %+v", after)
	}
}

func TestFormatShellErrorOmitsDuplicatedPathAndKeepsLogPath(t *testing.T) {
	root := t.TempDir()
	pdfPath := filepath.Join(root, "UniqueLongNameForDedupeCheck_zh.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := NewApp()
	a.openOps = &openTargetOps{
		stat: os.Stat,
		selectFile: func(string) error {
			return formatShellError("SHOpenFolderAndSelectItems", -2147024894) // 0x80070002
		},
		openDir: func(string) error { return nil },
	}

	res := a.LocatePath(pdfPath, "file", root)
	if res.Status != "select_failed" {
		t.Fatalf("期望 select_failed，实际: %+v", res)
	}
	if !strings.Contains(res.Message, "0x80070002") {
		t.Fatalf("前端诊断信息应保留 HRESULT 便于排查: %q", res.Message)
	}
	if strings.Contains(res.Message, "UniqueLongNameForDedupeCheck_zh.pdf") {
		t.Fatalf("前端 message 不应重复拼入完整目标路径: %q", res.Message)
	}
	logs := a.GetLogTail()
	if len(logs) == 0 || !strings.Contains(logs[len(logs)-1].Msg, pdfPath) || !strings.Contains(logs[len(logs)-1].Msg, "0x80070002") {
		t.Fatalf("后端日志应同时保留完整路径与 HRESULT 诊断: %+v", logs)
	}
}

func TestRunOnSTAThreadWaitsForCleanupBeforeReleasingInFlightGate(t *testing.T) {
	root := t.TempDir()
	pdfPath := filepath.Join(root, "cleanup_sync_zh.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fnReturned := make(chan struct{})
	cleanupEntered := make(chan struct{})
	releaseCleanup := make(chan struct{})
	cleanupDone := make(chan struct{})
	var calls atomic.Int32

	a := NewApp()
	a.openOps = &openTargetOps{
		stat:    os.Stat,
		timeout: 60 * time.Millisecond,
		selectFile: func(string) error {
			if calls.Add(1) == 1 {
				return runOnSTAThreadWithLifecycle(
					func() error {
						close(fnReturned)
						return nil
					},
					func() (bool, error) { return true, nil },
					func() {
						close(cleanupEntered)
						<-releaseCleanup
						close(cleanupDone)
					},
				)
			}
			return nil
		},
		openDir: func(string) error { return nil },
	}

	// 即使 fn() 已立即返回，只要套间清理尚未完成，runOnSTAThread 不得提前返回，外层在途门禁必须保持锁定。
	res := a.LocatePath(pdfPath, "file", root)
	<-fnReturned
	<-cleanupEntered
	if res.Status != "timeout" {
		t.Fatalf("套间清理阻塞期间应等待至超时而非提前返回成功: %+v", res)
	}
	if busy := a.LocatePath(pdfPath, "file", root); busy.Status != "busy" {
		t.Fatalf("套间清理尚未完成时，第二次定位必须仍返回 busy: %+v", busy)
	}
	if calls.Load() != 1 {
		t.Fatalf("清理未结束前不应发起第二次底层调用: calls=%d", calls.Load())
	}

	// 放行清理后，门禁释放且后续定位恢复正常
	close(releaseCleanup)
	<-cleanupDone
	deadline := time.Now().Add(2 * time.Second)
	for a.openInFlight.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if a.openInFlight.Load() {
		t.Fatal("套间清理完成后未释放在途门禁")
	}
	if after := a.LocatePath(pdfPath, "file", root); after.Status != "ok" || calls.Load() != 2 {
		t.Fatalf("清理完成释放门禁后后续定位应成功: res=%+v calls=%d", after, calls.Load())
	}
}
