//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// Use the same HTTP handler, writer and SQLite assertions as the TCP lab
// in another process. No OS listener or network address is allocated.
func TestMixedPipePipeline(t *testing.T) {
	runMixed(t, interval, [5]int{1, 2, 4, 5, 7}, true)
}

func TestTwelveHourMixedPipe(t *testing.T) {
	runMixed(t, 15*time.Minute, [5]int{8, 16, 32, 36, 48}, true)
}

type mixPipe struct {
	waiting chan net.Conn
	done    chan struct{}
	once    sync.Once
}

func newMixPipe() *mixPipe {
	return &mixPipe{waiting: make(chan net.Conn), done: make(chan struct{})}
}

func (l *mixPipe) Network() string { return "pipe" }
func (l *mixPipe) String() string  { return "lab-pipe" }
func (l *mixPipe) Addr() net.Addr  { return l }

func (l *mixPipe) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case c := <-l.waiting:
		return c, nil
	}
}

func (l *mixPipe) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *mixPipe) connect(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, b := net.Pipe()
	select {
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), a.Close(), b.Close())
	case <-l.done:
		return nil, errors.Join(net.ErrClosed, a.Close(), b.Close())
	case l.waiting <- b:
		return a, nil
	}
}
