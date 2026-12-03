//go:build windows

package quota

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createNoWindow          = 0x08000000
	usageHiddenDesktopFlags = uint32(windows.EXTENDED_STARTUPINFO_PRESENT |
		windows.CREATE_UNICODE_ENVIRONMENT |
		windows.CREATE_SUSPENDED |
		createNoWindow |
		windows.CREATE_NEW_PROCESS_GROUP)
	pipeDrainTimeout = 2 * time.Second
)

var (
	errHiddenDesktopUnavailable = errors.New("hidden desktop unavailable")
	kernel32DLL                 = windows.NewLazySystemDLL("kernel32.dll")
	procCancelIoEx              = kernel32DLL.NewProc("CancelIoEx")
	user32DLL                   = windows.NewLazySystemDLL("user32.dll")
	procCreateDesktop           = user32DLL.NewProc("CreateDesktopW")
	procCloseDesktop            = user32DLL.NewProc("CloseDesktop")
	hiddenDesktopSeq            atomic.Uint64
)

func execUsageCommand(ctx context.Context, agyBin string, args, env []string, workDir string) ([]byte, []byte, error) {
	stdout, stderr, err := execUsageCommandHiddenDesktop(ctx, agyBin, args, env, workDir)
	if errors.Is(err, errHiddenDesktopUnavailable) {
		return execUsageCommandFallback(ctx, agyBin, args, env, workDir)
	}
	return stdout, stderr, err
}

func usageFallbackSysProcAttr(cmdLine string) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | windows.CREATE_NEW_PROCESS_GROUP,
		CmdLine:       cmdLine,
	}
}

func buildWindowsCommandLine(agyBin string, args []string) (string, string) {
	ext := strings.ToLower(filepath.Ext(agyBin))
	allArgs := append([]string{agyBin}, args...)
	if ext == ".cmd" || ext == ".bat" {
		comspec := os.Getenv("ComSpec")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		inner := windows.ComposeCommandLine(allArgs)
		cmdLine := windows.ComposeCommandLine([]string{comspec, "/d", "/c"}) + ` "` + inner + `"`
		return comspec, cmdLine
	}
	return agyBin, windows.ComposeCommandLine(allArgs)
}

func createEnvBlock(env []string) []uint16 {
	type envEntry struct {
		upperKey string
		raw      string
	}
	entries := make([]envEntry, 0, len(env))
	for _, kv := range env {
		if kv == "" || strings.IndexByte(kv, 0) >= 0 {
			continue
		}
		key, _, _ := strings.Cut(kv, "=")
		entries = append(entries, envEntry{
			upperKey: strings.ToUpper(key),
			raw:      kv,
		})
	}
	if len(entries) == 0 {
		return []uint16{0, 0}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].upperKey < entries[j].upperKey
	})
	var block []uint16
	for _, e := range entries {
		block = append(block, utf16.Encode([]rune(e.raw))...)
		block = append(block, 0)
	}
	block = append(block, 0)
	return block
}

func createHiddenDesktop() (windows.Handle, string, error) {
	const hiddenDesktopAccess = 0x0001 | 0x0002 | 0x0004 | 0x0040 | 0x0080 | 0x0100 | 0x00010000
	name := fmt.Sprintf("agy-switch-%d-%d", os.Getpid(), hiddenDesktopSeq.Add(1))
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, "", err
	}
	r1, _, callErr := procCreateDesktop.Call(
		uintptr(unsafe.Pointer(namePtr)),
		0,
		0,
		0,
		uintptr(hiddenDesktopAccess),
		0,
	)
	runtime.KeepAlive(namePtr)
	if r1 == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return 0, "", callErr
		}
		return 0, "", syscall.EINVAL
	}
	return windows.Handle(r1), name, nil
}

func closeHiddenDesktop(h windows.Handle) {
	if h != 0 {
		_, _, _ = procCloseDesktop.Call(uintptr(h))
	}
}

type childStdIO struct {
	nulHandle   windows.Handle
	stdoutRead  windows.Handle
	stdoutWrite windows.Handle
	stderrRead  windows.Handle
	stderrWrite windows.Handle
}

