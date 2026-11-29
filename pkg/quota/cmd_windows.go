//go:build windows

package quota

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const createNoWindow = 0x08000000

var (
	kernel32DLL               = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleProcessList = kernel32DLL.NewProc("GetConsoleProcessList")
	procGetConsoleWindow      = kernel32DLL.NewProc("GetConsoleWindow")
)

func hasAttachedConsole() bool {
	var pid uint32
	r1, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&pid)), 1)
	runtime.KeepAlive(&pid)
	if r1 > 0 {
		return true
	}
	hwnd, _, _ := procGetConsoleWindow.Call()
	return hwnd != 0
}

func usageSysProcAttr(inheritConsole bool) *syscall.SysProcAttr {
	if inheritConsole {
		return &syscall.SysProcAttr{
			CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
		}
	}
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

func execUsageCommand(ctx context.Context, agyBin string, args, env []string, workDir string) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	cmd := exec.CommandContext(ctx, agyBin, args...)
	cmd.SysProcAttr = usageSysProcAttr(hasAttachedConsole())
	cmd.Env = env
	if workDir != "" {
		cmd.Dir = workDir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second

	var jobMu sync.Mutex
	job := createKillOnCloseJob()
	terminateAndCloseJob := func(exitCode uint32) {
		jobMu.Lock()
		h := job
		job = 0
		jobMu.Unlock()
		if h != 0 {
			_ = windows.TerminateJobObject(h, exitCode)
			_ = windows.CloseHandle(h)
		}
	}

	cmd.Cancel = func() error {
		terminateAndCloseJob(1)
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}

	if err := cmd.Start(); err != nil {
		terminateAndCloseJob(1)
		return nil, nil, err
	}

	jobMu.Lock()
	if job != 0 {
		if err := assignPIDToJob(job, cmd.Process.Pid); err != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}
	jobMu.Unlock()

	err := cmd.Wait()
	terminateAndCloseJob(0)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return stdout.Bytes(), stderr.Bytes(), ctxErr
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

func createKillOnCloseJob() windows.Handle {
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var limit windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		j,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limit)),
		uint32(unsafe.Sizeof(limit)),
	); err != nil {
		_ = windows.CloseHandle(j)
		return 0
	}
	return j
}

func assignPIDToJob(job windows.Handle, pid int) error {
	if pid <= 0 {
		return windows.ERROR_INVALID_PARAMETER
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(proc)
	return windows.AssignProcessToJobObject(job, proc)
}
