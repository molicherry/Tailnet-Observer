//go:build windows && ts_omit_logtail

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"tailscale.com/ipn/ipnstate"
)

// These signals are diagnostic only. Never format or retain log arguments.
// In particular, Close can run a second, best-effort logout after a failed
// explicit call. That must not turn a failed exit into a successful one.
type temporaryLogoutTrace struct {
	direct, shutdown atomic.Uint32
	profileError     atomic.Bool
}

const (
	logoutSuccess = iota + 1
	logoutFailure
)

func (tr *temporaryLogoutTrace) logf(format string, args ...any) {
	switch {
	case strings.HasSuffix(format, "TryLogout control response: mustRegen=%v, newURL=%v, err=%v") && len(args) >= 3:
		if args[len(args)-1] != nil {
			tr.direct.Store(logoutFailure)
		} else {
			tr.direct.Store(logoutSuccess)
		}
	case strings.HasSuffix(format, "error deleting profile: %v"):
		tr.profileError.Store(true)
	case strings.HasSuffix(format, "logged out ephemeral node on shutdown"):
		tr.shutdown.Store(logoutSuccess)
	case strings.HasSuffix(format, "failed to log out ephemeral node on shutdown after %v: %v"):
		tr.shutdown.Store(logoutFailure)
	}
}

func temporarySignal(n uint32) string {
	switch n {
	case logoutSuccess:
		return "ok"
	case logoutFailure:
		return "failed"
	default:
		return "unseen"
	}
}

func temporaryError(err error) string {
	var network net.Error
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, net.ErrClosed):
		return "closed"
	case errors.As(err, &network):
		if network.Timeout() {
			return "timeout"
		}
		return "network"
	default:
		return "error"
	}
}

type temporaryLogoutClient interface {
	Logout(context.Context) error
	StatusWithoutPeers(context.Context) (*ipnstate.Status, error)
}

func temporarySignedOut(ctx context.Context, c temporaryLogoutClient) string {
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err := c.StatusWithoutPeers(ctx)
		if ctx.Err() != nil {
			return "deadline"
		}
		if err != nil || st == nil {
			return "unavailable"
		}
		if st.BackendState == "NeedsLogin" && len(st.TailscaleIPs) == 0 {
			return "signed-out"
		}
		select {
		case <-ctx.Done():
			return "unconfirmed"
		case <-tick.C:
		}
	}
}

func (tr *temporaryLogoutTrace) finish(
	c temporaryLogoutClient, closeServer func() error, limit time.Duration,
) (string, bool) {
	// Teardown must be independent of the completed or canceled test.
	ctx, stop := context.WithTimeout(context.Background(), limit)
	defer stop()
	started := time.Now()
	err := c.Logout(ctx)
	elapsed := time.Since(started).Milliseconds()
	direct, profile := tr.direct.Load(), tr.profileError.Load()
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	state := temporarySignedOut(read, c)
	cancel()
	closeErr := closeServer()
	summary := fmt.Sprintf("logout=%s ms=%d control=%s profile_error=%t state=%s close=%s automatic=%s",
		temporaryError(err), elapsed, temporarySignal(direct), profile, state,
		temporaryError(closeErr), temporarySignal(tr.shutdown.Load()))
	return summary, err == nil && state == "signed-out" && closeErr == nil
}
