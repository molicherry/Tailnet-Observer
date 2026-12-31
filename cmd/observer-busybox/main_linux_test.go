package main

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"testing"
	"time"
)

// Model root/Linux metadata without requiring root or touching /opt.
type busyBoxInfo struct {
	mode fs.FileMode
	stat *syscall.Stat_t
}

func (i busyBoxInfo) Name() string       { return "sample" }
func (i busyBoxInfo) Size() int64        { return 1 }
func (i busyBoxInfo) Mode() fs.FileMode  { return i.mode }
func (i busyBoxInfo) ModTime() time.Time { return time.Time{} }
func (i busyBoxInfo) IsDir() bool        { return i.mode.IsDir() }
func (i busyBoxInfo) Sys() any {
	if i.stat == nil {
		return nil
	}
	return i.stat
}

func TestBusyBoxFilePolicy(t *testing.T) {
	for _, test := range []struct {
		name string
		mode fs.FileMode
		want bool
	}{
		{".", os.ModeDir | 0755, true},
		{"bin", os.ModeDir | 0700, true},
		{"licenses", os.ModeDir | 0770, false},
		{"licenses", os.ModeDir | 0600, false},
		{"bin/tailscale", 0700, true},
		{"bin/tailscale", 0755, true},
		{"bin/tailscale", 0600, false},
		{"bin/tailscaled", 0775, false},
		{"bin/tailscaled", 0702, false},
		{"bin/tailscaled", os.ModeSymlink | 0700, false},
		{"bin/tailscaled", os.ModeSetuid | 0700, false},
		{"bin/tailscaled", os.ModeSetgid | 0700, false},
		{"bin/tailscaled", os.ModeDevice | 0700, false},
		{"bin/tailnet-observer", 0100, false},
		{"README.md", 0600, true},
		{"BUILD.txt", 0644, true},
		{"SHA256SUMS", 0601, false},
		{"SHA256SUMS", os.ModeNamedPipe | 0600, false},
		{"SHA256SUMS", os.ModeSticky | 0600, false},
	} {
		info := busyBoxInfo{test.mode, &syscall.Stat_t{Nlink: 1}}
		if safeFile(test.name, info) != test.want {
			t.Errorf("wrong permissions decision for %s mode %v", test.name, test.mode)
		}
	}
	for _, st := range []*syscall.Stat_t{nil, {}, {Nlink: 2}, {Uid: 1000, Nlink: 1}, {Gid: 1000, Nlink: 1}} {
		if safeFile("bin/tailscaled", busyBoxInfo{0700, st}) {
			t.Errorf("accepted unexpected ownership or links: %+v", st)
		}
	}
}

func TestBusyBoxNoImplicitServiceOperations(t *testing.T) {
	for _, args := range [][]string{nil, {"start"}, {"stop"}, {"restart"}, {"migrate"}, {"full-join"}, {"up"}, {"down"}, {"login"}, {"prepare", "--force"}, {"status", "--socket"}} {
		if err := execute(t.Context(), args); !errors.Is(err, errAction) {
			t.Errorf("unexpected result for %q: %v", args, err)
		}
	}
	// The test binary is outside the two deployment locations. In particular,
	// the prepare branch must not attempt a rename from an arbitrary directory.
	for _, cmd := range []string{"prepare", "check", "verify", "status"} {
		if err := execute(t.Context(), []string{cmd}); !errors.Is(err, errEnvironment) {
			t.Errorf("accepted unexpected executable for %q: %v", cmd, err)
		}
	}
}
