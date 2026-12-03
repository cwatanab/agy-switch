//go:build windows

package quota

import (
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func TestUsageFallbackSysProcAttr(t *testing.T) {
	attr := usageFallbackSysProcAttr(`"C:\Program Files\Antigravity\agy.exe" usage --json`)
	if !attr.HideWindow {
		t.Fatal("fallback HideWindow should be true")
	}
	if attr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("fallback CreationFlags = 0x%x, expected CREATE_NO_WINDOW", attr.CreationFlags)
	}
	if attr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatalf("fallback CreationFlags = 0x%x, expected CREATE_NEW_PROCESS_GROUP", attr.CreationFlags)
	}
	wantCmdLine := `"C:\Program Files\Antigravity\agy.exe" usage --json`
	if attr.CmdLine != wantCmdLine {
		t.Fatalf("fallback CmdLine = %q, want %q", attr.CmdLine, wantCmdLine)
	}
}

func TestUsageHiddenDesktopFlags(t *testing.T) {
	required := []struct {
		name string
		flag uint32
	}{
		{"EXTENDED_STARTUPINFO_PRESENT", windows.EXTENDED_STARTUPINFO_PRESENT},
		{"CREATE_UNICODE_ENVIRONMENT", windows.CREATE_UNICODE_ENVIRONMENT},
		{"CREATE_SUSPENDED", windows.CREATE_SUSPENDED},
		{"CREATE_NO_WINDOW", createNoWindow},
		{"CREATE_NEW_PROCESS_GROUP", windows.CREATE_NEW_PROCESS_GROUP},
	}
	for _, tc := range required {
		if usageHiddenDesktopFlags&tc.flag == 0 {
			t.Fatalf("usageHiddenDesktopFlags = 0x%x missing %s (0x%x)", usageHiddenDesktopFlags, tc.name, tc.flag)
		}
	}
}

func TestBuildWindowsCommandLine(t *testing.T) {
	app, cmdLine := buildWindowsCommandLine(`C:\Program Files\Antigravity\agy.exe`, []string{"usage", "--json"})
	if app != `C:\Program Files\Antigravity\agy.exe` {
		t.Fatalf("app = %q", app)
	}
	want := `"C:\Program Files\Antigravity\agy.exe" usage --json`
	if cmdLine != want {
		t.Fatalf("cmdLine = %q, want %q", cmdLine, want)
	}

	appNoSpace, cmdNoSpace := buildWindowsCommandLine(`C:\bin\agy.exe`, []string{"usage", "--json"})
	if appNoSpace != `C:\bin\agy.exe` || cmdNoSpace != `C:\bin\agy.exe usage --json` {
		t.Fatalf("got (%q, %q)", appNoSpace, cmdNoSpace)
	}

	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	for _, bin := range []string{`C:\Users\alice smith\bin\agy.cmd`, `C:\bin\agy.BAT`} {
		appCmd, cmdLineCmd := buildWindowsCommandLine(bin, []string{"usage", "--json"})
		if appCmd != comspec {
			t.Fatalf("appCmd = %q, want %q", appCmd, comspec)
		}
		if !strings.Contains(cmdLineCmd, `/d /c "`) || !strings.Contains(cmdLineCmd, bin) {
			t.Fatalf("unexpected cmdLineCmd = %q", cmdLineCmd)
		}
	}
}

func TestCreateEnvBlock(t *testing.T) {
	empty := createEnvBlock(nil)
	if len(empty) != 2 || empty[0] != 0 || empty[1] != 0 {
		t.Fatalf("empty env block = %v, want [0 0]", empty)
	}

	block := createEnvBlock([]string{"zeta=1", "", "bad\x00=x", "alpha=two", "Beta=3"})
	if len(block) < 2 || block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatalf("missing double NUL terminator: %v", block)
	}

	decoded := string(utf16.Decode(block[:len(block)-2]))
	got := strings.Split(decoded, "\x00")
	want := []string{"alpha=two", "Beta=3", "zeta=1"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d] = %q, want %q (all=%q)", i, got[i], want[i], got)
		}
	}
}
