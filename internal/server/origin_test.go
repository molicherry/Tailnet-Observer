package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const fallbackPath = "/api/v1/telemetry/fallback"

func testOrigin(web bool) OriginEndpoint {
	e := OriginEndpoint{Host: "write.example.test", Interface: "eth0", Listen: netip.MustParseAddrPort("172.26.1.2:9090"), Connector: netip.MustParseAddr("172.26.1.3")}
	if web {
		e.Host = "view.example.test"
		e.Listen = netip.AddrPortFrom(e.Listen.Addr(), 9080)
	}
	return e
}

func originCall(t *testing.T, h http.Handler, ep OriginEndpoint, path string, body []byte, want int, apply ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	ctx := context.WithValue(t.Context(), http.LocalAddrContextKey, net.TCPAddrFromAddrPort(ep.Listen))
	r := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	r.Host = ep.Host
	r.RemoteAddr = netip.AddrPortFrom(ep.Connector, 1234).String()
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-For", "100.64.0.3")
	r.Header.Set("CF-Connecting-IP", "100.64.0.4")
	for _, fn := range apply {
		fn(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
	}
	return w
}

func TestIsolatedOriginValidation(t *testing.T) {
	f := makeWebTest(t, true)
	w, up := testOrigin(true), testOrigin(false)
	for _, c := range []OriginConfig{{}, {Web: &w}, {Telemetry: &up}, {Web: &w, Telemetry: &up}} {
		if c.Validate(f.cfg) != nil {
			t.Fatal("independent toggles")
		}
	}
	for _, mutate := range []func(*OriginEndpoint){
		func(e *OriginEndpoint) { e.Host = w.Host }, func(e *OriginEndpoint) { e.Host = "observer.example.test" },
		func(e *OriginEndpoint) { e.Host = "*.test" }, func(e *OriginEndpoint) { e.Listen = w.Listen },
		func(e *OriginEndpoint) { e.Listen = netip.MustParseAddrPort("0.0.0.0:8080") },
		func(e *OriginEndpoint) { e.Interface = "lo" }, func(e *OriginEndpoint) { e.Connector = e.Listen.Addr() },
		func(e *OriginEndpoint) { e.Connector = netip.MustParseAddr("100.64.0.3") },
		func(e *OriginEndpoint) { e.Connector = netip.MustParseAddr("172.26.1.10") },
	} {
		e := up
		mutate(&e)
		if (OriginConfig{Web: &w, Telemetry: &e}).Validate(f.cfg) == nil {
			t.Fatal("unsafe endpoint")
		}
	}
	h := guardOrigin(w, http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "Forwarded", "CF-Connecting-IP", "X-Real-IP", "X-Forwarded-Proto"} {
			if r.Header.Get(name) != "" {
				t.Errorf("unexpected header %s", name)
			}
		}
		out.WriteHeader(204)
	}), true)
	originCall(t, h, w, "/", nil, 204, func(r *http.Request) {
		for _, name := range []string{"X-Forwarded-Host", "Forwarded", "X-Real-IP"} {
			r.Header.Set(name, "untrusted")
		}
	})
	for _, fn := range []func(*http.Request){
		func(r *http.Request) { r.Host = up.Host }, func(r *http.Request) { r.RemoteAddr = "172.26.1.4:3333" },
		func(r *http.Request) { r.Header.Add("X-Forwarded-Proto", "https") },
		func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") },
		func(r *http.Request) { r.Header.Del("X-Forwarded-Proto") },
		func(r *http.Request) { r.Header.Set("Upgrade", "websocket") },
		func(r *http.Request) { *r = *r.WithContext(t.Context()) },
	} {
		originCall(t, h, w, "/", nil, 403, fn)
	}
	for _, path := range []string{"/?", "/a/../b", "//admin", "/%61pi", "/x?a=b", "/api%2Fv1", "/a%5Cb"} {
		originCall(t, h, w, path, nil, 403)
	}
}

