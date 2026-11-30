//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// hideChild: дочерний GPU-процесс без собственного окна консоли.
func hideChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
