//go:build integration && loopbacklab

// Run with only integration,loopbacklab so neither the SDK nor a VPN
// implementation is linked into this independent Windows control.
package phase3_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestOnlyLocalHTTPOwner(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(http.Handler) *httptest.Server
	}{
		{"HTTP", httptest.NewServer},
		{"HTTPS", httptest.NewTLSServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const count = 20
			const timedOut = syscall.Errno(10060) // WSAETIMEDOUT
			var calls atomic.Int64
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/test" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				calls.Add(1)
				w.WriteHeader(http.StatusNoContent)
			})
			var failures, winsock, expired int
			var worst time.Duration
			for i := 0; i < count; i++ {
				// Every sample has its own server, HTTP transport and socket.
				elapsed, err := ownLoopback(t.Context(), tc.start(handler))
				worst = max(worst, elapsed)
				if err != nil {
					failures++
					if errors.Is(err, timedOut) {
						winsock++
					}
					if errors.Is(err, context.DeadlineExceeded) {
						expired++
					}
				}
			}
			t.Logf("loopback=%s total=%d calls=%d failed=%d winsock_timeout=%d deadline=%d max_connect=%s",
				tc.name, count, calls.Load(), failures, winsock, expired, worst.Round(time.Microsecond))
			if failures != 0 || calls.Load() != count {
				t.Fatal("standalone loopback failure")
			}
		})
	}
}

func ownLoopback(parent context.Context, srv *httptest.Server) (time.Duration, error) {
	defer srv.Close()
	return requestLoopback(parent, srv)
}

// Each request has a fresh transport, even if its listener is reused.
func requestLoopback(parent context.Context, srv *httptest.Server) (time.Duration, error) {
	tcp, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok || !tcp.IP.IsLoopback() {
		return 0, errors.New("expected own loopback listener")
	}
	target := tcp.String()
	base, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		return 0, errors.New("unexpected loopback transport")
	}
	tr := base.Clone()
	defer tr.CloseIdleConnections()
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	var elapsed atomic.Int64
	var attempts atomic.Int32
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tr.DialContext = func(call context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != target || attempts.Add(1) != 1 {
			return nil, errors.New("unexpected destination")
		}
		// The HTTP transport can detach a dial from its request. Bound
		// it to this sample, including when the parent test is canceled.
		dial, stop := context.WithCancel(ctx)
		defer stop()
		release := context.AfterFunc(call, stop)
		defer release()
		start := time.Now()
		conn, err := (&net.Dialer{}).DialContext(dial, network, addr)
		elapsed.Store(int64(time.Since(start)))
		return conn, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/test", nil)
	if err != nil {
		return 0, err
	}
	resp, err := tr.RoundTrip(req)
	d := time.Duration(elapsed.Load())
	if err != nil {
		return d, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusNoContent || attempts.Load() != 1 {
		err = errors.Join(err, errors.New("unexpected response"))
	}
	return d, errors.Join(err, resp.Body.Close())
}
