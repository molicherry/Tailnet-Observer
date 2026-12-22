package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type webTest struct {
	cfg           PrivateConfig
	db            *storage.Store
	accounts      *storage.WebAuth
	handler       http.Handler
	assets        fs.FS
	reader, agent string
}

func makeWebTest(t *testing.T, secure bool) *webTest {
	t.Helper()
	f := &webTest{reader: rand.Text(), agent: rand.Text()}
	ns := protocol.NamespaceBinding{LocalNodeID: "source", TailnetID: "network", InstanceID: "lite-1", ServerNodeID: "observer",
		ServerURL: "http://100.64.0.2:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	if secure {
		ns.ServerURL = "https://observer.example.test:8080"
		ns.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
	}
	f.cfg = PrivateConfig{Namespace: ns, ReaderNodeID: "reader", AgentID: "agent", ReaderDigest: sha256.Sum256([]byte(f.reader)),
		AgentDigest: sha256.Sum256([]byte(f.agent)), WhoIs: func(_ context.Context, remote string) (string, error) {
			switch remote {
			case "100.64.0.3:1234":
				return "reader", nil
			case "100.64.0.4:1234":
				return "source", nil
			}
			return "", errors.New("not in this network")
		}}
	dir := t.TempDir()
	var err error
	f.db, err = storage.Open(t.Context(), filepath.Join(dir, "private.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	f.accounts, err = storage.OpenWebAuth(t.Context(), filepath.Join(dir, "web.sqlite"), WebScope(f.cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(f.accounts.Close(), f.db.Close()); err != nil {
			t.Error(err)
		}
	})
	f.assets = fstest.MapFS{"index.html": {Data: []byte("<main>private</main>")}, "assets/app.js": {Data: []byte("export {}")},
		"assets/app.css": {Data: []byte("body {}")}, "private.json": {Data: []byte("never disclose")}}
	f.restart(t)
	return f
}

func (f *webTest) restart(t *testing.T) {
	t.Helper()
	h, err := NewPrivateDashboard(f.db, f.cfg, f.accounts, f.assets)
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
}

type browserTest struct {
	cookie  *http.Cookie
	session sessionView
}

func (f *webTest) request(t *testing.T, b *browserTest, path string, body []byte, want int, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, f.cfg.Namespace.ServerURL+path, bytes.NewReader(body))
	req.RemoteAddr = "100.64.0.3:1234"
	req.Header.Set("X-Observer-Web", "1")
	req.Header.Set("Content-Type", "application/json")
	if body != nil {
		req.Header.Set("Origin", f.cfg.Namespace.ServerURL)
		req.Header.Set("X-CSRF-Token", b.session.CSRF)
	}
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	for _, fn := range mutate {
		fn(req)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
	}
	if strings.Contains(w.Body.String(), f.reader) || strings.Contains(w.Body.String(), f.agent) ||
		(b.cookie != nil && b.cookie.Value != "" && strings.Contains(w.Body.String(), b.cookie.Value)) {
		t.Fatal("response contains a credential")
	}
	return w
}

func (f *webTest) session(t *testing.T, b *browserTest, want string) {
	t.Helper()
	w := f.request(t, b, webPrefix+"session", nil, 200)
	if cookies := w.Result().Cookies(); len(cookies) > 0 {
		b.cookie = cookies[0]
	}
	b.session = sessionView{}
	if err := json.Unmarshal(w.Body.Bytes(), &b.session); err != nil || b.session.State != want || b.session.CSRF == "" || b.session.ExpiresIn <= 0 {
		t.Fatalf("bad session, want %s", want)
	}
}

