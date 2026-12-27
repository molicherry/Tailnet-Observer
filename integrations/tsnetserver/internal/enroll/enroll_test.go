package enroll

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

type fixture struct {
	status         ipnstate.Status
	prefs          ipn.Prefs
	starts, logins int
	fail           bool
}

func (f *fixture) Status(ctx context.Context) (*ipnstate.Status, error) { return &f.status, ctx.Err() }
func (f *fixture) GetPrefs(ctx context.Context) (*ipn.Prefs, error)     { return &f.prefs, ctx.Err() }
func (f *fixture) Start(_ context.Context, o ipn.Options) error {
	f.starts++
	if f.fail || o.UpdatePrefs == nil || !o.UpdatePrefs.WantRunning || o.UpdatePrefs.LoggedOut || !o.UpdatePrefs.ShieldsUp || o.UpdatePrefs.CorpDNS || !joinkey.Valid([]byte(o.AuthKey)) {
		return errors.New(o.AuthKey)
	}
	return nil
}
func (f *fixture) StartLoginInteractive(ctx context.Context) error { f.logins++; return ctx.Err() }
func TestBegin(t *testing.T) {
	for _, mode := range []string{"ok", "logged-in", "approval", "expired", "self", "other", "prefs", "session", "failure", "cancelled", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			f := fixture{status: ipnstate.Status{BackendState: "NeedsLogin"}, prefs: ipn.Prefs{ShieldsUp: true, LoggedOut: true}}
			before, prefs := f.status, f.prefs
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			v := []byte("tskey-" + "auth-" + strings.Repeat("A", 16) + "-" + strings.Repeat("B", 32))
			switch mode {
			case "logged-in":
				f.status.BackendState = "Running"
			case "approval":
				f.status.BackendState = "NeedsMachineAuth"
			case "expired":
				f.status.HaveNodeKey = true
			case "self":
				f.status.Self = &ipnstate.PeerStatus{ID: "old"}
			case "other":
				f.prefs.ControlURL = "https://other.example.invalid"
				prefs = f.prefs
			case "prefs":
				f.prefs.ShieldsUp = false
			case "session":
				f.status.AuthURL = "changed"
			case "failure":
				f.fail = true
			case "cancelled":
				cancel()
			case "invalid":
				v[0] = '?'
			}
			err := Begin(ctx, &f, &before, &prefs, v)
			if !bytes.Equal(v, make([]byte, len(v))) || !f.prefs.LoggedOut || f.prefs.WantRunning {
				t.Fatal("leak or mutated original prefs")
			}
			switch mode {
			case "ok":
				if err != nil || f.starts != 1 || f.logins != 1 {
					t.Fatal("failed to submit")
				}
			case "failure":
				if err != joinkey.ErrUnavailable || f.starts != 1 || f.logins != 0 {
					t.Fatal("unsafe response")
				}
			default:
				if err == nil || f.starts != 0 || f.logins != 0 {
					t.Fatal("unwanted enrollment")
				}
			}
		})
	}
}
