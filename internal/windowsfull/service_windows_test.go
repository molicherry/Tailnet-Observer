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

func TestServiceLocation(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "test directory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tailscaled.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if location("\""+path+"\" --state=synthetic", dir) != "adjacent" ||
		location("\""+path+"\"", parent) != "separate" || location("tailscaled.exe", dir) != "unknown" || location("", dir) != "unknown" {
		t.Fatal("ambiguous service classification")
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
