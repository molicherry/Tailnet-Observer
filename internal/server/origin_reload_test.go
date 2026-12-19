package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

// Only the interface binding and the polling clock are synthetic. HTTP,
// connection admission, session state, SQLite and the supervisors are real.
type originPipe struct {
	ep        OriginEndpoint
	in        chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
}

type pipePeer struct {
	net.Conn
	src, dst net.Addr
}

func (p pipePeer) LocalAddr() net.Addr  { return p.dst }
func (p pipePeer) RemoteAddr() net.Addr { return p.src }
func (l *originPipe) Addr() net.Addr    { return net.TCPAddrFromAddrPort(l.ep.Listen) }

func (l *originPipe) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case c := <-l.in:
		return c, nil
	}
}

func (l *originPipe) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return nil
}

func (l *originPipe) stopped() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

func (l *originPipe) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, backend := net.Pipe()
	src := net.TCPAddrFromAddrPort(netip.AddrPortFrom(l.ep.Connector, 3001))
	select {
	case l.in <- pipePeer{backend, src, l.Addr()}:
		return client, nil
	case <-l.done:
		return nil, errors.Join(net.ErrClosed, client.Close(), backend.Close())
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), client.Close(), backend.Close())
	}
}

func (l *originPipe) session(t *testing.T, cookie *http.Cookie) (sessionView, *http.Cookie) {
	t.Helper()
	tr := &http.Transport{DialContext: l.dial, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+l.ep.Host+webPrefix+"session", nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	r.Header.Set("X-Observer-Web", "1")
	r.Header.Set("X-Forwarded-Proto", "https")
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	var v sessionView
	err = json.NewDecoder(resp.Body).Decode(&v)
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != 200 || !v.ReadOnly || v.State != "login" || v.CSRF == "" {
		t.Fatal("unknown web session")
	}
	for _, c := range resp.Cookies() {
		if c.Name == publicCookie {
			return v, c
		}
	}
	return v, nil
}

func TestOriginHotReloadPreservesOnlyUnchangedListener(t *testing.T) {
	f := makeWebTest(t, false)
	web, up := testOrigin(true), testOrigin(false)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	f.cfg.Fallback = NewFallbackAccess(f.db, f.cfg)
	path := filepath.Join(t.TempDir(), "origin.sqlite")
	open := func(ctx context.Context, host string) (*storage.WebAuth, error) {
		return storage.OpenWebAuth(ctx, path, OriginWebScope(f.cfg, host))
	}
	a, err := open(ctx, web.Host)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(InitializePublicWeb(ctx, a, f.cfg, web.Host, "viewer", []byte("A4!"+rand.Text()+rand.Text())), a.Close()); err != nil {
		t.Fatal(err)
	}
	o := Origins{DB: f.db, Private: f.cfg, Assets: f.assets, OpenAccounts: open}
	sockets := map[netip.AddrPort]*originPipe{}
	bind := func(_ context.Context, e OriginEndpoint) (net.Listener, error) {
		if last := sockets[e.Listen]; last != nil && !last.stopped() {
			return nil, ErrOrigin
		}
		l := &originPipe{ep: e, in: make(chan net.Conn), done: make(chan struct{})}
		sockets[e.Listen] = l
		return l, nil
	}
	ticks := make(chan time.Time, 1)
	updates := make(chan OriginConfig, 1)
	notices := make(chan string, 1)
	result := make(chan error, 1)
	load := func(ctx context.Context) (OriginConfig, error) {
		select {
		case cfg := <-updates:
			return cfg, nil
		case <-ctx.Done():
			return OriginConfig{}, ctx.Err()
		}
	}
	notify := func(msg string) {
		select {
		case notices <- msg:
		case <-ctx.Done():
		}
	}
	go func() { result <- o.supervise(ctx, load, notify, ticks, bind) }()
	defer func() {
		cancel()
		select {
		case err := <-result:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(7 * time.Second):
			t.Error("supervisor did not drain")
		}
		for _, l := range sockets {
			if !l.stopped() {
				t.Error("leaked listener")
			}
		}
	}()
	first := true
	apply := func(c OriginConfig, valid bool) {
		t.Helper()
		updates <- c
		if !first {
			ticks <- time.Now()
		}
		first = false
		select {
		case <-ctx.Done():
			t.Fatal("reload notification timeout")
		case msg := <-notices:
			if (msg == "Origin configuration applied") != valid {
				t.Fatalf("reload: %s", msg)
			}
		}
	}
	apply(OriginConfig{Web: &web, Telemetry: &up}, true)
	w1, u1 := sockets[web.Listen], sockets[up.Listen]
	view, cookie := w1.session(t, nil)
	if cookie == nil {
		t.Fatal("initial session missing")
	}
	access := o.Private.Fallback
	grant, ok := access.issue(up.Host, privateWriter{agent: "fixture", ns: f.cfg.Namespace})
	if !ok {
		t.Fatal("missing upload capability")
	}
	digest := sha256.Sum256([]byte(grant.Token))
	old := access.current
	apply(OriginConfig{Web: &web}, true)
	if _, ok := access.lookUp(old, digest); ok || !u1.stopped() || w1.stopped() {
		t.Fatal("upload revocation crossed web boundary")
	}
	if again, fresh := w1.session(t, cookie); again.CSRF != view.CSRF || fresh != nil {
		t.Fatal("unchanged session lost")
	}
	apply(OriginConfig{Web: &web, Telemetry: &up}, true)
	u2 := sockets[up.Listen]
	if _, ok := access.lookUp(old, digest); ok || u2 == u1 || u2.stopped() {
		t.Fatal("retired ticket restored")
	}
	newGrant, ok := access.issue(up.Host, privateWriter{agent: "fixture", ns: f.cfg.Namespace})
	if !ok {
		t.Fatal("new ticket refused")
	}
	active := access.current
	apply(OriginConfig{Telemetry: &up}, true)
	if _, ok := access.lookUp(active, sha256.Sum256([]byte(newGrant.Token))); !ok || !w1.stopped() || u2.stopped() {
		t.Fatal("closing web interrupted uploads")
	}
	apply(OriginConfig{Web: &web, Telemetry: &up}, true)
	w2 := sockets[web.Listen]
	if updated, fresh := w2.session(t, cookie); fresh == nil || updated.CSRF == view.CSRF {
		t.Fatal("reopened listener retained old session")
	}
	swappedWeb, swappedUp := web, up
	swappedWeb.Listen, swappedUp.Listen = up.Listen, web.Listen
	apply(OriginConfig{Web: &swappedWeb, Telemetry: &swappedUp}, true)
	if !u2.stopped() || !w2.stopped() {
		t.Fatal("previous endpoints not drained")
	}
	apply(OriginConfig{Web: &web, Telemetry: &web}, false)
	if access.current != nil || !sockets[up.Listen].stopped() || !sockets[web.Listen].stopped() {
		t.Fatal("malformed configuration left listeners running")
	}
	apply(OriginConfig{Web: &web, Telemetry: &up}, true)
}
