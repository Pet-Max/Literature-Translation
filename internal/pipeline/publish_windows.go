package pipeline

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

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
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return false
	}
	handle, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err == nil {
		_ = windows.CloseHandle(handle)
	}
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