func TestWebAuthentication(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f := makeWebTest(t, secure)
			var alice, other browserTest
			password := rand.Text()
			body := mustJSON(t, passwordForm{"owner", password})
			f.request(t, &alice, webPrefix+"snapshot", nil, 401)
			f.session(t, &alice, "waiting")
			headers := f.request(t, &alice, "/", nil, 200).Header()
			if (headers.Get("Cross-Origin-Opener-Policy") == "same-origin") != secure {
				t.Fatal("unexpected opener policy for the browser context")
			}
			c := alice.cookie
			wantName := cookieHTTP
			if secure {
				wantName = cookieHTTPS
			}
			if c == nil || c.Name != wantName || c.Secure != secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Domain != "" ||
				c.Path != "/" || c.MaxAge != 900 || len(alice.session.Fingerprint) != 32 {
				t.Fatal("incorrect bootstrap cookie")
			}
			if err := f.accounts.AuthorizeBrowser(t.Context(), alice.session.Fingerprint, time.Now()); err != nil {
				t.Fatal(err)
			}
			f.session(t, &other, "waiting")
			f.request(t, &other, webPrefix+"setup", body, 403)
			f.session(t, &alice, "setup")
			for _, change := range []func(*http.Request){
				func(r *http.Request) { r.Header.Del("Origin") },
				func(r *http.Request) { r.Header.Set("Origin", "null") },
				func(r *http.Request) { r.Header.Add("Origin", f.cfg.Namespace.ServerURL) },
				func(r *http.Request) { r.Header.Set("X-CSRF-Token", other.session.CSRF) },
				func(r *http.Request) { r.Header.Add("X-CSRF-Token", alice.session.CSRF) },
				func(r *http.Request) { r.Header.Del("X-Observer-Web") },
			} {
				f.request(t, &alice, webPrefix+"setup", body, 403, change)
			}
			f.request(t, &alice, webPrefix+"setup", body, 401, func(r *http.Request) { r.AddCookie(alice.cookie) })
			first := alice
			w := f.request(t, &alice, webPrefix+"setup", body, 200)
			if strings.Contains(w.Body.String(), password) {
				t.Fatal("password returned")
			}
			alice.cookie = w.Result().Cookies()[0]
			f.session(t, &alice, "authenticated")
			if alice.cookie.Value == c.Value || alice.cookie.MaxAge != 1800 || alice.cookie.Secure != secure ||
				alice.session.CSRF == first.session.CSRF || alice.session.Username != "owner" {
				t.Fatal("session not rotated")
			}
			f.request(t, &first, webPrefix+"snapshot", nil, 401)
			f.request(t, &first, webPrefix+"setup", body, 401)
			f.request(t, &alice, webPrefix+"snapshot", nil, 200)
			f.request(t, &alice, nodesPath, nil, 401)
			f.request(t, &alice, webPrefix+"logout", []byte("{}"), 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
			w = f.request(t, &alice, webPrefix+"logout", []byte("{}"), 204)
			if w.Result().Cookies()[0].MaxAge >= 0 {
				t.Fatal("logout failed to delete cookie")
			}
			f.request(t, &alice, webPrefix+"snapshot", nil, 401)
			f.session(t, &other, "login")
			f.request(t, &other, webPrefix+"setup", body, 403)
			f.request(t, &other, webPrefix+"login", mustJSON(t, passwordForm{"owner", rand.Text()}), 401)
			w = f.request(t, &other, webPrefix+"login", body, 200)
			other.cookie = w.Result().Cookies()[0]
			f.request(t, &other, webPrefix+"snapshot", nil, 200)
			f.restart(t)
			f.request(t, &other, webPrefix+"snapshot", nil, 401)
			f.session(t, &other, "login")
		})
	}
}

