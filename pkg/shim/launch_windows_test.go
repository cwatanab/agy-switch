//go:build windows

package shim

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestBuildLaunchCommandLine(t *testing.T) {
	app, cmdLine := buildLaunchCommandLine(`C:\Program Files\Antigravity\agy.exe`, []string{"--model", "gemini"})
	if app != `C:\Program Files\Antigravity\agy.exe` {
		t.Fatalf("app = %q", app)
	}
	want := `"C:\Program Files\Antigravity\agy.exe" --model gemini`
	if cmdLine != want {
		t.Fatalf("cmdLine = %q, want %q", cmdLine, want)
	}

	appNoArgs, cmdNoArgs := buildLaunchCommandLine(`C:\bin\agy.exe`, nil)
	if appNoArgs != `C:\bin\agy.exe` || cmdNoArgs != `C:\bin\agy.exe` {
		t.Fatalf("got (%q, %q)", appNoArgs, cmdNoArgs)
	}

	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	for _, bin := range []string{`C:\Users\alice smith\bin\agy.cmd`, `C:\bin\agy.BAT`} {
		appCmd, cmdLineCmd := buildLaunchCommandLine(bin, nil)
		if appCmd != comspec {
			t.Fatalf("appCmd = %q, want %q", appCmd, comspec)
		}
		if !strings.Contains(cmdLineCmd, `/d /c "`) || !strings.Contains(cmdLineCmd, bin) {
			t.Fatalf("unexpected cmdLineCmd = %q", cmdLineCmd)
		}
	}
}

func TestNewRealAgyCmd_InheritsConsole(t *testing.T) {
	env := []string{"FOO=bar", "HTTPS_PROXY=http://127.0.0.1:8080"}
	cmd := newRealAgyCmd(`C:\Program Files\Antigravity\agy.exe`, []string{"--model", "gemini"}, env)
	if cmd.Stdin != os.Stdin || cmd.Stdout != os.Stdout || cmd.Stderr != os.Stderr {
		t.Fatal("expected stdio to be attached to current console")
	}
	if cmd.SysProcAttr == nil {
		t.Fatal("expected non-nil SysProcAttr")
	}
	if cmd.SysProcAttr.CreationFlags != 0 {
		t.Fatalf("CreationFlags = 0x%x, want 0 (same console, no new window or process group)", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow should be false")
	}
	if want := `"C:\Program Files\Antigravity\agy.exe" --model gemini`; cmd.SysProcAttr.CmdLine != want {
		t.Fatalf("CmdLine = %q, want %q", cmd.SysProcAttr.CmdLine, want)
	}
	if !slices.Equal(cmd.Env, env) {
		t.Fatalf("Env = %v, want %v", cmd.Env, env)
	}

	cmdBat := newRealAgyCmd(`C:\Users\alice smith\bin\agy.cmd`, []string{"--help"}, env)
	if cmdBat.SysProcAttr == nil || cmdBat.SysProcAttr.CreationFlags != 0 || cmdBat.SysProcAttr.HideWindow {
		t.Fatalf("unexpected SysProcAttr for .cmd: %+v", cmdBat.SysProcAttr)
	}
	if !strings.Contains(cmdBat.SysProcAttr.CmdLine, `/d /c "`) ||
		!strings.Contains(cmdBat.SysProcAttr.CmdLine, `C:\Users\alice smith\bin\agy.cmd`) ||
		!strings.Contains(cmdBat.SysProcAttr.CmdLine, `--help`) {
		t.Fatalf("unexpected CmdLine for .cmd: %q", cmdBat.SysProcAttr.CmdLine)
	}
}
