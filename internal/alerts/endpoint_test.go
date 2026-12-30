package alerts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAlertNotificationRejectsUntrustedConfiguration(t *testing.T) {
	for _, ip := range []string{"", "127.0.0.1", "::1", "::ffff:100.64.0.1", "100.127.255.254", "10.1.0.1", "172.30.0.1", "192.168.0.1", "169.254.1.2", "192.0.0.9", "192.31.196.1", "192.0.2.1", "198.19.1.1", "198.51.100.11", "203.0.113.2", "224.0.0.1", "240.0.0.2", "0.0.0.0", "2001:db8::1"} {
		if _, e := NewEndpoint("example.com", ip); e == nil {
			t.Fatalf("accepted %s", ip)
		}
	}
	for _, h := range []string{"", "localhost", "example.local", "example.ts.net", "test.example", "a..com", "127.0.0.1", "https://example.com", "EXAMPLE.com", "example.com/extra", "user@example.com", "example.com:8443", "example.com#x", "example.com?arg", "-bad.com", "example.com.", "x\n.example.com"} {
		if _, e := NewEndpoint(h, "1.2.3.4"); e == nil {
			t.Fatalf("accepted %q", h)
		}
	}
}

// Keep the TLS handshake and actual HTTP bytes, but make connection
// establishment independent of the OS ephemeral port pool.
type alertListener struct {
	pending chan net.Conn
	done    chan struct{}
	once    sync.Once
}

func (l *alertListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.pending:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *alertListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *alertListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443} }
func TestAlertNotificationPinnedAndMinimal(t *testing.T) {
	endpoint, err := NewEndpoint("example.com", "1.2.3.4")
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, e := io.ReadAll(r.Body)
		if e != nil || string(data) != `{"version":"local-1","counts":[{"rule":"inbound_gaps","state":"opened","count":2}]}` ||
			r.URL.String() != "/observer/events" || r.Method != "POST" || r.Host != "example.com" || r.TLS.ServerName != "example.com" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected outbound material")
		}
		if count.Add(1) == 1 {
			http.Redirect(w, r, "https://example.org", 307)
			return
		}
		w.WriteHeader(204)
	}))
	if e := s.Listener.Close(); e != nil {
		t.Fatal(e)
	}
	link := &alertListener{pending: make(chan net.Conn), done: make(chan struct{})}
	s.Listener = link
	s.StartTLS()
	defer s.Close()
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	cfg := &tls.Config{ServerName: "example.com", RootCAs: pool, MinVersion: tls.VersionTLS12}
	connect := func(ctx context.Context, n, a string) (net.Conn, error) {
		if n != "tcp4" || a != "1.2.3.4:443" {
			return nil, errors.New("not pinned")
		}
		aConn, bConn := net.Pipe()
		select {
		case link.pending <- bConn:
			return aConn, nil
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), aConn.Close(), bConn.Close())
		}
	}
	t.Setenv("HTTPS_PROXY", "http://localhost:1")
	list := []Notice{{Loss, "opened", 2}}
	if e := endpoint.deliver(t.Context(), list, connect, cfg); e != errDelivery || count.Load() != 1 {
		t.Fatalf("followed redirect: %v", e)
	}
	if e := endpoint.deliver(t.Context(), list, connect, cfg); e != nil || count.Load() != 2 {
		t.Fatalf("post failed: %v", e)
	}
	wrong := cfg.Clone()
	wrong.ServerName = "other.example"
	if e := endpoint.deliver(t.Context(), list, connect, wrong); e != errDelivery || count.Load() != 2 {
		t.Fatalf("accepted unverified endpoint: %v", e)
	}
	list[0].Rule = strings.Repeat("x", 1000)
	if e := endpoint.deliver(t.Context(), list, connect, cfg); e != ErrInvalid {
		t.Fatal("unvalidated payload")
	}
}
