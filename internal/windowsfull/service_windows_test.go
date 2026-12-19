package windowsfull

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// Windows runners may supply an 8.3 alias in TEMP. Only resolve the test
// harness's directory, never an image path passed to the production checks.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestServiceLocation(t *testing.T) {
	parent := canonicalTempDir(t)
	dir := filepath.Join(parent, "test directory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tailscaled.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, binary, root, want string }{
		{"adjacent", "\"" + path + "\" --state=synthetic", dir, "adjacent"},
		{"separate", "\"" + path + "\"", parent, "separate"},
		{"relative", "tailscaled.exe", dir, "unknown"},
		{"empty", "", dir, "unknown"},
		{"noncanonical", "\"" + dir + `\.\tailscaled.exe"`, dir, "unknown"},
	} {
		if got := location(tc.binary, tc.root); got != tc.want {
			t.Errorf("%s service location = %q, want %q", tc.name, got, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := LocalService(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("SCM query after cancellation")
	}
}

func TestServiceStartupIsConfigurationOnly(t *testing.T) {
	for _, tc := range []struct {
		cfg  *mgr.Config
		want string
	}{
		{nil, "unknown"},
		{&mgr.Config{}, "unknown"},
		{&mgr.Config{StartType: windows.SERVICE_AUTO_START}, "automatic"},
		{&mgr.Config{StartType: windows.SERVICE_AUTO_START, DelayedAutoStart: true}, "delayed"},
		{&mgr.Config{StartType: windows.SERVICE_DEMAND_START}, "manual"},
		{&mgr.Config{StartType: windows.SERVICE_DISABLED}, "disabled"},
	} {
		if serviceStartup(tc.cfg) != tc.want {
			t.Errorf("expected %s", tc.want)
		}
	}
}
