package quota

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/ZhangNy301/agy-switch/pkg/config"
	"github.com/ZhangNy301/agy-switch/pkg/profile"
)

func TestSplitWindowsDriveHome(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantDrive string
		wantPath  string
		wantOK    bool
	}{
		{
			name:      "standard windows temp path",
			input:     `C:\Users\alice\AppData\Local\Temp\agy-switch-usage-1`,
			wantDrive: "C:",
			wantPath:  `\Users\alice\AppData\Local\Temp\agy-switch-usage-1`,
			wantOK:    true,
		},
		{
			name:      "drive root",
			input:     `d:\`,
			wantDrive: "d:",
			wantPath:  `\`,
			wantOK:    true,
		},
		{
			name:      "drive without trailing slash",
			input:     `E:`,
			wantDrive: "E:",
			wantPath:  `\`,
			wantOK:    true,
		},
		{
			name:   "UNC path",
			input:  `\\server\share\dir`,
			wantOK: false,
		},
		{
			name:   "unix path",
			input:  `/tmp/agy-switch-usage-1`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			drive, path, ok := splitWindowsDriveHome(tc.input)
			if ok != tc.wantOK || drive != tc.wantDrive || path != tc.wantPath {
				t.Fatalf("splitWindowsDriveHome(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.input, drive, path, ok, tc.wantDrive, tc.wantPath, tc.wantOK)
			}
		})
	}
}

func TestShouldIsolateHome(t *testing.T) {
	cases := []struct {
		usingKeyringSwap bool
		goos             string
		want             bool
	}{
		{usingKeyringSwap: true, goos: "windows", want: false},
		{usingKeyringSwap: false, goos: "windows", want: true},
		{usingKeyringSwap: true, goos: "darwin", want: true},
		{usingKeyringSwap: true, goos: "linux", want: true},
		{usingKeyringSwap: false, goos: "linux", want: true},
	}

	for _, tc := range cases {
		if got := shouldIsolateHome(tc.usingKeyringSwap, tc.goos); got != tc.want {
			t.Fatalf("shouldIsolateHome(%v, %q) = %v, want %v", tc.usingKeyringSwap, tc.goos, got, tc.want)
		}
	}
}

func TestIsolatedHomeEnvOverridesAndMergeEnv(t *testing.T) {
	tmpHome := filepath.Join(t.TempDir(), "iso-home")
	overrides := isolatedHomeEnvOverrides(tmpHome)
	want := []string{
		"HOME=" + tmpHome,
		"USERPROFILE=" + tmpHome,
		"XDG_CONFIG_HOME=" + filepath.Join(tmpHome, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(tmpHome, ".local", "share"),
		"AGY_SWITCH_NO_REASSERT=1",
	}
	for _, entry := range want {
		if !slices.Contains(overrides, entry) {
			t.Fatalf("missing override %q in %v", entry, overrides)
		}
	}

	merged := mergeEnv(
		[]string{"HOME=/old", "KEEP=1"},
		[]string{"HOME=/first", "HOME=" + tmpHome, "AGY_SWITCH_NO_REASSERT=1"},
	)
	wantMerged := []string{"HOME=" + tmpHome, "KEEP=1", "AGY_SWITCH_NO_REASSERT=1"}
	if !slices.Equal(merged, wantMerged) {
		t.Fatalf("mergeEnv() = %v, want %v", merged, wantMerged)
	}
}

func TestParseCLIUsage_SkipsLeadingNoiseAndBracedLogs(t *testing.T) {
	noisy := []byte(`[info] starting {ignored-braces}
{"debug":"ignored-json"}
{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-5h","window":"5h","remaining_fraction":0.5}]}]}}}
trailing log`)
	resp, err := parseCLIUsage(noisy)
	if err != nil {
		t.Fatalf("parseCLIUsage() unexpected error: %v", err)
	}
	if resp.Command.Name != "usage" || len(resp.Command.Data.Groups) != 1 {
		t.Fatalf("unexpected parsed usage response: %+v", resp)
	}

	errPayload := []byte(`[info] {ignored}
{"status":"ERROR","command":{"name":"usage"}}`)
	if _, err := parseCLIUsage(errPayload); err == nil {
		t.Fatal("expected error for ERROR status")
	}
}

func TestClient_ResolveAgyBin_CachesAndInvalidates(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "agy")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	var findCalls atomic.Int32
	client := NewClientWithOptions(&config.Paths{DataDir: t.TempDir()}, Options{
		FindAgy: func(*config.Paths) (string, error) {
			findCalls.Add(1)
			return bin, nil
		},
	})

	for range 3 {
		got, err := client.resolveAgyBin()
		if err != nil || got != bin {
			t.Fatalf("resolveAgyBin() = (%q, %v), want %q", got, err, bin)
		}
	}
	if findCalls.Load() != 1 {
		t.Fatalf("FindAgy calls = %d, want 1 (cached)", findCalls.Load())
	}

	client.invalidateAgyBin(bin)
	got, err := client.resolveAgyBin()
	if err != nil || got != bin {
		t.Fatalf("resolveAgyBin() after invalidate = (%q, %v)", got, err)
	}
	if findCalls.Load() != 2 {
		t.Fatalf("FindAgy calls after invalidate = %d, want 2", findCalls.Load())
	}
	_ = context.Background()
	_ = profile.Token{}
}

func TestParseRefreshedToken(t *testing.T) {
	orig := []byte(`{"token":{"access_token":"old-at","refresh_token":"rt-1"}}`)
	if tok := parseRefreshedToken(orig, orig, "fallback@example.com"); tok != nil {
		t.Fatalf("expected nil when token bytes are unchanged, got %+v", tok)
	}
	if tok := parseRefreshedToken([]byte(`{broken`), orig, "fallback@example.com"); tok != nil {
		t.Fatalf("expected nil on invalid JSON, got %+v", tok)
	}
	if tok := parseRefreshedToken([]byte(`{"token":{}}`), orig, "fallback@example.com"); tok != nil {
		t.Fatalf("expected nil when token fields are empty, got %+v", tok)
	}

	refreshed := []byte(`{"token":{"access_token":"new-at","refresh_token":"rt-1"}}`)
	tok := parseRefreshedToken(refreshed, orig, "fallback@example.com")
	if tok == nil || tok.AccessToken != "new-at" || tok.Email != "fallback@example.com" {
		t.Fatalf("unexpected parsed refreshed token: %+v", tok)
	}
}
