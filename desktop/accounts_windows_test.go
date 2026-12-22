package main

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"slices"
	"tailscale.com/ipn"
	"testing"
)

func TestAccountsRespectSessionAndCollector(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"ok", "profile-changed"}, {"bad-profile", "profile-empty"}, {"another-user", "profile-empty"}, {"same-node", "profile-empty"}, {"alternate-control", "profile-empty"},
		{"ambiguous", "profile-unavailable"}, {"duplicate-id", "profile-unavailable"}, {"unknown-user", "profile-unavailable"},
		{"cancel", "cancelled"}, {"cancel-picker", "cancelled"}, {"changed-name", "refresh"}, {"changed-network", "refresh"}, {"changed-user", "refresh"},
		{"no-receipt", "profile-unknown"}, {"with-writer", "profile-changed"}, {"writer-failed", "profile-busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := toolSetup(t)
			p := &m.accounts[1]
			switch tc.name {
			case "bad-profile":
				p.ID = "../id"
			case "another-user":
				p.LocalUserID = "another"
			case "same-node":
				p.NodeID = m.f.state.node
			case "alternate-control":
				p.ControlURL = "https://example.invalid"
			case "ambiguous":
				p.NetworkProfile = m.account.NetworkProfile
				p.UserProfile.LoginName = m.account.UserProfile.LoginName
			case "duplicate-id":
				p.ID = m.account.ID
			case "unknown-user":
				m.account.LocalUserID = "another"
			case "cancel":
				m.f.reject = true
			case "cancel-picker":
				m.choices = []int{-1}
			case "changed-name":
				m.f.atPrompt = func() { p.UserProfile.LoginName = "third" }
			case "changed-network":
				m.f.atPrompt = func() { p.NetworkProfile.DisplayName = "fourth" }
			case "changed-user":
				m.f.atPrompt = func() { p.LocalUserID = "another" }
			case "no-receipt":
				m.badReceipt = true
			case "with-writer", "writer-failed":
				m.d.monitor = &desktopMonitor{start: func(ctx context.Context, _ controlState, _ windowsfull.MonitorTarget, _ func(byte) bool) error {
					<-ctx.Done()
					if tc.name == "writer-failed" {
						return errors.New("fixture")
					}
					return ctx.Err()
				}}
				if !m.d.monitor.launch(m.d.ctx, m.f.state, windowsfull.MonitorTarget{}) {
					t.Fatal("failed to create test writer")
				}
			}
			m.d.previous = &linkBaseline{}
			if got := m.command("account-switch"); got != tc.want {
				t.Fatalf("switch response %s expected %s", got, tc.want)
			}
			if tc.want == "profile-changed" || tc.want == "profile-unknown" {
				if m.switches != 1 || m.switched != "a002" || m.d.previous != nil || m.f.asks != 1 {
					t.Fatal("did not isolate profile transition")
				}
				if tc.want == "profile-changed" {
					v := m.d.preview(t.Context(), Network{State: "Running"})
					if v == nil || m.f.state.profile != "a002" {
						t.Fatal("target account not verified")
					}
					if w := m.d.monitorView(); w != nil && (w.State != "stopped" || w.Registration != "unknown" || w.Receipt != nil) {
						t.Fatal("carried writer state into a different profile")
					}
				}
			} else if m.switches != 0 {
				t.Fatal("unconfirmed switch")
			}
		})
	}
}
func TestExtensionOptionsRequireLocalIdentity(t *testing.T) {
	m := toolSetup(t)
	for _, st := range []string{"Running", "Stopped"} {
		s := m.f.state
		s.state = st
		s.prefs.want = st == "Running"
		v := s.view()
		if v == nil || !slices.Contains(v.Actions, "account-switch") || slices.Contains(v.Actions, "drive-share") != s.prefs.want || slices.Contains(v.Actions, "file-receive") != s.prefs.want {
			t.Fatal("unexpected account or file controls")
		}
		s.owner = 0
		if slices.Contains(s.view().Actions, "file-send") {
			t.Fatal("not a personal device")
		}
		s.user = ipn.WindowsUserID("")
		if slices.Contains(s.view().Actions, "account-switch") || slices.Contains(s.view().Actions, "drive-list") {
			t.Fatal("unknown Windows user")
		}
	}
}
