package androidfull

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type oneUseEngine struct {
	fakeCore
	requests int
	refuse   bool
}

func (f *oneUseEngine) submitKey(ctx context.Context, page string, input []byte) error {
	f.requests++
	if f.refuse || page != f.s.login {
		return errors.New(string(input))
	}
	return ctx.Err()
}
func syntheticInput() []byte {
	return []byte("tskey-" + "auth-" + strings.Repeat("a", 16) + "-" + strings.Repeat("b", 32))
}

func TestSubmitKeyBoundToUnregisteredSession(t *testing.T) {
	for _, tc := range []string{"ok", "new-page", "new-session", "opening", "offline", "closed", "invalid", "expired", "reject", "approved", "unavailable"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f := &oneUseEngine{fakeCore: fakeCore{s: status{state: "login", login: testLoginPage, keyLogin: true}}}
				c := &Client{ctx: ctx, engine: f, online: true}
				v := c.Refresh()
				if !v.KeyLogin {
					t.Fatal("missing enrollment option")
				}
				input := syntheticInput()
				session := v.Session
				switch tc {
				case "new-page":
					f.s.login = "https://login.tailscale.com/a/changed0"
				case "new-session":
					session = "old"
				case "opening":
					if c.LoginPage(session) == "" || c.Refresh().KeyLogin {
						t.Fatal("browser gesture")
					}
				case "offline":
					c.LinkChanged(false)
				case "closed":
					cancel()
				case "invalid":
					input[0] = '?'
				case "expired":
					f.s.keyLogin = false
				case "reject":
					f.refuse = true
				case "approved":
					f.s.state = "approval"
				case "unavailable":
					c.engine = &f.fakeCore
				}
				err := c.SubmitKey(session, input)
				if !bytes.Equal(input, make([]byte, len(input))) {
					t.Fatal("secret retained")
				}
				if tc != "ok" && err != errUnavailable {
					t.Fatal("failed to sanitize rejection")
				}
				if tc != "ok" && tc != "reject" {
					if f.requests != 0 {
						t.Fatal("unauthorized submission")
					}
					return
				}
				if tc == "ok" && err != nil {
					t.Fatal("request not submitted")
				}
				f.s.state = "starting"
				c.Refresh()
				f.s.state = "login"
				w := c.Refresh()
				if w.Session == v.Session || w.LoginAvailable || w.KeyLogin || c.LoginPage(w.Session) != "" ||
					c.SubmitKey(w.Session, syntheticInput()) == nil || c.SubmitKey(session, syntheticInput()) == nil ||
					f.requests != 1 || f.loginCount != 0 {
					t.Fatal("stale browser link or duplicate dispatch")
				}
				if tc == "ok" && w.LoginStage != "keyPending" || tc == "reject" && w.LoginStage != "keyUnconfirmed" {
					t.Fatal("incorrect acknowledgement")
				}
				b, e := json.Marshal(w)
				if e != nil || bytes.Contains(b, syntheticInput()) || bytes.Contains(b, []byte("example0")) {
					t.Fatal("sensitive projection")
				}
				time.Sleep(31 * time.Second)
				if c.Refresh().LoginStage != "keyUnconfirmed" {
					t.Fatal("unknown acceptance")
				}
				f.s.state = "approval"
				if next := c.Refresh(); next.State != "approval" || next.KeyLogin || next.LoginAvailable || next.LoginStage != "" {
					t.Fatal("machine approval bypassed")
				}
			})
		})
	}
}

func TestAndroidKeyEligibility(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`{"BackendState":"NeedsLogin"}`, true},
		{`{"BackendState":"NeedsLogin","AuthURL":"https://other.example.invalid"}`, false},
		{`{"BackendState":"NeedsLogin","HaveNodeKey":true}`, false},
		{`{"BackendState":"NeedsLogin","Self":{"ID":"old"}}`, false},
		{`{"BackendState":"NeedsMachineAuth"}`, false},
	} {
		s, e := parseStatus([]byte(tc.raw))
		if e != nil || s.keyLogin != tc.want {
			t.Fatal("unexpected key eligibility")
		}
	}
}
