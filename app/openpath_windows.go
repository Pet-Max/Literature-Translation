//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const defaultShellTimeout = 10 * time.Second

var (
	modShell32                     = windows.NewLazySystemDLL("shell32.dll")
	procSHParseDisplayName         = modShell32.NewProc("SHParseDisplayName")
	procSHOpenFolderAndSelectItems = modShell32.NewProc("SHOpenFolderAndSelectItems")
	procILFree                     = modShell32.NewProc("ILFree")

	errEmptyOpenPath   = errors.New("未记录目标路径")
	errInvalidOpenPath = errors.New("路径格式不正确，请填写完整的绝对路径（例如 D:\\目录）")
)

// OpenPathResult 描述定位文件或打开文件夹的结果，供前端区分错误原因与兜底。
type OpenPathResult struct {
	Status      string `json:"status"`                 // ok | invalid_path | missing | inaccessible | select_failed | open_failed | opened_folder_only | timeout | busy
	Kind        string `json:"kind,omitempty"`         // file | dir
	Path        string `json:"path,omitempty"`         // 规范化后的绝对路径（格式非法时保留原始去空白输入）
	FallbackDir string `json:"fallback_dir,omitempty"` // 确认可访问的所属目录（供兜底打开）
	Message     string `json:"message,omitempty"`      // 用户可读诊断说明
}

type openTargetOps struct {
	stat       func(string) (os.FileInfo, error)
	selectFile func(string) error
	openDir    func(string) error
	timeout    time.Duration
}

func defaultOpenTargetOps() openTargetOps {
	return openTargetOps{
		stat:       os.Stat,
		selectFile: selectFileNative,
		openDir:    openDirNative,
		timeout:    defaultShellTimeout,
	}
}

func (a *App) openTargetOps() openTargetOps {
	def := defaultOpenTargetOps()
	if a != nil && a.openOps != nil {
		ops := *a.openOps
		if ops.stat == nil {
			ops.stat = def.stat
		}
		if ops.selectFile == nil {
			ops.selectFile = def.selectFile
		}
		if ops.openDir == nil {
			ops.openDir = def.openDir
		}
		if ops.timeout <= 0 {
			ops.timeout = def.timeout
		}
		return ops
	}
	return def
}

// OpenPath 在资源管理器中定位文件或直接打开文件夹（保留兼容签名）。
func (a *App) OpenPath(path string) error {
	res := a.LocatePath(path, "", "")
	if res.Status == "ok" {
		return nil
	}
	if res.Path != "" {
		return fmt.Errorf("%s（%s）", res.Message, res.Path)
	}
	return errors.New(res.Message)
}

// LocatePath 校验并规范化目标路径后，按文件或目录执行 Windows 原生定位/打开。
func (a *App) LocatePath(path, expectKind, fallbackDir string) OpenPathResult {
	kind := normalizeExpectKind(expectKind)
	clean, preErrRes := preflightOpenPath(path, kind)
	if preErrRes != nil {
		if a != nil {
			a.logEmit("warn", fmt.Sprintf("定位路径未成功 [%s]（%s）：%s", preErrRes.Status, preErrRes.Path, preErrRes.Message))
		}
		return *preErrRes
	}

	ops := a.openTargetOps()
	res := a.runOpenGuarded("定位路径", clean, kind, ops.timeout, func() OpenPathResult {
		return locateTarget(path, kind, fallbackDir, ops)
	})
	if res.Status != "ok" && a != nil {
		target := res.Path
		if target == "" {
			target = strings.TrimSpace(path)
		}
		a.logEmit("warn", fmt.Sprintf("定位路径未成功 [%s]（%s）：%s", res.Status, target, res.Message))
	}
	return res
}

