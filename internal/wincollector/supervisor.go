// Package wincollector manages the optional Windows Full background writer.
// It has no VPN controls and never sees writer credentials or telemetry.
package wincollector

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	Absent           = "absent"
	Unavailable      = "unavailable"
	Starting         = "starting"
	CheckingCore     = "checking-core"
	CheckingFeed     = "checking-feed"
	CheckingReceiver = "checking-receiver"
	Waiting          = "waiting-vpn"
	Pending          = "pending"
	Approved         = "approved"
	Sending          = "reporting"
	Buffering        = "buffering"
	Retrying         = "retrying"
	Rejected         = "rejected"
	Invalid          = "invalid"
	Stopping         = "stopping"
	Stopped          = "stopped"
	Stale            = "stale"
)

var (
	ErrSetup     = errors.New("background collector configuration unavailable")
	ErrRejected  = errors.New("background collector approval required")
	ErrTransient = errors.New("background collector temporarily unavailable")
)

// RetryAfter transports only a validated delay to the supervisor. The
// enrollment response and the original error never reach the service log.
func RetryAfter(after time.Duration) error {
	if after < 0 || after > 24*time.Hour {
		return ErrSetup
	}
	if after == 0 {
		return ErrTransient
	}
	return deferredRetry{after: after}
}

type deferredRetry struct{ after time.Duration }

func (deferredRetry) Error() string { return ErrTransient.Error() }
func (deferredRetry) Unwrap() error { return ErrTransient }

// The normal backoff is bounded independently of a longer server hold.
// Zero is the existing "unspecified" public value. Do not promise an early
// retry by shortening the wait to fit the public 120-second status range.
func retryDelay(backoff int, err error) (time.Duration, int) {
	wait := time.Duration(backoff) * time.Second
	var hold deferredRetry
	if errors.As(err, &hold) {
		wait = max(wait, hold.after)
	}
	if wait > 120*time.Second {
		return wait, 0
	}
	return wait, int((wait + time.Second - 1) / time.Second)
}

// Health is a closed, non-sensitive vocabulary. A receipt may acknowledge
// backlog. It does not establish that the most recent sample was delivered.
type Health struct {
	State        string
	Updated      int64
	LastAck      int64
	RetrySeconds int
}

func (h Health) Valid() bool {
	if h.Updated <= 0 || h.LastAck < 0 || h.LastAck > h.Updated || h.RetrySeconds < 0 || h.RetrySeconds > 120 {
		return false
	}
	switch h.State {
	case CheckingCore, CheckingFeed, CheckingReceiver, Waiting, Retrying:
		return true
	case Sending:
		return h.LastAck > 0 && h.RetrySeconds == 0
	case Starting, Pending, Approved, Buffering, Invalid, Rejected, Stopping, Stopped:
		return h.RetrySeconds == 0
	}
	return false
}

func (h Health) blocked() bool { return h.State == Rejected || h.State == Invalid }

// A failed store or writer never schedules another worker until it exits.
// The reporting callback is synchronous to the writer. It carries no raw
// backend error or identifier, and does no I/O while updating shared state.
type Worker func(context.Context, func(string)) error

type Supervisor struct {
	Run     Worker
	Publish func(Health) error
	now     func() time.Time
	wait    func(context.Context, time.Duration) error
	pulse   time.Duration
}

func delay(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func (s Supervisor) Serve(parent context.Context) error {
	if s.Run == nil || s.Publish == nil {
		return ErrSetup
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.wait == nil {
		s.wait = delay
	}
	if s.pulse <= 0 {
		s.pulse = 15 * time.Second
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Only this goroutine owns the status sink. A full worker cannot flood
	// the registry or keep a stale service alive after cancellation.
	var mu sync.Mutex
	state := Health{State: Starting}
	signal := make(chan struct{}, 1)
	record := func(phase string, retry int) {
		mu.Lock()
		if !state.blocked() {
			state.State = phase
			state.RetrySeconds = retry
			if phase == Sending {
				state.LastAck = s.now().Unix()
			}
		}
		mu.Unlock()
		select {
		case signal <- struct{}{}:
		default:
		}
	}
	snapshot := func() Health {
		mu.Lock()
		h := state
		mu.Unlock()
		h.Updated = s.now().Unix()
		if h.LastAck > h.Updated {
			h.LastAck = 0
			if h.State == Sending {
				h.State = Buffering
			}
		}
		return h
	}
	publish := func() error {
		h := snapshot()
		if !h.Valid() || s.Publish(h) != nil {
			return ErrSetup
		}
		return nil
	}
	if err := publish(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		backoff := 2
		for ctx.Err() == nil {
			var delivered atomic.Bool
			workerCtx, stop := context.WithCancel(ctx)
			err := s.Run(workerCtx, func(phase string) {
				if workerCtx.Err() != nil {
					return
				}
				switch phase {
				case Starting, CheckingCore, CheckingFeed, CheckingReceiver, Waiting, Pending, Approved, Buffering, Sending, Retrying:
					if phase == Sending {
						delivered.Store(true)
					}
					record(phase, 0)
				}
			})
			stop()
			if ctx.Err() != nil {
				break
			}
			if errors.Is(err, ErrRejected) {
				record(Rejected, 0)
				done <- ErrRejected
				return
			}
			if errors.Is(err, ErrSetup) || !errors.Is(err, ErrTransient) {
				record(Invalid, 0)
				done <- ErrSetup
				return
			}
			if delivered.Load() {
				backoff = 2
			}
			phase := snapshot().State
			switch phase {
			case CheckingCore, CheckingFeed, CheckingReceiver, Waiting:
				// Keep the last incomplete prerequisite visible during backoff.
			default:
				phase = Retrying
			}
			wait, seconds := retryDelay(backoff, err)
			record(phase, seconds)
			if s.wait(ctx, wait) != nil {
				break
			}
			backoff = min(backoff*2, 120)
		}
		done <- ctx.Err()
	}()
	tick := time.NewTicker(s.pulse)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if !snapshot().blocked() {
				record(Stopped, 0)
			}
			return errors.Join(err, publish())
		case <-signal:
		case <-tick.C:
		case <-ctx.Done():
			record(Stopping, 0)
			stopErr := publish()
			err := <-done
			record(Stopped, 0)
			return errors.Join(err, stopErr, publish())
		}
		if err := publish(); err != nil {
			cancel()
			return errors.Join(err, <-done)
		}
	}
}