func TestPublicDashboardAccountSessionAndReadOnly(t *testing.T) {
	f, private := collectorFixture(t, false)
	e := testOrigin(true)
	ctx := t.Context()
	if _, err := originDashboard(ctx, f.db, f.cfg, e.Host, f.accounts, f.assets); err == nil {
		t.Fatal("private realm")
	}
	a, err := storage.OpenWebAuth(ctx, filepath.Join(t.TempDir(), "origin.sqlite"), OriginWebScope(f.cfg, e.Host))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := originDashboard(ctx, f.db, f.cfg, e.Host, a, f.assets); err == nil {
		t.Fatal("empty account")
	}
	if !errors.Is(a.AuthorizeBrowser(ctx, strings.Repeat("a", 32), time.Now()), storage.ErrWebDenied) {
		t.Fatal("public permit")
	}
	if InitializePublicWeb(ctx, a, f.cfg, e.Host, "viewer", []byte(strings.Repeat("a", 26))) == nil {
		t.Fatal("weak password")
	}
	pwd := "Aa4-" + rand.Text()
	if err := InitializePublicWeb(ctx, a, f.cfg, e.Host, "viewer", []byte(pwd)); err != nil {
		t.Fatal(err)
	}
	if InitializePublicWeb(ctx, a, f.cfg, e.Host, "viewer", []byte(pwd)) == nil {
		t.Fatal("account overwrite")
	}
	h, err := originDashboard(ctx, f.db, f.cfg, e.Host, a, f.assets)
	if err != nil {
		t.Fatal(err)
	}
	h = guardOrigin(e, h, true)
	browser := new(browserTest)
	useSession := func(r *http.Request) {
		r.Header.Set("X-Observer-Web", "1")
		if browser.cookie != nil {
			r.AddCookie(browser.cookie)
		}
		if r.Method == "POST" {
			r.Header.Set("Origin", "https://"+e.Host)
			r.Header.Set("X-CSRF-Token", browser.session.CSRF)
		}
	}
	readSession := func(w *httptest.ResponseRecorder, state string) {
		t.Helper()
		var view sessionView
		if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.State != state || !view.ReadOnly || view.CSRF == "" || view.Fingerprint != "" {
			t.Fatal("unsafe response")
		}
		cookie := w.Result().Cookies()[0]
		if cookie.Name != publicCookie || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Domain != "" {
			t.Fatal("public cookie")
		}
		browser.cookie, browser.session = cookie, view
	}
	originCall(t, h, e, "/", nil, 200)
	originCall(t, h, e, nodesPath, nil, 404)
	originCall(t, h, e, webPrefix+"snapshot", nil, 401, useSession, func(r *http.Request) { r.AddCookie(private.cookie) })
	readSession(originCall(t, h, e, webPrefix+"session", nil, 200, useSession), "login")
	form := mustJSON(t, passwordForm{"viewer", pwd})
	originCall(t, h, e, webPrefix+"setup", form, 404, useSession)
	originCall(t, h, e, webPrefix+"login", form, 403, useSession, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	originCall(t, h, e, webPrefix+"login", form, 403, useSession, func(r *http.Request) { r.Header.Set("Origin", f.cfg.Namespace.ServerURL) })
	originCall(t, h, e, webPrefix+"login", mustJSON(t, passwordForm{"viewer", rand.Text()}), 401, useSession)
	readSession(originCall(t, h, e, webPrefix+"login", form, 200, useSession), "authenticated")
	for _, p := range []string{registerPath, ingestPath, fallbackPath, approvePath, revokePath, webPrefix + "setup", webPrefix + "collectors/deny"} {
		originCall(t, h, e, p, []byte("{}"), 404, useSession)
	}
	result := originCall(t, h, e, webPrefix+"snapshot", nil, 200, useSession, func(r *http.Request) { r.Header.Set("X-Observer-Diagnostics", "1") })
	if strings.Contains(result.Body.String(), "correlations") {
		t.Fatal("private evidence available to the public viewer")
	}
	originCall(t, h, e, webPrefix+"topology", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"events", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"local-full", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"derp", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"derp", []byte("{}"), 404, useSession)
	originCall(t, h, e, webPrefix+"alerts", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"alerts", []byte("{}"), 404, useSession)
	originCall(t, h, e, webPrefix+"derp-usage", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"derp-usage", []byte("{}"), 404, useSession)
	cut := strconv.FormatInt(time.Now().Add(-2*time.Hour).Truncate(time.Minute).Unix(), 10)
	originCall(t, h, e, webPrefix+"collectors/fc-"+strings.Repeat("a", 32)+"/links/a.b/history/compare/"+cut+"/1", nil, 404, useSession)
	originCall(t, h, e, webPrefix+"local-full", []byte("{}"), 404, useSession)
	for _, s := range []string{"server_url", "server_ip", "pending", "tailnet_id", pwd} {
		if strings.Contains(result.Body.String(), s) {
			t.Fatal("private field")
		}
	}
	f.request(t, browser, webPrefix+"snapshot", nil, 401)
	originCall(t, h, e, webPrefix+"logout", []byte("{}"), 204, useSession)
	originCall(t, h, e, webPrefix+"snapshot", nil, 401, useSession)
	f.request(t, private, webPrefix+"snapshot", nil, 200)
}

func TestFallbackPrivateGrantAndRevocation(t *testing.T) {
	f, browser := collectorFixture(t, false)
	e := testOrigin(false)
	req := mustJSON(t, map[string]string{"host": e.Host})
	primary := machinePeer("100.64.0.4", f.agent)
	f.request(t, browser, fallbackPath, req, 404, primary)
	access := NewFallbackAccess(f.db, f.cfg)
	f.cfg.Fallback = access
	f.restart(t)
	now := time.Now().UTC()
	access.now = func() time.Time { return now }
	f.request(t, browser, fallbackPath, req, 403, primary)
	reg, batch := collectorSample(f.cfg.Namespace, f.cfg.AgentID, "100.64.0.4", "second", protocol.PathTypeDirectIPv4, now)
	f.request(t, browser, registerPath, mustJSON(t, reg), 204, primary)
	f.request(t, browser, fallbackPath, req, 403, primary)
	g := access.enable(e.Host)
	h := guardOrigin(e, access.batchOnly(g), false)
	f.request(t, browser, fallbackPath, mustJSON(t, map[string]string{"host": "wrong.example.test"}), 403, primary)
	f.request(t, browser, fallbackPath, req, 401, machinePeer("100.64.0.3", f.reader))
	f.request(t, browser, fallbackPath, req, 403, machinePeer("100.64.0.3", f.agent))
	issue := func(from func(*http.Request)) string {
		t.Helper()
		w := f.request(t, browser, fallbackPath, req, 200, from)
		var grant ingest.FallbackGrant
		if json.Unmarshal(w.Body.Bytes(), &grant) != nil || grant.Host != e.Host || grant.Agent == "" || len(grant.Token) != 64 || len(grant.Namespace) != 64 {
			t.Fatal("grant")
		}
		return grant.Token
	}
	auth := func(token string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	}
	token := issue(primary)
	data := mustJSON(t, batch)
	for _, p := range []string{webPrefix + "session", registerPath, nodesPath, fallbackPath, approvePath, rosterPath + "/verify", rosterPath + "/full/verify", rosterPath + "/full/request", "/api/v1/diagnostics", "/api/v1/policy"} {
		originCall(t, h, e, p, nil, 404, auth(token))
		originCall(t, h, e, p, data, 404, auth(token))
	}
	originCall(t, h, e, ingestPath, data, 401, auth(f.agent))
	originCall(t, h, e, ingestPath, data, 401, auth(f.reader))
	originCall(t, h, e, ingestPath, data, 404, auth(token), func(r *http.Request) { r.AddCookie(browser.cookie) })
	originCall(t, h, e, ingestPath, make([]byte, protocol.MaxCompressedBatchBytes+1), 413, auth(token))
	originCall(t, h, e, ingestPath, data, 200, auth(token), func(r *http.Request) {
		r.Header.Set(protocol.ClientVersionHeader, "25d")
		r.Header.Set(protocol.QueueHealthHeader, "1/1/2/3")
	})
	nodes, err := f.db.Nodes(t.Context(), f.cfg.Namespace.TailnetID)
	if err != nil || len(nodes) != 1 || nodes[0].ReceivedAt == nil {
		t.Fatal("initial commit")
	}
	if nodes[0].Queue != nil || nodes[0].ClientVersion != "" {
		t.Fatal("fallback headers populated private health metadata")
	}
	f.request(t, browser, ingestPath, data, 200, primary, func(r *http.Request) {
		r.Header.Set(protocol.ClientVersionHeader, "25d")
		r.Header.Set(protocol.QueueHealthHeader, "1/4/5/6")
	})
	next, err := f.db.Nodes(t.Context(), f.cfg.Namespace.TailnetID)
	if err != nil || len(next) != 1 || next[0].ReceivedAt == nil || !nodes[0].ReceivedAt.Equal(*next[0].ReceivedAt) {
		t.Fatal("cross-channel duplicate")
	}
	if next[0].Queue != nil || next[0].ClientVersion != "" {
		t.Fatal("private retry retroactively amended public evidence")
	}
	newer := issue(primary)
	originCall(t, h, e, ingestPath, data, 401, auth(token))
	originCall(t, h, e, ingestPath, data, 200, auth(newer))
	now = now.Add(ingest.FallbackLifetime)
	originCall(t, h, e, ingestPath, data, 401, auth(newer))
	renewed := issue(primary)
	access.disable(g)
	originCall(t, h, e, ingestPath, data, 401, auth(renewed))
	g = access.enable(e.Host)
	h = guardOrigin(e, access.batchOnly(g), false)
	originCall(t, h, e, ingestPath, data, 401, auth(renewed))
	f.request(t, browser, ingestPath, data, 200, primary)
	// Bind a different writer. Its public ticket remains subordinate to the
	// approved private collector and never inherits the original reader role.
	other := collectorToken()
	digest := sha256.Sum256([]byte(other))
	agent, ns := ingest.CollectorIdentity(f.cfg.Namespace, "second", digest)
	if _, err := f.cfg.Collectors.Request(t.Context(), f.cfg.Namespace, "second", digest, now); err != nil {
		t.Fatal(err)
	}
	if err := f.cfg.Collectors.Decide(t.Context(), agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	from := machinePeer("100.64.0.5", other)
	reg, second := collectorSample(ns, agent, "100.64.0.5", "source", protocol.PathTypePeerRelay, time.Now().UTC())
	f.request(t, browser, registerPath, mustJSON(t, reg), 204, from)
	otherTicket := issue(from)
	originCall(t, h, e, ingestPath, data, 409, auth(otherTicket))
	// The additional Lite may read the same core in private, but its
	// opt-in core reference cannot be delivered via the fallback origin.
	matched := second
	matched.Node.OS, matched.Node.CoreRef = "linux", testCoreID
	if !ingest.ValidBatchForChannel(&matched, ns.Channel) {
		t.Fatal("invalid private Lite comparison fixture")
	}
	originCall(t, h, e, ingestPath, mustJSON(t, matched), 400, auth(otherTicket))
	originCall(t, h, e, ingestPath, mustJSON(t, second), 200, auth(otherTicket))
	// Approve a real second mode for the same node. Registration succeeds
	// in private but cannot issue a public ticket, even with an active origin.
	fullToken := collectorToken()
	fullDigest := sha256.Sum256([]byte(fullToken))
	fullAgent, fullNS := ingest.WriterIdentity(f.cfg.Namespace, "second", fullDigest, true)
	if _, err := f.cfg.Collectors.RequestWriter(t.Context(), f.cfg.Namespace, "second", fullDigest, now, true); err != nil {
		t.Fatal(err)
	}
	if err := f.cfg.Collectors.Decide(t.Context(), fullAgent, "approve", now); err != nil {
		t.Fatal(err)
	}
	fullWriter := machinePeer("100.64.0.5", fullToken)
	fullReg, _ := collectorSample(fullNS, fullAgent, "100.64.0.5", "source", protocol.PathTypePeerRelay, time.Now().UTC())
	f.request(t, browser, registerPath, mustJSON(t, fullReg), 204, fullWriter)
	f.request(t, browser, fallbackPath, req, 403, fullWriter)
	if err := f.cfg.Collectors.Decide(t.Context(), agent, "revoke", now); err != nil {
		t.Fatal(err)
	}
	originCall(t, h, e, ingestPath, mustJSON(t, second), 403, auth(otherTicket))

	// A still-valid fallback ticket cannot outlive its paired Lite grant.
	pairedTicket := issue(primary)
	originCall(t, h, e, ingestPath, data, 200, auth(pairedTicket))
	if err := f.cfg.Collectors.Decide(t.Context(), f.cfg.AgentID, "revoke", now); err != nil {
		t.Fatal(err)
	}
	originCall(t, h, e, ingestPath, data, 403, auth(pairedTicket))
	f.request(t, browser, fallbackPath, req, 403, primary)
}

func TestConcurrentTicketReplacement(t *testing.T) {
	f := makeWebTest(t, false)
	a := NewFallbackAccess(f.db, f.cfg)
	e := testOrigin(false)
	writer := privateWriter{agent: f.cfg.AgentID, ns: f.cfg.Namespace}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			for j := 0; j < 30; j++ {
				g := a.enable(e.Host)
				ticket, _ := a.issue(e.Host, writer)
				digest := sha256.Sum256([]byte(ticket.Token))
				a.lookUp(g, digest)
				a.disable(g)
				if _, ok := a.lookUp(g, digest); ok {
					t.Error("disabled ticket still active")
				}
			}
		})
	}
	wg.Wait()
}

