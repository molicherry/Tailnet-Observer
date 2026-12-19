//go:build integration && loopbacklab && soaklab && windows && !resourcelab

// Compare a newly dialed socket with an already connected socket at the
// same instant. Only the process's own HTTP fixture is used. Writing the
// request directly prevents Transport from silently reopening the old socket.
package phase3_test

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type socketExchange struct {
	elapsed time.Duration
	stage   string
	err     error
}

func localExchange(ctx context.Context, c net.Conn, r *bufio.Reader, url string, index int) error {
	until, ok := ctx.Deadline()
	if !ok {
		return errors.New("test I/O requires a deadline")
	}
	if err := c.SetDeadline(until); err != nil {
		return err
	}
	done := make(chan error, 1)
	cancel := context.AfterFunc(ctx, func() {
		done <- c.SetDeadline(time.Now())
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err == nil {
		req.Header.Set("X-Test-Index", strconv.Itoa(index))
		err = req.Write(c)
	}
	if err == nil {
		var resp *http.Response
		resp, err = http.ReadResponse(r, req)
		if err == nil {
			if resp.StatusCode != http.StatusNoContent || resp.Header.Get("X-Test-Index") != strconv.Itoa(index) {
				err = errors.New("invalid reply")
			}
			err = errors.Join(err, resp.Body.Close())
		}
	}
	if !cancel() {
		err = errors.Join(err, <-done, ctx.Err())
	}
	return err
}

func TestClockedConnectionPair(t *testing.T) {
	const rounds = 32
	var retainedCalls, freshCalls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n, err := strconv.Atoi(req.Header.Get("X-Test-Index"))
		if err != nil || n < 0 || n >= rounds || req.Method != http.MethodGet {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.URL.Path {
		case "/retained":
			retainedCalls.Add(1)
		case "/fresh":
			freshCalls.Add(1)
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Test-Index", strconv.Itoa(n))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	addr, ok := srv.Listener.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.IsLoopback() {
		t.Fatal("expected a private loopback listener")
	}
	dial := func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr.String())
	}
	first, stop := context.WithTimeout(t.Context(), 5*time.Second)
	retained, err := dial(first)
	stop()
	if err != nil {
		t.Fatalf("retained setup failed os_timeout=%t", errors.Is(err, syscall.Errno(10060)))
	}
	defer func() {
		if err := retained.Close(); err != nil {
			t.Error("retained close failed")
		}
	}()
	reader := bufio.NewReader(retained)
	start := time.Now()
	for i := range rounds {
		select {
		case <-t.Context().Done():
			t.Fatal("paired control canceled")
		case <-time.After(time.Until(start.Add(time.Duration(i) * 30 * time.Second))):
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		result := make(chan socketExchange, 1)
		go func() {
			begin := time.Now()
			conn, err := dial(ctx)
			d := time.Since(begin)
			if err != nil {
				result <- socketExchange{d, "connect", err}
				return
			}
			err = localExchange(ctx, conn, bufio.NewReader(conn), srv.URL+"/fresh", i)
			result <- socketExchange{d, "exchange", errors.Join(err, conn.Close())}
		}()
		begin := time.Now()
		keptErr := localExchange(ctx, retained, reader, srv.URL+"/retained", i)
		kept := time.Since(begin)
		newSocket := <-result
		cancel()
		t.Logf("pair_tick=%d retained_ok=%t retained_us=%d fresh_ok=%t last_stage=%s dial_us=%d os_timeout=%t deadline=%t",
			i, keptErr == nil, kept.Microseconds(), newSocket.err == nil, newSocket.stage, newSocket.elapsed.Microseconds(),
			errors.Is(newSocket.err, syscall.Errno(10060)), errors.Is(newSocket.err, context.DeadlineExceeded))
		if keptErr != nil || newSocket.err != nil {
			t.Error("paired socket delivery failed")
		}
	}
	t.Logf("pair_total=%d retained_calls=%d fresh_calls=%d", rounds, retainedCalls.Load(), freshCalls.Load())
	if retainedCalls.Load() != rounds || freshCalls.Load() != rounds {
		t.Error("incomplete paired server receipts")
	}
}
