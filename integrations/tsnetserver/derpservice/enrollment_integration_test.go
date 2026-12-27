//go:build integration && observer_derp_lab && ts_omit_logtail

package derpservice

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
)

// labRegistration translates precisely the fixture's local control URL in
// both directions. It never permits a request to an external control plane.
type labRegistration struct {
	*local.Client
	origin string
	starts int
}

func (f *labRegistration) GetPrefs(ctx context.Context) (*ipn.Prefs, error) {
	return (localTestControl{f.Client, f.origin}).GetPrefs(ctx)
}
func (f *labRegistration) Start(ctx context.Context, opt ipn.Options) error {
	if !enroll.StartRequest(ctx) || !strings.HasPrefix(f.origin, "http://127.0.0.1:") || opt.UpdatePrefs == nil || opt.UpdatePrefs.ControlURL != "" || opt.UpdatePrefs.Persist != nil || opt.AuthKey == "" {
		return errNotMember
	}
	f.starts++
	opt.UpdatePrefs.ControlURL = f.origin
	return f.Client.Start(ctx, opt)
}

func TestLocalEnrollmentOverPrivateControl(t *testing.T) {
	t.Run("browser", testPrivateBrowserApproval)
	for _, variant := range []string{"fresh", "approval"} {
		t.Run(variant, func(t *testing.T) {
			auth := "tskey-" + "auth-" + strings.Repeat("x", 16) + "-" + strings.Repeat("y", 32)
			ctrl := labController(t, auth, variant == "approval")
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			s := &tsnet.Server{Dir: t.TempDir(), ControlURL: ctrl.HTTPTestServer.URL, Hostname: "test-enroll", Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
			t.Cleanup(func() {
				if err := s.Close(); err != nil {
					t.Error("test node shutdown failed")
				}
			})
			c, err := s.LocalClient()
			if err != nil {
				t.Fatal("unable to start isolated node")
			}
			f := &labRegistration{Client: c, origin: ctrl.HTTPTestServer.URL}
			await := func(want string) *ipnstate.Status {
				t.Helper()
				for {
					st, err := c.Status(ctx)
					if err != nil || st == nil {
						t.Fatal("missing enrollment status")
					}
					if st.BackendState == want {
						return st
					}
					if want == "NeedsMachineAuth" && st.BackendState == "Running" {
						t.Fatal("wrongly skipped machine authorization")
					}
					select {
					case <-ctx.Done():
						t.Fatalf("wanted %s, got %s", want, st.BackendState)
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
			first := await("NeedsLogin")
			prefs, err := f.GetPrefs(ctx)
			if err != nil || !enroll.Eligible(first, prefs) {
				t.Fatal("fresh core cannot offer key enrollment")
			}
			submit := func(s *ipnstate.Status, p *ipn.Prefs) error {
				key := []byte(auth)
				e := enroll.Begin(ctx, f, s, p, key)
				if !bytes.Equal(key, make([]byte, len(key))) {
					t.Fatal("input retained")
				}
				return e
			}
			if e := submit(first, prefs); e != nil || f.starts != 1 {
				t.Fatalf("enrollment failed at stage %d (%T)", f.starts, e)
			}
			if variant == "approval" {
				pending := await("NeedsMachineAuth")
				if enroll.Eligible(pending, prefs) || submit(first, prefs) == nil || f.starts != 1 {
					t.Fatal("reused key during pending approval")
				}
				if pending.Self == nil || pending.Self.PublicKey.IsZero() || !ctrl.CompleteDeviceApproval(f.origin, f.origin+"/admin", &pending.Self.PublicKey) {
					t.Fatal("synthetic approval failed")
				}
			}
			live := await("Running")
			if !live.HaveNodeKey || live.Self == nil || live.Self.ID == "" || enroll.Eligible(live, prefs) {
				t.Fatal("invalid joined profile")
			}
			if submit(first, prefs) == nil || f.starts != 1 {
				t.Fatal("reused registration after login")
			}
		})
	}
}

func testPrivateBrowserApproval(t *testing.T) {
	ctrl := localController(t, "", false, true)
	origin := ctrl.HTTPTestServer.URL
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	node := &tsnet.Server{Dir: t.TempDir(), Hostname: "test-local", ControlURL: origin, Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
	defer func() {
		if err := node.Close(); err != nil {
			t.Error("close browser fixture")
		}
	}()
	lc, err := node.LocalClient()
	if err != nil {
		t.Fatal("cannot start private browser fixture")
	}
	// Only map the test controller's own URL. The browser handoff is
	// simulated in memory. There is no browser or external HTTP request.
	const example = "https://login.tailscale.com/a/test-only-approval"
	original := ""
	views := 0
	read := func(ctx context.Context) (*ipnstate.Status, error) {
		s, e := lc.StatusWithoutPeers(ctx)
		if e != nil || s == nil {
			return nil, errNotMember
		}
		if s.AuthURL != "" {
			if !strings.HasPrefix(s.AuthURL, origin+"/auth/") || original != "" && original != s.AuthURL {
				return nil, errNotMember
			}
			original = s.AuthURL
			s.AuthURL = example
		}
		return s, nil
	}
	show := func(page string) error {
		views++
		if page != example || views != 1 || original == "" || !ctrl.CompleteAuth(original) {
			return errNotMember
		}
		return nil
	}
	if awaitLogin(ctx, read, show) != nil || views != 1 {
		t.Fatal("did not complete exactly one local browser enrollment")
	}
	e := &Endpoint{api: localTestControl{lc, origin}}
	if _, err := e.self(ctx); err != nil {
		t.Fatal("local status did not confirm approval")
	}
}
