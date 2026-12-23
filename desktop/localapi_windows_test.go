package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

type mockIPC func(*http.Request) (*http.Response, error)

func (m mockIPC) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

func mockResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestPipeOnlyEndpoints(t *testing.T) {
	calls := 0
	tr := localOnly{mockIPC(func(r *http.Request) (*http.Response, error) { calls++; return mockResponse(302, ""), nil })}
	for _, target := range []string{
		"http://127.0.0.1/localapi/v0/status", "https://local-tailscaled.sock/localapi/v0/status",
		"http://other.invalid/localapi/v0/prefs", "http://local-tailscaled.sock/localapi/v0/start",
		"http://local-tailscaled.sock/localapi/v0/prefs?key=unknown", "http://local-tailscaled.sock/localapi/v0/profiles/",
		"http://local-tailscaled.sock/localapi/v0/%73tatus", "http://local-tailscaled.sock/localapi/v0/login-interactive",
	} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if _, err := tr.RoundTrip(r); err == nil || calls != 0 {
			t.Fatal("unapproved endpoint")
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://local-tailscaled.sock/localapi/v0/status", nil)
	if _, err := tr.RoundTrip(r); err == nil || calls != 1 {
		t.Fatal("redirect not refused")
	}
	if c, err := dialInstalled(windowsfull.Installation{})(t.Context(), "tcp", "example.invalid:80"); err == nil || c != nil {
		t.Fatal("alternate address")
	}
}

func TestManagedProfileConsistency(t *testing.T) {
	for _, problem := range []string{"ok", "first", "user", "no-owner", "changed", "state", "profile-url", "prefs-url", "stopped-without-key", "malformed", "large", "denied", "missing", "cancel"} {
		t.Run(problem, func(t *testing.T) {
			calls := 0
			client := &local.Client{UseSocketOnly: true, OmitAuth: true, Transport: localOnly{mockIPC(func(r *http.Request) (*http.Response, error) {
				switch r.Method + " " + r.URL.Path {
				case "GET /localapi/v0/profiles/current":
					calls++
					profile := `{"ID":"one","NodeID":"first","LocalUserID":"fixture","Name":"private"}`
					switch problem {
					case "first":
						profile = "{}"
					case "user":
						profile = strings.Replace(profile, "fixture", "other", 1)
					case "no-owner":
						profile = strings.Replace(profile, "fixture", "", 1)
					case "changed":
						if calls == 2 {
							profile = strings.Replace(profile, "one", "two", 1)
						}
					case "profile-url":
						profile = strings.Replace(profile, `"Name":"private"`, `"ControlURL":"https://example.invalid"`, 1)
					case "malformed":
						profile += "{}"
					case "large":
						profile += strings.Repeat(" ", 128<<10)
					case "missing":
						profile = "null"
					case "denied":
						return mockResponse(403, "private"), nil
					}
					return mockResponse(200, profile), nil
				case "GET /localapi/v0/prefs":
					if problem == "prefs-url" {
						return mockResponse(200, `{"ControlURL":"http://login.tailscale.com"}`), nil
					}
					return mockResponse(200, `{"WantRunning":true,"CorpDNS":true}`), nil
				case "GET /localapi/v0/status":
					if problem == "first" {
						return mockResponse(200, `{"BackendState":"NeedsLogin"}`), nil
					}
					if problem == "stopped-without-key" {
						return mockResponse(200, `{"BackendState":"Stopped"}`), nil
					}
					st := `{"BackendState":"Running","HaveNodeKey":true,"Self":{"ID":"first","HostName":"os-host","DNSName":"renamed.example.invalid."},"Peer":{}}`
					if problem == "state" {
						st = strings.Replace(st, "first", "changed", 1)
					}
					return mockResponse(200, st), nil
				}
				return nil, errors.New("unexpected request")
			})}}
			api := localCore{Client: client}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if problem == "cancel" {
				cancel()
			}
			state, err := api.snapshot(ctx, "fixture", time.Now())
			if problem == "ok" || problem == "first" {
				if err != nil || calls != 2 || state.view() == nil {
					t.Fatal("legitimate request refused")
				}
				if (problem == "ok" && state.localName != "renamed") || (problem == "first" && state.localName != "") {
					t.Fatal("unverified or missing local label")
				}
			} else if !errors.Is(err, errControl) {
				t.Fatal("unverified account accepted")
			} else if state.localName != "" {
				t.Fatal("retained device on account change")
			}
		})
	}
}

func TestLocalMachineLabel(t *testing.T) {
	for _, test := range []struct{ dns, host, want string }{
		{"renamed.example.invalid.", "host", "renamed"}, {"", "Lab-01", "lab-01"},
		{"", "host.example.invalid", ""}, {"", "hidden user", ""}, {"", "", ""},
		{"100.64.0.1.", "host", ""}, {"node-fixture.example.invalid.", "host", ""},
		{"unsafe label.invalid.", "host", ""}, {"prefix-tskey-fixture.test.", "", ""},
		{"", strings.Repeat("a", 64), ""},
	} {
		p := &ipnstate.PeerStatus{ID: "node-fixture", DNSName: test.dns, HostName: test.host}
		if got := localMachineLabel(p); got != test.want {
			t.Fatalf("unexpected label %q", got)
		}
	}
	if localMachineLabel(nil) != "" || localMachineLabel(&ipnstate.PeerStatus{HostName: "private"}) != "" {
		t.Fatal("missing self identity")
	}
}

func TestBrowserHandoffUsesFreshOfficialNotification(t *testing.T) {
	for _, tc := range []struct {
		mode, notification string
		ok                 bool
	}{
		{"valid", `{"BrowseToURL":"https://login.tailscale.com/a/synthetic-fixture"}`, true},
		{"wrong-host", `{"BrowseToURL":"https://login.tailscale.com.example.invalid/a/synthetic"}`, false},
		{"credentials", `{"BrowseToURL":"https://example.invalid@login.tailscale.com/a/synthetic"}`, false},
		{"http", `{"BrowseToURL":"http://login.tailscale.com/a/synthetic"}`, false},
		{"query", `{"BrowseToURL":"https://login.tailscale.com/a/synthetic?next=other"}`, false},
		{"path", `{"BrowseToURL":"https://login.tailscale.com/a/../synthetic"}`, false},
		{"escaped", `{"BrowseToURL":"https://login.tailscale.com/a/synthetic%2Fextra"}`, false},
		{"elsewhere", `{"BrowseToURL":"https://login.tailscale.com/admin/machines"}`, false},
		{"err", `{"ErrMessage":"private","BrowseToURL":"https://login.tailscale.com/a/synthetic"}`, false},
		{"denied", "{}", false}, {"empty", "{}", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			step := 0
			tr := localOnly{mockIPC(func(r *http.Request) (*http.Response, error) {
				step++
				if step == 1 && r.Method == "GET" && r.URL.RequestURI() == "/localapi/v0/watch-ipn-bus?mask=0" {
					return mockResponse(200, "{}\n"+tc.notification), nil
				}
				if step == 2 && r.Method == "POST" && r.URL.Path == "/localapi/v0/login-interactive" {
					if tc.mode == "denied" {
						return mockResponse(403, "private"), nil
					}
					return mockResponse(204, ""), nil
				}
				return nil, errors.New("unexpected operation")
			})}
			opened := 0
			lc := localCore{&local.Client{UseSocketOnly: true, OmitAuth: true, Transport: tr}, func(url string) error {
				if url != "https://login.tailscale.com/a/synthetic-fixture" {
					t.Error("invalid browser destination")
				}
				opened++
				return nil
			}}
			err := lc.login(t.Context())
			if (err == nil) != tc.ok || (opened == 1) != tc.ok || step != 2 || err != nil && strings.Contains(err.Error(), "private") {
				t.Fatal("wrong browser result")
			}
		})
	}
}

