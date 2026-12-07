//go:build windows

package export

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureHiddenCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
