//go:build !windows

package export

import "os/exec"

func configureHiddenCmd(cmd *exec.Cmd) {}
