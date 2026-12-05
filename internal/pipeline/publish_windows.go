package pipeline

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"

	"literature-translation/internal/winpath"
)

var probeDeleteAccessFn = probeDeleteAccessWindows

func probeDeleteAccessWindows(probePath string) error {
	name, err := windows.UTF16PtrFromString(probePath)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err == nil {
		_ = windows.CloseHandle(handle)
	}
	return err
}

func isLockedPDF(target string, renameErr error) bool {
	if errors.Is(renameErr, windows.ERROR_SHARING_VIOLATION) || errors.Is(renameErr, windows.ERROR_LOCK_VIOLATION) {
		return true
	}
	if !errors.Is(renameErr, windows.ERROR_ACCESS_DENIED) {
		return false
	}
	// MoveFileEx can also report ACCESS_DENIED for a target held open without
	// delete sharing. Probe for DELETE access without altering the file so an
	// actual permissions failure or a non-file destination is not masked.
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	// 超过传统 260 字符上限的已存在文件，os.Lstat 会由标准库自动加 \\?\，
	// 此处直接调用 windows.CreateFile 也需统一走扩展路径，避免在未启用长路径的进程中误报 PATH_NOT_FOUND。
	err = probeDeleteAccessFn(winpath.ExtendedPath(target))
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
