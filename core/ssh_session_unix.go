//go:build !windows

package core

import (
	"os/exec"
	"syscall"
)

const windowsSession = false

func detachAgent(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
