//go:build integration && loopbacklab && soaklab && windows

// Build separately from the mixed writers, without resourcelab. This
// control links only the standard library and the loopback test helper.
package phase3_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestClockedLoopback(t *testing.T) {
	runClockedLoopback(t, false)
}

// Mirror the ten persistent IPv4 listeners in the synthetic mixed workload.
// Do not link the application, import its state, or reuse TCP connections.
func TestFixedClockedLoopback(t *testing.T) {
	runClockedLoopback(t, true)
}

func runClockedLoopback(t *testing.T, fixed bool) {
	t.Helper()
	const width = 10
	type observation struct {
		elapsed time.Duration
		err     error
	}
	var calls atomic.Int64
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/test" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	var servers [width]*httptest.Server
	var received [width]atomic.Int64
	if fixed {
		for i := range servers {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received[i].Add(1)
				h.ServeHTTP(w, r)
			}))
			t.Cleanup(s.Close)
			a, ok := s.Listener.Addr().(*net.TCPAddr)
			if !ok || !a.IP.Equal(net.IPv4(127, 0, 0, 1)) || a.Port == 0 {
				t.Fatal("expected fixed IPv4 loopback")
			}
			servers[i] = s
		}
	}
	start := time.Now()
	t.Logf("control_origin_us=%d fixed=%t", start.UnixMicro(), fixed)
	for tick := 0; tick < 8; tick++ {
		select {
		case <-t.Context().Done():
			t.Fatal("control canceled")
		case <-time.After(time.Until(start.Add(time.Duration(tick) * 30 * time.Second))):
		}
		before := calls.Load()
		results := make(chan observation, width)
		for i := range width {
			go func() {
				if fixed {
					d, err := requestLoopback(t.Context(), servers[i])
					results <- observation{d, err}
					return
				}
				d, err := ownLoopback(t.Context(), httptest.NewServer(h))
				results <- observation{d, err}
			}()
		}
		var slow, failed, winsock, expired int
		var longest time.Duration
		for range width {
			r := <-results
			longest = max(longest, r.elapsed)
			if r.elapsed >= time.Second {
				slow++
			}
			if r.err != nil {
				failed++
				if errors.Is(r.err, syscall.Errno(10060)) {
					winsock++
				}
				if errors.Is(r.err, context.DeadlineExceeded) {
					expired++
				}
			}
		}
		total := calls.Load() - before
		t.Logf("control_tick=%d elapsed_ms=%d calls=%d failed=%d wsa_timeout=%d deadlines=%d slow=%d worst_ms=%d", tick, time.Since(start).Milliseconds(), total, failed, winsock, expired, slow, longest.Milliseconds())
		if failed != 0 || total != width {
			t.Error("independent loopback delivery failed")
		}
		if fixed {
			for i := range received {
				if n := received[i].Swap(0); n != 1 {
					t.Errorf("tick=%d listener=%d requests=%d", tick, i, n)
				}
			}
		}
	}
}
