package derpservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestEnrollmentPublication(t *testing.T) {
	for _, mode := range []string{"reject", "cancel", "nostate", "weak", "changed", "ok"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := filepath.Join(dir, "vpn")
			me := identity{scope: d.Hash("test")}
			err := stageNode(ctx, dir, "relay", func(live context.Context, tmp string) (identity, error) {
				if _, e := os.Lstat(ready); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("early publication")
				}
				file := filepath.Join(tmp, "tailscaled.state")
				if mode != "nostate" {
					if err := os.WriteFile(file, []byte("synthetic"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				switch mode {
				case "reject":
					return me, errors.New("login refused")
				case "weak":
					if err := os.Chmod(file, 0644); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "changed":
					if err := os.Mkdir(ready, 0700); err != nil {
						t.Fatal(err)
					}
				}
				return me, nil
			})
			if (err == nil) != (mode == "ok") {
				t.Fatal("incorrect enrollment result")
			}
			files, e := os.ReadDir(dir)
			if e != nil {
				t.Fatal(e)
			}
			if mode != "ok" && mode != "changed" {
				if len(files) != 0 {
					t.Fatal("failed attempt left state")
				}
				return
			}
			if len(files) != 1 || files[0].Name() != "vpn" {
				t.Fatal("unexpected entries")
			}
			if mode == "changed" {
				f, e := os.ReadDir(ready)
				if e != nil || len(f) != 0 {
					t.Fatal("overwrote state")
				}
				return
			}
			var p registered
			if err := derpipc.Load(filepath.Join(ready, "joined.json"), &p); err != nil || p.Name != "relay" || p.Scope != me.scope {
				t.Fatal("receipt")
			}
			if err := stageNode(ctx, dir, "relay", func(context.Context, string) (identity, error) { t.Fatal("reauthorized"); return identity{}, nil }); err == nil {
				t.Fatal("replaced")
			}
		})
	}
}

func TestEnrollmentDoesNotPublishAtDeadline(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := pendingDeadline{t.Context(), time.Now().Add(time.Second)}
		called := false
		err := stageNode(ctx, dir, "relay", func(live context.Context, tmp string) (identity, error) {
			called = true
			if err := os.WriteFile(filepath.Join(tmp, "tailscaled.state"), []byte("synthetic"), 0600); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Until(ctx.at))
			if live.Err() != nil {
				t.Fatal("deadline notification was not delayed")
			}
			return identity{scope: d.Hash("test")}, nil
		})
		if !called || !errors.Is(err, errNotMember) {
			t.Fatal("missing rejection of expired enrollment")
		}
	})
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("expired enrollment left state or receipt")
	}
}
