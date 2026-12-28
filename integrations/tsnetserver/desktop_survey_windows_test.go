//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestSurveyDesktopPipeAndProfile(t *testing.T) {
	store, choice, saved, _ := startupFixture(t, false)
	g := windowsfull.SurveyGrant{Binding: windowsfull.MonitorHello{'T', 'O', 'F', '1', 1}, Network: saved.Namespace.TailnetID,
		Sites: []windowsfull.SurveySite{{Peer: "target", Address: netip.MustParseAddr("100.64.19.3"), Witness: [32]byte{1}}}}
	wire, err := g.Frame()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"complete", "truncated", "extra", "bad-kind", "revoked"} {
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
			b := bytes.Clone(wire)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			switch mode {
			case "extra":
				b = append(b, 0)
			case "truncated":
				b = b[:len(b)-1]
			case "bad-kind":
				b[2] = 'Q'
			case "revoked":
				cancel()
			}
			if _, err := write.Write(b); err != nil {
				t.Fatal(err)
			}
			if mode == "truncated" {
				if err := write.Close(); err != nil {
					t.Fatal(err)
				}
			}
			out, ok := readDesktopGrant(ctx, in, windowsfull.SurveyGrantSize, windowsfull.ReadSurveyGrant)
			if mode != "complete" {
				if ok {
					t.Fatal("accepted malformed grant")
				}
				return
			}
			if !ok || out.Binding != g.Binding || out.Network != g.Network || !slices.Equal(out.Sites, g.Sites) {
				t.Fatal("changed grant")
			}
			n, alive := availableGrant(in)
			if n != 0 || !alive {
				t.Fatal("pipe consumed more than its grant")
			}
			if err := write.Close(); err != nil {
				t.Fatal(err)
			}
			if _, alive := availableGrant(in); alive {
				t.Fatal("grant survived revocation")
			}
		})
	}
	for _, allowed := range []bool{true, false} {
		r := desktopSurveyRun(t.Context(), windowsfull.Installation{}, store, g, func(context.Context) bool { return allowed })
		if !r.Valid(1) || allowed && r.Status != relaysurvey.Unavailable || !allowed && r.Status != relaysurvey.Disabled {
			t.Fatal(r)
		}
	}
	for _, f := range []string{"echo.sqlite", "pending.sqlite", "profile.dpapi"} {
		if _, e := os.Stat(filepath.Join(choice.root, f)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("modified enrollment")
		}
	}
}

func TestSurveyDesktopRejectsWrongSocket(t *testing.T) {
	src := netip.MustParseAddr("100.64.19.2")
	for _, address := range []string{"100.64.19.2:33433", "100.64.19.3:8080", "100.64.19.3:33434", "100.100.100.100:33433", "127.0.0.1:33433", "192.0.2.1:33433", "[::ffff:100.64.19.3]:33433"} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if c, err := openPrivateTCP(ctx, src, netip.MustParseAddrPort(address)); c != nil || !errors.Is(err, errPinnedRoute) {
			t.Fatal("rejected socket", address)
		}
	}
}