func TestWebBoundaries(t *testing.T) {
	f := makeWebTest(t, false)
	b := &browserTest{}
	// lite-web does not need credentials and must not create a session.
	probe := f.request(t, b, "/", nil, 200, func(r *http.Request) { r.Method = http.MethodHead })
	if probe.Body.Len() != 0 || probe.Header().Get("Set-Cookie") != "" || probe.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatal("unexpected private dashboard preflight response")
	}
	if _, err := NewPrivateDashboard(f.db, f.cfg, f.accounts, fstest.MapFS{}); err == nil {
		t.Error("missing embedded page accepted")
	}
	for _, url := range []string{"/", "/assets/app.js", "/assets/app.css", webPrefix + "session"} {
		w := f.request(t, b, url, nil, 200)
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
			w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("unsafe headers")
		}
		for _, change := range []func(*http.Request){
			func(r *http.Request) { r.Host = "other.example.test" },
			func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
			func(r *http.Request) { r.RemoteAddr = "100.64.0.4:1234"; r.Header.Set("X-Forwarded-For", "100.64.0.3") },
			func(r *http.Request) { r.RemoteAddr = "127.0.0.1:1234"; r.Header.Set("Forwarded", "for=100.64.0.3") },
			func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.reader) },
			func(r *http.Request) { r.Header.Set("Origin", "https://untrusted.example.test") },
			func(r *http.Request) { r.URL.RawQuery = "a=b" },
		} {
			f.request(t, b, url, nil, 403, change)
		}
	}
	for _, url := range []string{"/private.json", "/assets/../private.json", "/assets/app.js.map", "/manager/approve", "/api/web/v1/approve"} {
		f.request(t, b, url, nil, 404)
	}
	f.request(t, b, nodesPath, nil, 200, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.reader) })
	c := makeWebTest(t, true)
	c.request(t, b, "/", nil, 403, func(r *http.Request) { r.TLS = nil })
	for _, change := range []func(*PrivateConfig){
		func(cfg *PrivateConfig) { cfg.ReaderNodeID = "other" },
		func(cfg *PrivateConfig) { cfg.Namespace.ServerNodeID = "other" },
		func(cfg *PrivateConfig) { cfg.Namespace.ServerURL = "http://100.64.0.5:8080" },
	} {
		copy := f.cfg
		change(&copy)
		if WebScope(f.cfg) == WebScope(copy) {
			t.Fatal("scope reuse")
		}
		if _, err := NewPrivateDashboard(f.db, copy, f.accounts, f.assets); err == nil {
			t.Fatal("mounted an existing account on a different target")
		}
	}
}

func TestWebLimits(t *testing.T) {
	f := makeWebTest(t, false)
	b := &browserTest{}
	f.session(t, b, "waiting")
	f.request(t, b, webPrefix+"setup", make([]byte, 2049), 413)
	f.request(t, b, webPrefix+"setup", []byte("{}"), 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	f.request(t, b, webPrefix+"setup", []byte("{}"), 415, func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") })
	f.request(t, b, webPrefix+"setup", mustJSON(t, passwordForm{"owner", "short"}), 400)
	f.request(t, b, webPrefix+"setup", []byte(`{"unexpected":true}`), 400)
	w := f.request(t, b, webPrefix+"login", []byte("{}"), 429)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry interval")
	}
	for range 53 {
		f.request(t, b, webPrefix+"snapshot", nil, 401)
	}
	f.request(t, b, webPrefix+"snapshot", nil, 429)
}

func TestWebSessionsExpiryAndContention(t *testing.T) {
	var sessions webSessions
	now := time.Now()
	expired, _ := sessions.issue("", "", now)
	if sessions.valid(expired, now.Add(setupLifetime)) {
		t.Fatal("bootstrap still valid")
	}
	first, _ := sessions.issue("", "", now)
	auth, ok := sessions.issue(first.id, "owner", now)
	if !ok || sessions.valid(first, now) || sessions.valid(auth, now.Add(loginLifetime)) {
		t.Fatal("rotation or expiry failed")
	}
	var wg sync.WaitGroup
	var limit = webBudget{max: 5, period: time.Minute}
	for range 80 {
		wg.Go(func() {
			anon, _ := sessions.issue("", "", now)
			sessions.issue(anon.id, "owner", now)
			limit.allow(now)
		})
	}
	wg.Wait()
	if len(sessions.byID) > 64 || limit.allow(now) || !limit.allow(now.Add(time.Minute)) {
		t.Fatal("unbounded sessions or request limit")
	}
}