func newChildStdIO() (*childStdIO, error) {
	var stdoutRead, stdoutWrite windows.Handle
	if err := windows.CreatePipe(&stdoutRead, &stdoutWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	var stderrRead, stderrWrite windows.Handle
	if err := windows.CreatePipe(&stderrRead, &stderrWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(stdoutRead)
		_ = windows.CloseHandle(stdoutWrite)
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	nulPath, err := windows.UTF16PtrFromString("NUL")
	if err != nil {
		_ = windows.CloseHandle(stdoutRead)
		_ = windows.CloseHandle(stdoutWrite)
		_ = windows.CloseHandle(stderrRead)
		_ = windows.CloseHandle(stderrWrite)
		return nil, err
	}
	nulHandle, err := windows.CreateFile(
		nulPath,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		_ = windows.CloseHandle(stdoutRead)
		_ = windows.CloseHandle(stdoutWrite)
		_ = windows.CloseHandle(stderrRead)
		_ = windows.CloseHandle(stderrWrite)
		return nil, fmt.Errorf("open NUL: %w", err)
	}
	ioHandles := &childStdIO{
		nulHandle:   nulHandle,
		stdoutRead:  stdoutRead,
		stdoutWrite: stdoutWrite,
		stderrRead:  stderrRead,
		stderrWrite: stderrWrite,
	}
	for _, h := range ioHandles.inheritHandles() {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			ioHandles.closeWriters()
			ioHandles.closeReaders()
			return nil, fmt.Errorf("set handle inherit: %w", err)
		}
	}
	return ioHandles, nil
}

func (c *childStdIO) inheritHandles() []windows.Handle {
	return []windows.Handle{c.nulHandle, c.stdoutWrite, c.stderrWrite}
}

func (c *childStdIO) closeWriters() {
	_ = windows.CloseHandle(c.nulHandle)
	_ = windows.CloseHandle(c.stdoutWrite)
	_ = windows.CloseHandle(c.stderrWrite)
}

func (c *childStdIO) closeReaders() {
	_ = windows.CloseHandle(c.stdoutRead)
	_ = windows.CloseHandle(c.stderrRead)
}

func drainPipeOutputs(
	stdoutCh, stderrCh <-chan []byte,
	stdoutRead, stderrRead windows.Handle,
	waitDelay time.Duration,
) ([]byte, []byte) {
	var stdoutBytes, stderrBytes []byte
	var stdoutDone, stderrDone bool

	timer := time.NewTimer(waitDelay)
	defer timer.Stop()

	for !stdoutDone || !stderrDone {
		select {
		case b := <-stdoutCh:
			stdoutBytes = b
			stdoutDone = true
		case b := <-stderrCh:
			stderrBytes = b
			stderrDone = true
		case <-timer.C:
			if !stdoutDone {
				_, _, _ = procCancelIoEx.Call(uintptr(stdoutRead), 0)
			}
			if !stderrDone {
				_, _, _ = procCancelIoEx.Call(uintptr(stderrRead), 0)
			}
			grace := time.NewTimer(200 * time.Millisecond)
			for !stdoutDone || !stderrDone {
				select {
				case b := <-stdoutCh:
					stdoutBytes = b
					stdoutDone = true
				case b := <-stderrCh:
					stderrBytes = b
					stderrDone = true
				case <-grace.C:
					grace.Stop()
					return stdoutBytes, stderrBytes
				}
			}
			grace.Stop()
			return stdoutBytes, stderrBytes
		}
	}
	return stdoutBytes, stderrBytes
}

func runCreatedProcess(
	ctx context.Context,
	pi *windows.ProcessInformation,
	job windows.Handle,
	ioHandles *childStdIO,
	afterJobClose func(),
) ([]byte, []byte, error) {
	if job != 0 {
		if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}

	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		if job != 0 {
			_ = windows.TerminateJobObject(job, 1)
			_ = windows.CloseHandle(job)
		}
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		ioHandles.closeReaders()
		if afterJobClose != nil {
			afterJobClose()
		}
		return nil, nil, fmt.Errorf("resume thread: %w", err)
	}

	stdoutFile := os.NewFile(uintptr(ioHandles.stdoutRead), "stdout")
	stderrFile := os.NewFile(uintptr(ioHandles.stderrRead), "stderr")
	stdoutCh := make(chan []byte, 1)
	stderrCh := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(stdoutFile)
		_ = stdoutFile.Close()
		stdoutCh <- b
	}()
	go func() {
		b, _ := io.ReadAll(stderrFile)
		_ = stderrFile.Close()
		stderrCh <- b
	}()

	waitCh := make(chan error, 1)
	go func() {
		_, wErr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		waitCh <- wErr
	}()

	var waitErr error
	var canceled bool
	select {
	case waitErr = <-waitCh:
	case <-ctx.Done():
		canceled = true
		if job != 0 {
			_ = windows.TerminateJobObject(job, 1)
		}
		_ = windows.TerminateProcess(pi.Process, 1)
		<-waitCh
	}

	var exitCode uint32
	var exitErr error
	if !canceled {
		exitErr = windows.GetExitCodeProcess(pi.Process, &exitCode)
	}

	if job != 0 {
		if !canceled {
			_ = windows.TerminateJobObject(job, 0)
		}
		_ = windows.CloseHandle(job)
	}

	stdoutBytes, stderrBytes := drainPipeOutputs(
		stdoutCh, stderrCh,
		ioHandles.stdoutRead, ioHandles.stderrRead,
		pipeDrainTimeout,
	)

	_ = windows.CloseHandle(pi.Thread)
	_ = windows.CloseHandle(pi.Process)
	if afterJobClose != nil {
		afterJobClose()
	}

	if canceled {
		return stdoutBytes, stderrBytes, ctx.Err()
	}
	if waitErr != nil {
		return stdoutBytes, stderrBytes, fmt.Errorf("wait process: %w", waitErr)
	}
	if exitErr != nil {
		return stdoutBytes, stderrBytes, fmt.Errorf("get exit code: %w", exitErr)
	}
	if exitCode != 0 {
		return stdoutBytes, stderrBytes, fmt.Errorf("exit status %d", exitCode)
	}
	return stdoutBytes, stderrBytes, nil
}

