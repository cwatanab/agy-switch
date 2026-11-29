//go:build windows

package shim

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func buildLaunchCommandLine(realAgy string, args []string) (string, string) {
	ext := strings.ToLower(filepath.Ext(realAgy))
	allArgs := append([]string{realAgy}, args...)
	if ext == ".cmd" || ext == ".bat" {
		comspec := os.Getenv("ComSpec")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		inner := windows.ComposeCommandLine(allArgs)
		cmdLine := windows.ComposeCommandLine([]string{comspec, "/d", "/c"}) + ` "` + inner + `"`
		return comspec, cmdLine
	}
	return realAgy, windows.ComposeCommandLine(allArgs)
}

func newRealAgyCmd(realAgy string, args []string, env []string) *exec.Cmd {
	appName, cmdLine := buildLaunchCommandLine(realAgy, args)
	cmd := exec.Command(appName)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: cmdLine,
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = env
	return cmd
}

func startRealAgyProcess(realAgy string, args []string, env []string) error {
	cmd := newRealAgyCmd(realAgy, args, env)

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt)
	defer signal.Stop(sigChan)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", realAgy, err)
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-sigChan:
			}
		}
	}()

	return cmd.Wait()
}