func TestExitOptionsBoundedAndUnambiguous(t *testing.T) {
	now := time.Now()
	st := &ipnstate.Status{Self: &ipnstate.PeerStatus{ID: "self"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
	add := func(p *ipnstate.PeerStatus) { st.Peer[key.NewNode().Public()] = p }
	add(&ipnstate.PeerStatus{ID: "one", DNSName: "Device.example.invalid.", HostName: "other", Online: true, ExitNodeOption: true})
	add(&ipnstate.PeerStatus{ID: "two", DNSName: "dup.example.invalid.", Online: true, ExitNodeOption: true})
	add(&ipnstate.PeerStatus{ID: "three", HostName: "DUP", Online: true, ExitNodeOption: true})
	add(&ipnstate.PeerStatus{ID: "four", HostName: "private\nvalue", Online: true, ExitNodeOption: true})
	add(&ipnstate.PeerStatus{ID: "five", HostName: "offline", ExitNodeOption: true})
	add(&ipnstate.PeerStatus{ID: "six", HostName: "expired", Online: true, ExitNodeOption: true, KeyExpiry: &now})
	add(&ipnstate.PeerStatus{ID: "seven", HostName: "not-an-exit", Online: true})
	choices := exitOptions(st, now)
	if len(choices) != 1 || choices[0].id != "one" || choices[0].label != "device" {
		t.Fatal("bad exit options")
	}
	if prompt("exit-choose", "name\nunsafe") != "" || prompt("other", "") != "" {
		t.Fatal("untrusted prompt")
	}
}
