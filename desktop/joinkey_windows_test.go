package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

func sampleJoinInput() []byte {
	return []byte("tskey-" + "auth-" + strings.Repeat("X", 16) + "-" + strings.Repeat("Y", 32))
}

func TestKeyEntryOnlyForNewProfile(t *testing.T) {
	for _, mode := range []string{"fresh", "expired", "old-profile", "node", "old-key", "machine", "other-profile", "custom", "foreign-page"} {
		t.Run(mode, func(t *testing.T) {
			st := ipnstate.Status{BackendState: "NeedsLogin"}
			p := ipn.Prefs{}
			ref := profileRef{}
			switch mode {
			case "expired":
				st.Self = &ipnstate.PeerStatus{ID: "prior", Expired: true}
			case "old-profile":
				ref.ID = "1234"
			case "node":
				ref.NodeID = "prior"
			case "old-key":
				st.HaveNodeKey = true
			case "machine":
				st.BackendState = "NeedsMachineAuth"
			case "other-profile":
				ref.ControlURL = "https://other.example.invalid"
			case "custom":
				p.ControlURL = "https://other.example.invalid"
			case "foreign-page":
				st.AuthURL = "https://other.example.invalid/a/b"
			}
			ok, _ := keyOpportunity(&st, &p, ref)
			if ok != (mode == "fresh") {
				t.Fatal("unexpected key action")
			}
			s := controlState{state: "NeedsLogin", keyEntry: ok}
			v := s.view()
			if slices.Contains(v.Actions, "login-key") != ok {
				t.Fatal("unexpected UI availability")
			}
			d := &Desktop{}
			d.tray.Store(&trayView{time.Now(), "NeedsLogin", v})
			if (chosenMenuItem(d.trayItems(), uintptr(trayKeyLogin)) == trayKeyLogin) != ok {
				t.Fatal("unexpected tray action")
			}
		})
	}
}

type oneShotFake struct {
	*fakeLocal
	submitted int
	fail      bool
}

func (f *oneShotFake) startWithKey(ctx context.Context, s controlState, input []byte) error {
	f.submitted++
	if f.fail || !joinkey.Valid(input) || !s.keyEntry {
		return errors.New(string(input))
	}
	return ctx.Err()
}

func TestKeyEntryConfirmationAndErasure(t *testing.T) {
	for _, mode := range []string{"submit", "reject", "prompt-error", "timeout", "cancel", "malformed", "change", "switch", "hidden", "forged", "service", "key-change"} {
		t.Run(mode, func(t *testing.T) {
			d, f, _ := testDesktop(t, "NeedsLogin", ipn.Prefs{})
			f.state = controlState{state: "NeedsLogin", keyEntry: mode != "hidden"}
			api := &oneShotFake{fakeLocal: f, fail: mode == "reject"}
			d.actions.read = func(ctx context.Context) (controlState, controlAPI, error) {
				if f.denied {
					return controlState{}, nil, errControl
				}
				return f.state, api, ctx.Err()
			}
			input := sampleJoinInput()
			defer clear(input)
			v := d.preview(t.Context(), Network{State: "NeedsLogin"})
			old := d.last
			calls := 0
			d.actions.key = func(ctx context.Context) ([]byte, bool, error) {
				calls++
				switch mode {
				case "cancel":
					return input, false, nil
				case "prompt-error":
					return input, false, errors.New(string(input))
				case "timeout":
					old.at = time.Now().Add(-time.Hour)
				case "malformed":
					input[0] = '?'
				case "change":
					f.state.user = "changed"
				case "switch":
					f.state.profile = "other"
				case "service":
					f.denied = true
				case "key-change":
					f.state.loginPage[0] = 4
				}
				return input, true, ctx.Err()
			}
			rev := v.Revision
			if mode == "forged" {
				rev = "wrong"
			}
			out := d.Control("login-key", rev)
			if out == "key-submitted" && mode != "submit" || mode == "submit" && out != "key-submitted" ||
				mode == "reject" && out != "unconfirmed" || strings.Contains(out, "YYYY") {
				t.Fatal("unexpected result")
			}
			if mode == "hidden" || mode == "forged" {
				if calls != 0 {
					t.Fatal("prompt exposed")
				}
			} else if calls != 1 || !bytes.Equal(make([]byte, len(input)), input) {
				t.Fatal("retained material")
			}
			if (mode == "submit" || mode == "reject") != (api.submitted == 1) || f.asks != 0 || f.writes != 0 || f.loginCalls != 0 {
				t.Fatal("unexpected operation")
			}
			if d.Control("login-key", rev) != "refresh" {
				t.Fatal("replayed gesture")
			}
		})
	}
}

