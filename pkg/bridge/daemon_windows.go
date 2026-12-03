//go:build windows

package bridge

import (
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	const newProcessGroup = 0x00000200
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | newProcessGroup,
	}
}