// OpenFallbackDir 在无法定位/选中目标文件时显式打开其所在文件夹，并返回独立状态以避免误报精准定位成功。
func (a *App) OpenFallbackDir(dirPath, targetFile string) OpenPathResult {
	clean, preErrRes := preflightOpenPath(dirPath, "dir")
	if preErrRes != nil {
		if a != nil {
			a.logEmit("warn", fmt.Sprintf("打开所在文件夹失败 [%s]（%s）：%s", preErrRes.Status, preErrRes.Path, preErrRes.Message))
		}
		return *preErrRes
	}

	ops := a.openTargetOps()
	res := a.runOpenGuarded("打开所在文件夹", clean, "dir", ops.timeout, func() OpenPathResult {
		r := locateTarget(dirPath, "dir", "", ops)
		if r.Status == "ok" {
			r.Status = "opened_folder_only"
			r.Message = "已打开所在文件夹，但未能选中目标文件"
		}
		return r
	})
	if res.Status == "opened_folder_only" {
		if a != nil {
			target := strings.TrimSpace(targetFile)
			if target != "" {
				a.logEmit("warn", fmt.Sprintf("已打开所在文件夹（%s），但未能选中文件（%s）", res.Path, target))
			} else {
				a.logEmit("warn", fmt.Sprintf("已打开所在文件夹（%s），但未能选中目标文件", res.Path))
			}
		}
		return res
	}
	if a != nil {
		target := res.Path
		if target == "" {
			target = strings.TrimSpace(dirPath)
		}
		a.logEmit("warn", fmt.Sprintf("打开所在文件夹失败 [%s]（%s）：%s", res.Status, target, res.Message))
	}
	return res
}

// runOpenGuarded 用单槽在途门禁和总超时包裹整次磁盘探测与 Shell 调用。
// 超时仅提前向前端返回「结果暂未确认」，门禁会保持到后台系统调用真正返回后才释放，
// 避免并发堆积锁定 OS 线程或重复拉起资源管理器窗口。
func (a *App) runOpenGuarded(opLabel, cleanPath, kind string, timeout time.Duration, fn func() OpenPathResult) OpenPathResult {
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	if a != nil && !a.openInFlight.CompareAndSwap(false, true) {
		return OpenPathResult{
			Status:  "busy",
			Kind:    kind,
			Path:    cleanPath,
			Message: "上一次资源管理器定位仍在进行中，请稍候后再试",
		}
	}

	done := make(chan OpenPathResult, 1)
	var timedOut atomic.Bool
	go func() {
		var res OpenPathResult
		func() {
			defer func() {
				if r := recover(); r != nil {
					res = OpenPathResult{
						Status:  "open_failed",
						Kind:    kind,
						Path:    cleanPath,
						Message: fmt.Sprintf("系统调用异常：%v", r),
					}
				}
				if a != nil {
					a.openInFlight.Store(false)
				}
			}()
			res = fn()
		}()
		if timedOut.Load() && a != nil {
			target := res.Path
			if target == "" {
				target = cleanPath
			}
			if res.Status == "ok" || res.Status == "opened_folder_only" {
				a.logEmit("info", fmt.Sprintf("%s延迟完成 [%s]（%s）", opLabel, res.Status, target))
			} else {
				a.logEmit("warn", fmt.Sprintf("%s延迟结束 [%s]（%s）：%s", opLabel, res.Status, target, res.Message))
			}
		}
		done <- res
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-done:
		return res
	case <-timer.C:
		timedOut.Store(true)
		return OpenPathResult{
			Status:  "timeout",
			Kind:    kind,
			Path:    cleanPath,
			Message: fmt.Sprintf("系统资源管理器响应较慢（超过 %s），操作仍在后台进行中且结果暂未确认，请稍候查看窗口或稍后再试", timeout),
		}
	}
}

func normalizeExpectKind(expectKind string) string {
	if expectKind == "file" || expectKind == "dir" {
		return expectKind
	}
	return ""
}

// preflightOpenPath 在无磁盘 I/O 前提前识别明显的非法路径格式（如相对路径、盘符相对路径或控制字符）。
// 空路径仍放行进入 locateTarget，以便缺失记录路径的任务在超时保护下探测 fallbackDir。
func preflightOpenPath(raw, kind string) (string, *OpenPathResult) {
	clean, err := normalizeOpenPath(raw)
	if err == nil {
		return clean, nil
	}
	if errors.Is(err, errEmptyOpenPath) {
		return "", nil
	}
	return "", &OpenPathResult{
		Status:  "invalid_path",
		Kind:    kind,
		Path:    strings.TrimSpace(raw),
		Message: err.Error(),
	}
}

