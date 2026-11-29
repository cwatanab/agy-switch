//go:build windows

package quota

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestUsageSysProcAttr(t *testing.T) {
	inherit := usageSysProcAttr(true)
	if inherit.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Fatalf("inherit CreationFlags = 0x%x, expected CREATE_NEW_PROCESS_GROUP", inherit.CreationFlags)
	}
	if inherit.CreationFlags&createNoWindow != 0 {
		t.Fatalf("inherit CreationFlags = 0x%x should not include CREATE_NO_WINDOW", inherit.CreationFlags)
	}
	if inherit.HideWindow {
		t.Fatal("inherit HideWindow should be false")
	}

	hidden := usageSysProcAttr(false)
	if hidden.CreationFlags&createNoWindow == 0 {
		t.Fatalf("hidden CreationFlags = 0x%x, expected CREATE_NO_WINDOW", hidden.CreationFlags)
	}
	if !hidden.HideWindow {
		t.Fatal("hidden HideWindow should be true")
	}
}
