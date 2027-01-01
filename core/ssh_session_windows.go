package core

import (
	"golang.org/x/sys/windows"
	"os/exec"
	"syscall"
)

const windowsSession = true

func detachAgent(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}
