//go:build !windows

package shim

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func newRealAgyCmd(realAgy string, args []string, env []string) *exec.Cmd {
	cmd := exec.Command(realAgy, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = env
	return cmd
}

func startRealAgyProcess(realAgy string, args []string, env []string) error {
	argv := append([]string{realAgy}, args...)
	if err := syscall.Exec(realAgy, argv, env); err != nil {
		return fmt.Errorf("exec %s: %w", realAgy, err)
	}
	return nil
}
