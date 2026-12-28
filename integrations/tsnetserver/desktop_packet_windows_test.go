//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestPacketDesktopOneShotPrivatePipe(t *testing.T) {
	q := windowsfull.PacketGrant{Binding: windowsfull.MonitorHello{'T', 'O', 'F', '1', 76}, Peer: "other", SystemDNS: true, Address: netip.MustParseAddr("100.64.27.3"), Witness: [32]byte{2}}
	raw, e := q.Frame()
	if e != nil {
		t.Fatal(e)
	}
	for _, mode := range []string{"exact", "too-long", "truncated", "revoked", "other-version"} {
		t.Run(mode, func(t *testing.T) {
			in, write, e := os.Pipe()
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() {
				if e := in.Close(); e != nil {
					t.Error(e)
				}
				if e := write.Close(); e != nil && !errors.Is(e, os.ErrClosed) {
					t.Error(e)
				}
			})
			p := append([]byte(nil), raw...)
			ctx, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			switch mode {
			case "too-long":
				p = append(p, 1)
			case "other-version":
				p[2] = 'V'
			case "truncated":
				p = p[:len(p)-1]
			case "revoked":
				stop()
			}
			if _, e := write.Write(p); e != nil {
				t.Fatal(e)
			}
			if mode == "truncated" {
				if e := write.Close(); e != nil {
					t.Fatal(e)
				}
			}
			got, ok := desktopPacketGrant(ctx, in)
			if mode != "exact" {
				if ok {
					t.Fatal("invalid grant")
				}
				return
			}
			if !ok || got != q {
				t.Fatal("valid grant")
			}
			permit := func(c context.Context) bool { n, alive := availableGrant(in); return alive && n == 0 && c.Err() == nil }
			worker, done := watchLocalGrant(ctx, permit)
			defer done()
			if !permit(worker) {
				t.Fatal("early close")
			}
			if e := write.Close(); e != nil {
				t.Fatal(e)
			}
			select {
			case <-worker.Done():
				if ctx.Err() != nil || !errors.Is(worker.Err(), context.Canceled) {
					t.Fatal("parent close not honored")
				}
			case <-time.After(650 * time.Millisecond):
				t.Fatal("retained invalid authority")
			}
		})
	}
}

func TestPacketDesktopUsesSelectedWriterReadOnly(t *testing.T) {
	store, choice, saved, _ := startupFixture(t, false)
	for _, dir := range []string{store.base, choice.root} {
		held, e := lockLite(dir)
		if e != nil {
			t.Fatal(e)
		}
		defer func() {
			if e := held.Close(); e != nil {
				t.Error(e)
			}
		}()
	}
	got, c, ok := packetProfile(t.Context(), store)
	if !ok || got != choice || c.Token != "" || c.AgentID != saved.AgentID || saved.Token == "" {
		t.Fatal("wrong desktop grant")
	}
	for _, allowed := range []bool{false, true} {
		r := desktopPacketRun(t.Context(), windowsfull.Installation{}, store, windowsfull.PacketGrant{}, func(context.Context) bool { return allowed })
		if !r.Valid(false) || !allowed && r.Status != linkcheck.Disabled || allowed && r.Status != linkcheck.Unavailable {
			t.Fatal(r.Status)
		}
	}
	for _, file := range []string{"pending.sqlite", "echo.sqlite", "profile.dpapi"} {
		if _, e := os.Stat(filepath.Join(choice.root, file)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("created unrelated state")
		}
	}
	if e := store.selectName(t.Context(), "current", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); e != nil {
		t.Fatal(e)
	}
	if _, _, ok := packetProfile(t.Context(), store); ok {
		t.Fatal("fell back to another writer")
	}
}