func locateTarget(raw, expectKind, hintDir string, ops openTargetOps) OpenPathResult {
	kind := normalizeExpectKind(expectKind)
	clean, err := normalizeOpenPath(raw)
	if err != nil {
		if errors.Is(err, errEmptyOpenPath) {
			var fallback string
			if kind == "file" {
				fallback = pickExistingDir(ops.stat, hintDir)
			}
			return OpenPathResult{
				Status:      "missing",
				Kind:        kind,
				FallbackDir: fallback,
				Message:     err.Error(),
			}
		}
		return OpenPathResult{
			Status:  "invalid_path",
			Kind:    kind,
			Path:    strings.TrimSpace(raw),
			Message: err.Error(),
		}
	}

	fi, err := ops.stat(clean)
	if err != nil {
		var fallback string
		if kind == "file" {
			fallback = pickExistingDir(ops.stat, filepath.Dir(clean), hintDir)
		}
		if os.IsNotExist(err) {
			label := "目标路径"
			if kind == "file" {
				label = "目标文件"
			} else if kind == "dir" {
				label = "目标文件夹"
			}
			return OpenPathResult{
				Status:      "missing",
				Kind:        kind,
				Path:        clean,
				FallbackDir: fallback,
				Message:     label + "不存在或已被移动",
			}
		}
		return OpenPathResult{
			Status:      "inaccessible",
			Kind:        kind,
			Path:        clean,
			FallbackDir: fallback,
			Message:     fmt.Sprintf("无法访问目标路径：%v", err),
		}
	}

	if fi.IsDir() {
		if kind == "file" {
			return OpenPathResult{
				Status:      "inaccessible",
				Kind:        "dir",
				Path:        clean,
				FallbackDir: clean,
				Message:     "目标路径指向文件夹，而非预期的文件",
			}
		}
		if err := ops.openDir(clean); err != nil {
			return OpenPathResult{
				Status:  "open_failed",
				Kind:    "dir",
				Path:    clean,
				Message: fmt.Sprintf("打开文件夹失败：%v", err),
			}
		}
		return OpenPathResult{
			Status: "ok",
			Kind:   "dir",
			Path:   clean,
		}
	}

	if kind == "dir" {
		return OpenPathResult{
			Status:      "inaccessible",
			Kind:        "file",
			Path:        clean,
			FallbackDir: pickExistingDir(ops.stat, filepath.Dir(clean)),
			Message:     "目标路径指向文件，而非文件夹",
		}
	}

	if err := ops.selectFile(clean); err != nil {
		return OpenPathResult{
			Status:      "select_failed",
			Kind:        "file",
			Path:        clean,
			FallbackDir: pickExistingDir(ops.stat, filepath.Dir(clean), hintDir),
			Message:     fmt.Sprintf("系统资源管理器未能定位并选中文件：%v", err),
		}
	}
	return OpenPathResult{
		Status: "ok",
		Kind:   "file",
		Path:   clean,
	}
}