func TestOriginsConfigExactAndClosed(t *testing.T) {
	f := makeWebTest(t, false)
	w, up := testOrigin(true), testOrigin(false)
	cfg := OriginConfig{Web: &w, Telemetry: &up}
	wire := string(mustJSON(t, cfg))
	parsed, err := DecodeOriginConfig([]byte(wire), f.cfg)
	if err != nil || parsed.Web == nil || parsed.Telemetry == nil || *parsed.Web != w || *parsed.Telemetry != up {
		t.Fatal("canonical config")
	}
	for _, bad := range []string{"", "[]", "null", "{", wire + "{}", strings.Repeat(" ", 4097) + wire,
		`{"web":null}`, `{"other":{}}`, `{"telemetry":{}}`, strings.Replace(wire, `"host":`, `"host":"ignored.test","host":`, 1),
		strings.Replace(wire, `"interface":`, `"Interface":`, 1), strings.Replace(wire, `"telemetry"`, `"web"`, 1),
		strings.Replace(wire, `"host":`, `"unknown":true,"host":`, 1), strings.Replace(wire, `"connector":`, `"connectorA":`, 1),
	} {
		if c, err := DecodeOriginConfig([]byte(bad), f.cfg); err == nil || c.Web != nil || c.Telemetry != nil {
			t.Fatal("unexpected listener configuration")
		}
	}
	if c, err := DecodeOriginConfig([]byte("{}"), f.cfg); err != nil || c.Web != nil || c.Telemetry != nil {
		t.Fatal("default listeners")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o := Origins{DB: f.db, Private: f.cfg}
	calls := 0
	if err := o.Run(ctx, func(context.Context) (OriginConfig, error) {
		calls++
		return OriginConfig{}, nil
	}, func(msg string) {
		if msg != "Origin configuration applied" {
			t.Error("disabled state rejected")
		}
		cancel()
	}); err != nil || calls != 1 {
		t.Fatal("closed run")
	}
}

func TestPublicGrantBoundToOneService(t *testing.T) {
	f := makeWebTest(t, false)
	f.cfg.Fallback = NewFallbackAccess(f.db, f.cfg)
	for _, change := range []func(*PrivateConfig){
		func(c *PrivateConfig) { c.Namespace.LocalNodeID = "different" },
		func(c *PrivateConfig) { c.ReaderNodeID = "different" },
		func(c *PrivateConfig) { c.AgentID = "different" },
		func(c *PrivateConfig) { c.AgentDigest = sha256.Sum256([]byte(rand.Text())) },
	} {
		bad := f.cfg
		change(&bad)
		if _, err := NewPrivateHandler(f.db, bad); err == nil {
			t.Fatal("changed service shared capability")
		}
	}
}
