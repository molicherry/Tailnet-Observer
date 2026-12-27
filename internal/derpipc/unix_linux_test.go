package derpipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type localCheck struct {
	Count int `json:"count"`
}

// Exercise a real SO_PEERCRED check. This needs no root, other account,
// daemon or well-known socket. Socket file permissions alone never authorize.
func TestUnixPeerCheck(t *testing.T) {
	self := uint32(os.Geteuid())
	for _, tc := range []struct {
		name  string
		uid   uint32
		allow bool
	}{{"current", self, true}, {"other", self ^ 1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0711); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "rpc")
			var hits atomic.Int32
			fn := func(ctx context.Context, buf []byte) (any, error) {
				hits.Add(1)
				var request localCheck
				if err := Decode(buf, &request); err != nil {
					return nil, err
				}
				return localCheck{Count: request.Count + 1}, ctx.Err()
			}
			l, h, err := Listen(path, tc.uid, fn)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- Serve(ctx, l, h) }()
			defer func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Errorf("listener: %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Error("Unix server failed to drain")
				}
			}()
			info, err := os.Lstat(path)
			if err != nil || info.Mode().Perm() != 0666 || info.Mode().Type() != os.ModeSocket {
				t.Fatal("unexpected endpoint type or mode", err)
			}
			if other, _, err := Listen(path, tc.uid, fn); err == nil {
				other.Close()
				t.Fatal("replaced a live listener")
			}
			var reply localCheck
			err = Call(ctx, path, localCheck{Count: 5}, &reply)
			if tc.allow {
				if err != nil || reply.Count != 6 || hits.Load() != 1 {
					t.Fatalf("authorized client did not complete: reply=%v hits=%d err=%v", reply, hits.Load(), err)
				}
			} else if err == nil || hits.Load() != 0 || reply.Count != 0 {
				t.Fatal("unauthorized client reached the handler")
			}
			if err := os.Chmod(dir, 0777); err != nil {
				t.Fatal(err)
			}
			if err := Call(ctx, path, localCheck{}, &reply); !errors.Is(err, ErrDenied) {
				t.Fatal("request to endpoint in writable directory", err)
			}
		})
	}
}

func TestUnixSocketRecovery(t *testing.T) {
	dir := t.TempDir()
	uid := uint32(os.Geteuid())
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rpc")
	refuse := func() {
		t.Helper()
		if l, _, err := Listen(path, uid, nil); !errors.Is(err, ErrDenied) {
			if l != nil {
				l.Close()
			}
			t.Fatal("not a stale socket", err)
		}
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	refuse()
	kept := filepath.Join(dir, "keep")
	if err := os.Rename(path, kept); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, path); err != nil {
		t.Fatal(err)
	}
	refuse()
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal("clobbered a non-socket")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0770); err != nil {
		t.Fatal(err)
	}
	refuse()
	if !owned(path, os.ModeSocket, uid) {
		t.Fatal("removed socket under untrusted directory")
	}
	if err := os.Chmod(dir, 0711); err != nil {
		t.Fatal(err)
	}
	l, _, err := Listen(path, uid, nil)
	if err != nil {
		t.Fatal("stale recovery:", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket left after clean shutdown")
	}
}