func TestKeyAdmissionUsesPinnedPipe(t *testing.T) {
	for _, mode := range []string{"ok", "redirect", "pref", "page", "account", "malformed", "reject"} {
		t.Run(mode, func(t *testing.T) {
			start, login, profile := 0, 0, 0
			tr := localOnly{mockIPC(func(r *http.Request) (*http.Response, error) {
				switch r.Method + " " + r.URL.RequestURI() {
				case "GET /localapi/v0/profiles/current":
					profile++
					if mode == "account" && profile > 1 {
						return mockResponse(200, `{"ID":"new"}`), nil
					}
					return mockResponse(200, "{}"), nil
				case "GET /localapi/v0/prefs":
					if mode == "pref" {
						return mockResponse(200, `{"CorpDNS":true}`), nil
					}
					return mockResponse(200, `{"ShieldsUp":true}`), nil
				case "GET /localapi/v0/status":
					if mode == "page" {
						return mockResponse(200, `{"BackendState":"NeedsLogin","AuthURL":"https://login.tailscale.com/a/newpage1"}`), nil
					}
					return mockResponse(200, `{"BackendState":"NeedsLogin"}`), nil
				case "POST /localapi/v0/start":
					start++
					var options ipn.Options
					if json.NewDecoder(r.Body).Decode(&options) != nil || !joinkey.Valid([]byte(options.AuthKey)) ||
						options.UpdatePrefs == nil || !options.UpdatePrefs.ShieldsUp || !options.UpdatePrefs.WantRunning || options.UpdatePrefs.Persist != nil {
						t.Fatal("lost prefs or wrong submission")
					}
					if mode == "redirect" {
						return mockResponse(302, ""), nil
					}
					if mode == "reject" {
						return mockResponse(403, options.AuthKey), nil
					}
					return mockResponse(204, ""), nil
				case "POST /localapi/v0/login-interactive":
					login++
					return mockResponse(204, ""), nil
				default:
					t.Fatal("unrelated endpoint")
					return nil, errControl
				}
			})}
			lc := localCore{Client: &local.Client{OmitAuth: true, UseSocketOnly: true, Transport: tr}}
			if lc.Start(t.Context(), ipn.Options{}) == nil || start != 0 {
				t.Fatal("issued unscoped start")
			}
			p := ipn.Prefs{ShieldsUp: true}
			ok, stamp := keyOpportunity(&ipnstate.Status{BackendState: "NeedsLogin"}, &p, profileRef{})
			input := sampleJoinInput()
			if mode == "malformed" {
				input[0] = '!'
			}
			err := lc.startWithKey(t.Context(), controlState{state: "NeedsLogin", keyEntry: ok, loginPage: stamp, prefs: settings(&p)}, input)
			if (err == nil) != (mode == "ok") || (login == 1) != (mode == "ok") || (start == 1) != (mode == "ok" || mode == "reject" || mode == "redirect") ||
				!bytes.Equal(make([]byte, len(input)), input) || err != nil && strings.Contains(err.Error(), "YYYY") {
				t.Fatalf("invalid submission state (%d,%d)", start, login)
			}
		})
	}
}

func TestKeyInputDoesNotTruncate(t *testing.T) {
	if !bytes.Equal(asciiKey(utf16.Encode([]rune(string(sampleJoinInput())))), sampleJoinInput()) {
		t.Fatal("valid key refused")
	}
	for _, s := range []string{string(sampleJoinInput()) + "错", strings.Repeat("x", 257), "short", string(sampleJoinInput()) + "\n"} {
		if asciiKey(utf16.Encode([]rune(s))) != nil {
			t.Fatal("accepted partial key")
		}
	}
}
