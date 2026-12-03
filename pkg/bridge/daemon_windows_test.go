//go:build windows

package bridge

import (
	"os/exec"
	"testing"
)

func TestDetachSysProcAttr(t *testing.T) {
	const createNoWindow = 0x08000000
	const newProcessGroup = 0x00000200
	const detachedProcess = 0x00000008

	cmd := exec.Command("agy-switch.exe", DaemonArg, `C:\data`)
	detach(cmd)

	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("expected HideWindow to be true")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("CreationFlags = 0x%x, expected CREATE_NO_WINDOW", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.CreationFlags&newProcessGroup == 0 {
		t.Fatalf("CreationFlags = 0x%x, expected CREATE_NEW_PROCESS_GROUP", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.CreationFlags&detachedProcess != 0 {
		t.Fatalf("CreationFlags = 0x%x should not include DETACHED_PROCESS", cmd.SysProcAttr.CreationFlags)
	}
}
