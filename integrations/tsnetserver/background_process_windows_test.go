//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Exercise the actual NT single-writer lock and DPAPI boundary using a
// disposable profile. No live daemon, network, account or SCM registration.
func TestBackgroundCrashReleasesOnlyOwnProfile(t *testing.T) {
	const child = "OBSERVER_TEST_BACKGROUND_CRASH_CHILD"
	const marker = "synthetic approval record"
	if root := os.Getenv(child); root != "" {
		if !filepath.IsAbs(root) || filepath.Base(root) != "crash-writer" || checkLiteDir(root, false) != nil {
			t.Fatal("invalid test profile")
		}
		lock, e := lockLite(root)
		if e != nil {
			t.Fatal("cannot obtain child lock")
		}
		if other, e := lockLite(root); e == nil {
			if other.Close() != nil {
				t.Error("duplicate close")
			}
			t.Fatal("second writer")
		}
		blob, err := dpapi([]byte(marker), root, "background-test", true)
		if err != nil {
			t.Fatal("seal")
		}
		out, e := os.OpenFile(filepath.Join(root, "synthetic.dat"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			t.Fatal("marker create")
		}
		if n, err := out.Write(blob); err != nil || n != len(blob) || out.Sync() != nil || out.Close() != nil {
			t.Fatal("marker write")
		}
		runtime.KeepAlive(lock)
		// Simulate an abrupt worker exit with no deferred cleanup.
		os.Exit(27)
	}
	root := filepath.Join(t.TempDir(), "crash-writer")
	if checkLiteDir(root, true) != nil {
		t.Fatal("private test directory")
	}
	run, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	self, e := os.Executable()
	if e != nil {
		t.Fatal("no test executable")
	}
	cmd := exec.CommandContext(run, self, "-test.run=^TestBackgroundCrashReleasesOnlyOwnProfile$")
	cmd.Env = append(os.Environ(), child+"="+root)
	var ended *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &ended) || ended.ExitCode() != 27 || run.Err() != nil {
		t.Fatalf("unexpected crash result %v", err)
	}
	if checkLiteDir(root, false) != nil {
		t.Fatal("directory privacy lost")
	}
	lock, err := lockLite(root)
	if err != nil {
		t.Fatal("lock not recovered")
	}
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error("lock close")
		}
	}()
	blob, e := os.ReadFile(filepath.Join(root, "synthetic.dat"))
	if e != nil {
		t.Fatal("no marker")
	}
	data, e := dpapi(blob, root, "background-test", false)
	if e != nil || string(data) != marker {
		t.Fatal("reopen failed")
	}
	if _, e = dpapi(blob, root+"-another-generation", "background-test", false); e == nil {
		t.Fatal("generation change reused data")
	}
}
