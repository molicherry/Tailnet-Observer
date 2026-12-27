package androidfull

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

const testLoginPage = "https://login.tailscale.com/a/example0"

func TestLoginBrowserProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fakeCore{s: status{state: "login", login: testLoginPage}}
		c := &Client{ctx: t.Context(), engine: f, online: true}
		first := c.Refresh()
		id := first.Session
		if id == "" || first.LoginStage != "ready" || c.LoginOpened(id) || c.LoginPage("") != "" || c.LoginPage("stale") != "" {
			t.Fatal("login available outside current gesture")
		}
		if c.LoginPage(id) != testLoginPage || c.Refresh().LoginStage != "ready" {
			t.Fatal("URL retrieval mistaken for browser launch")
		}
		if c.LoginOpened("stale") || !c.LoginOpened(id) || c.LoginOpened(id) {
			t.Fatal("accepted an unissued, duplicate or mismatched acknowledgement")
		}
		time.Sleep(59 * time.Second)
		if c.Refresh().LoginStage != "waiting" || c.LoginPage(id) != testLoginPage || !c.LoginOpened(id) {
			t.Fatal("could not reopen the same approval")
		}
		c.LinkChanged(false)
		if v := c.Refresh(); v.State != "offline" || v.LoginStage != "" || c.LoginPage(id) != "" {
			t.Fatal("offered login while offline")
		}
		time.Sleep(time.Second)
		c.LinkChanged(true)
		v := c.Refresh()
		if v.State != "login" || v.LoginStage != "delayed" || v.Session != id || f.loginCount != 0 || v.Plan != nil || v.Report.State != "off" {
			t.Fatal("slow approval reset the attempt or claimed a connection")
		}
		if data, err := json.Marshal(v); err != nil || bytes.Contains(data, []byte("example0")) || bytes.Contains(data, []byte("https")) {
			t.Fatal("sensitive login data in projection")
		}
		f.s = status{state: "approval"}
		if v = c.Refresh(); v.State != "approval" || v.LoginStage != "" || v.Session != "" || v.Plan != nil || c.LoginPage(id) != "" {
			t.Fatal("administrator approval mistaken for a browser login")
		}
	})
}

func TestLoginReplacementAndStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &fakeCore{s: status{state: "login", login: testLoginPage}}
	c := &Client{ctx: ctx, engine: f, online: true}
	old := c.Refresh().Session
	if c.LoginPage(old) != testLoginPage {
		t.Fatal("first page unavailable")
	}
	f.s.login = "https://login.tailscale.com/a/example1"
	if c.LoginPage(old) != "" {
		t.Fatal("old gesture opened a different page")
	}
	v := c.Refresh()
	if v.Session == old || v.LoginStage != "ready" || c.LoginOpened(old) || c.LoginPage(old) != "" || c.LoginPage(v.Session) != f.s.login {
		t.Fatal("old callback changed new attempt")
	}
	cancel()
	if c.LoginOpened(v.Session) || c.LoginPage(v.Session) != "" || f.loginCount != 0 {
		t.Fatal("accepted action after shutdown")
	}
}

type pendingLoginCore struct {
	fakeCore
	after int
}

func (p *pendingLoginCore) status(ctx context.Context) (status, error) {
	if p.loginCount != 0 && p.after > 0 {
		p.after--
		if p.after == 0 {
			p.s.login = testLoginPage
		}
	}
	return p.s, ctx.Err()
}

func TestLoginWaitsForInteractivePage(t *testing.T) {
	for _, name := range []string{"late", "unavailable", "stop"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f := &pendingLoginCore{fakeCore: fakeCore{s: status{state: "login"}}}
				c := &Client{ctx: ctx, engine: f, online: true}
				v := c.Refresh()
				if v.LoginStage != "preparing" || v.LoginAvailable || c.LoginPage(v.Session) != "" || f.loginCount != 0 {
					t.Fatal("interfered with initial page acquisition")
				}
				time.Sleep(15 * time.Second)
				if c.Refresh().LoginStage != "request" || f.loginCount != 0 {
					t.Fatal("background poll requested interactive login")
				}
				if name == "late" {
					f.after = 3
				} else if name == "stop" {
					time.AfterFunc(100*time.Millisecond, cancel)
				}
				start := time.Now()
				page := c.LoginPage(v.Session)
				if f.loginCount != 1 {
					t.Fatal("expected one explicit request")
				}
				if name == "late" {
					if page != testLoginPage || !c.LoginOpened(v.Session) || c.Refresh().LoginStage != "waiting" || time.Since(start) != 600*time.Millisecond {
						t.Fatal("late official page was not delivered for the active gesture")
					}
					return
				}
				want := 2 * time.Second
				if name == "stop" {
					want = 100 * time.Millisecond
				}
				if page != "" || time.Since(start) != want || c.LoginOpened(v.Session) || c.LoginPage(v.Session) != "" || f.loginCount != 1 {
					t.Fatal("unbounded or repeated interactive login")
				}
			})
		})
	}
}