func execUsageCommandHiddenDesktop(ctx context.Context, agyBin string, args, env []string, workDir string) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	hDesktop, desktopName, err := createHiddenDesktop()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errHiddenDesktopUnavailable, err)
	}
	desktopClosed := false
	closeDesktopOnce := func() {
		if !desktopClosed {
			desktopClosed = true
			closeHiddenDesktop(hDesktop)
		}
	}
	defer closeDesktopOnce()

	ioHandles, err := newChildStdIO()
	if err != nil {
		return nil, nil, err
	}

	al, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		ioHandles.closeWriters()
		ioHandles.closeReaders()
		return nil, nil, fmt.Errorf("init proc thread attribute list: %w", err)
	}
	defer al.Delete()

	handles := ioHandles.inheritHandles()
	if err := al.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0]),
	); err != nil {
		ioHandles.closeWriters()
		ioHandles.closeReaders()
		return nil, nil, fmt.Errorf("update handle list attribute: %w", err)
	}

	desktopPtr, err := windows.UTF16PtrFromString(desktopName)
	if err != nil {
		ioHandles.closeWriters()
		ioHandles.closeReaders()
		return nil, nil, err
	}
	appName, cmdLine := buildWindowsCommandLine(agyBin, args)
	appPtr, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		ioHandles.closeWriters()
		ioHandles.closeReaders()
		return nil, nil, err
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		ioHandles.closeWriters()
		ioHandles.closeReaders()
		return nil, nil, err
	}

	var dirPtr *uint16
	if workDir != "" {
		dirPtr, err = windows.UTF16PtrFromString(workDir)
		if err != nil {
			ioHandles.closeWriters()
			ioHandles.closeReaders()
			return nil, nil, err
		}
	}

	envBlock := createEnvBlock(env)

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	si.StartupInfo.Desktop = desktopPtr
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW
	si.StartupInfo.ShowWindow = windows.SW_HIDE
	si.StartupInfo.StdInput = ioHandles.nulHandle
	si.StartupInfo.StdOutput = ioHandles.stdoutWrite
	si.StartupInfo.StdErr = ioHandles.stderrWrite
	si.ProcThreadAttributeList = al.List()

	job := createKillOnCloseJob()
	var pi windows.ProcessInformation
	err = windows.CreateProcess(
		appPtr,
		cmdLinePtr,
		nil,
		nil,
		true,
		usageHiddenDesktopFlags,
		&envBlock[0],
		dirPtr,
		&si.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(al)
	runtime.KeepAlive(handles)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(&si)
	runtime.KeepAlive(desktopPtr)
	runtime.KeepAlive(appPtr)
	runtime.KeepAlive(cmdLinePtr)
	runtime.KeepAlive(dirPtr)

	ioHandles.closeWriters()

	if err != nil {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		ioHandles.closeReaders()
		return nil, nil, fmt.Errorf("create process: %w", err)
	}

	return runCreatedProcess(ctx, &pi, job, ioHandles, closeDesktopOnce)
}

func execUsageCommandFallback(ctx context.Context, agyBin string, args, env []string, workDir string) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	appName, cmdLine := buildWindowsCommandLine(agyBin, args)
	cmd := exec.CommandContext(ctx, appName)
	cmd.SysProcAttr = usageFallbackSysProcAttr(cmdLine)
	cmd.Env = env
	if workDir != "" {
		cmd.Dir = workDir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = pipeDrainTimeout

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