// normalizeOpenPath 严格校验并规范化 Windows 绝对路径，不借助当前工作目录补全相对路径。
func normalizeOpenPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errEmptyOpenPath
	}
	if strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", fmt.Errorf("路径包含无效控制字符")
	}
	if strings.HasPrefix(trimmed, `\\.\`) || strings.HasPrefix(trimmed, "//./") {
		return "", errInvalidOpenPath
	}
	normalized := stripExtendedPathPrefix(trimmed)
	if !isStrictWindowsAbs(normalized) {
		return "", errInvalidOpenPath
	}
	clean := stripExtendedPathPrefix(filepath.Clean(normalized))
	if !isStrictWindowsAbs(clean) {
		return "", errInvalidOpenPath
	}
	return clean, nil
}

// isStrictWindowsAbs 仅接受带根分隔符的盘符路径（如 D:\...）或完整 UNC 共享路径（\\server\share...），
// 拒绝相对路径（licenses、..）、盘符相对路径（D:folder）及无盘符根路径（\Windows）。
func isStrictWindowsAbs(p string) bool {
	if len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		rest := p[2:]
		if rest == "" || rest[0] == '\\' || rest[0] == '/' || rest[0] == '?' || rest[0] == '.' {
			return false
		}
		sep := strings.IndexAny(rest, `\/`)
		if sep <= 0 {
			return false
		}
		host := rest[:sep]
		afterHost := rest[sep+1:]
		if host == "" || host == "." || host == ".." || afterHost == "" {
			return false
		}
		share := afterHost
		if next := strings.IndexAny(afterHost, `\/`); next >= 0 {
			share = afterHost[:next]
		}
		return share != "" && share != "." && share != ".."
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// stripExtendedPathPrefix 去除 Windows 长路径扩展前缀（\\?\ 与 \\?\UNC\）。
// SHParseDisplayName 与 ShellExecute 等 Shell 接口不接受扩展路径前缀，须在调用前规范为普通路径。
func stripExtendedPathPrefix(path string) string {
	switch {
	case len(path) >= 8 && strings.EqualFold(path[:8], `\\?\UNC\`):
		return `\\` + path[8:]
	case strings.HasPrefix(path, `\\?\`):
		return strings.TrimPrefix(path, `\\?\`)
	default:
		return path
	}
}

func pickExistingDir(stat func(string) (os.FileInfo, error), candidates ...string) string {
	seen := make(map[string]struct{}, len(candidates))
	for _, raw := range candidates {
		clean, err := normalizeOpenPath(raw)
		if err != nil {
			continue
		}
		key := strings.ToLower(clean)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		fi, err := stat(clean)
		if err == nil && fi.IsDir() {
			return clean
		}
	}
	return ""
}

func selectFileNative(cleanPath string) error {
	pathPtr, err := windows.UTF16PtrFromString(cleanPath)
	if err != nil {
		return fmt.Errorf("路径编码失败：%w", err)
	}
	return runOnSTAThread(func() error {
		defer runtime.KeepAlive(pathPtr)
		if err := procSHParseDisplayName.Find(); err != nil {
			return fmt.Errorf("缺少 SHParseDisplayName：%w", err)
		}
		if err := procSHOpenFolderAndSelectItems.Find(); err != nil {
			return fmt.Errorf("缺少 SHOpenFolderAndSelectItems：%w", err)
		}
		if err := procILFree.Find(); err != nil {
			return fmt.Errorf("缺少 ILFree：%w", err)
		}

		var pidl uintptr
		r0, _, _ := syscall.SyscallN(
			procSHParseDisplayName.Addr(),
			uintptr(unsafe.Pointer(pathPtr)),
			0,
			uintptr(unsafe.Pointer(&pidl)),
			0,
			0,
		)
		if hr := int32(r0); hr < 0 {
			return formatShellError("SHParseDisplayName", hr)
		}
		if pidl == 0 {
			return fmt.Errorf("SHParseDisplayName 未返回项目标识")
		}
		defer syscall.SyscallN(procILFree.Addr(), pidl)

		// 文件使用 cidl=0 传完整 PIDL：Windows 会打开父目录并选中该文件。
		// 目录不得走这条路径（会误选中其父目录中的该文件夹本身），目录由 openDirNative 直接打开。
		r0, _, _ = syscall.SyscallN(procSHOpenFolderAndSelectItems.Addr(), pidl, 0, 0, 0)
		if hr := int32(r0); hr < 0 {
			return formatShellError("SHOpenFolderAndSelectItems", hr)
		}
		return nil
	})
}

func openDirNative(cleanDir string) error {
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(cleanDir)
	if err != nil {
		return fmt.Errorf("目录编码失败：%w", err)
	}
	return runOnSTAThread(func() error {
		defer runtime.KeepAlive(verbPtr)
		defer runtime.KeepAlive(dirPtr)
		if err := windows.ShellExecute(0, verbPtr, dirPtr, nil, nil, windows.SW_SHOWNORMAL); err != nil {
			return fmt.Errorf("ShellExecute(\"open\") 失败：%w", err)
		}
		return nil
	})
}

// runOnSTAThread 在独立锁定 OS 线程的 COM STA 套间内同步执行回调，
// 待底层 Shell 调用及套间清理（CoUninitialize 与线程解锁）全部完成后才返回。
func runOnSTAThread(fn func() error) error {
	return runOnSTAThreadWithLifecycle(fn, initCOMApartment, windows.CoUninitialize)
}

func runOnSTAThreadWithLifecycle(fn func() error, initFn func() (bool, error), uninitFn func()) error {
	ch := make(chan error, 1)
	go func() {
		var err error
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("STA 线程执行异常：%v", r)
			}
			ch <- err
		}()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		var needUninit bool
		needUninit, err = initFn()
		if err != nil {
			return
		}
		if needUninit && uninitFn != nil {
			defer uninitFn()
		}
		err = fn()
	}()
	return <-ch
}

func initCOMApartment() (bool, error) {
	coErr := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
	if coErr == nil {
		return true, nil
	}
	var errno syscall.Errno
	if errors.As(coErr, &errno) {
		code := uint32(errno)
		if code == 1 { // S_FALSE: 当前线程已按同套间模式初始化，仍需配对 CoUninitialize
			return true, nil
		}
		if code == uint32(windows.RPC_E_CHANGED_MODE) {
			// 线程已按其他套间模式初始化：可继续执行，但不得调用 CoUninitialize
			return false, nil
		}
	}
	return false, fmt.Errorf("CoInitializeEx 失败：%w", coErr)
}

func formatShellError(op string, hr int32) error {
	code := uint32(hr)
	return fmt.Errorf("%s 失败 (HRESULT=0x%08X: %v)", op, code, syscall.Errno(code))
}
