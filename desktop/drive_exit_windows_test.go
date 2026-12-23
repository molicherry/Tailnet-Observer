package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Simulate the exact named-pipe ordering without creating a share. First
// Close cancels a pending native operation and waits. The canceled Accept
// must allow the underlying listener loop to process its shutdown signal.
type closingDrivePipe struct {
	entered, aborted, released chan struct{}
	finish                     sync.Once
	closes                     atomic.Int32
}

func (p *closingDrivePipe) Addr() net.Addr { return nil }
func (p *closingDrivePipe) Accept() (net.Conn, error) {
	close(p.entered)
	<-p.aborted
	return nil, windows.ERROR_OPERATION_ABORTED
}
func (p *closingDrivePipe) release() { p.finish.Do(func() { close(p.released) }) }
func (p *closingDrivePipe) Close() error {
	if p.closes.Add(1) == 1 {
		close(p.aborted)
		<-p.released
	} else {
		p.release()
	}
	return nil
}

func TestDriveCloseDuringConnect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wait, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	pipe := &closingDrivePipe{entered: make(chan struct{}), aborted: make(chan struct{}), released: make(chan struct{})}
	defer pipe.release()
	server := &http.Server{ReadHeaderTimeout: time.Second}
	served, closed := make(chan error, 1), make(chan error, 1)
	go func() { served <- server.Serve(drivePipeListener{pipe, ctx}) }()
	select {
	case <-pipe.entered:
	case <-wait.Done():
		t.Fatal("server did not enter accept")
	}
	cancel()
	go func() { closed <- server.Close() }()
	select {
	case err := <-closed:
		if err != nil || pipe.closes.Load() != 2 {
			t.Fatal("canceled accept did not finish the underlying close")
		}
	case <-wait.Done():
		t.Fatal("pipe cancellation blocked server shutdown")
	}
	select {
	case err := <-served:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatal("server did not report shutdown", err)
		}
	case <-wait.Done():
		t.Fatal("serve did not exit")
	}
}

type acceptFailure struct {
	net.Listener
	failure error
	closed  bool
}

func (l *acceptFailure) Accept() (net.Conn, error) { return nil, l.failure }
func (l *acceptFailure) Close() error              { l.closed = true; return net.ErrClosed }

func TestDriveAcceptKeepsFailures(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		for _, cause := range []error{windows.ERROR_OPERATION_ABORTED, windows.ERROR_ACCESS_DENIED, net.ErrClosed} {
			ctx, cancel := context.WithCancel(t.Context())
			if canceled {
				cancel()
			}
			pipe := &acceptFailure{failure: cause}
			_, err := (drivePipeListener{pipe, ctx}).Accept()
			cancel()
			want := canceled && errors.Is(cause, windows.ERROR_OPERATION_ABORTED)
			if pipe.closed != want || !errors.Is(err, cause) || want && !errors.Is(err, net.ErrClosed) {
				t.Fatal("changed accept or close error", canceled, cause, err)
			}
		}
	}
}
