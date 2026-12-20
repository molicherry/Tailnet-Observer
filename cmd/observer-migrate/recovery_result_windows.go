package main

import (
	"context"
	"errors"
	"time"
)

var errWinResultUnknown = errors.New("could not verify the recovery record for this run")

// The service and its recovery guard own every retry. Once the operator's
// lock and program handles have been released, the CLI can observe a slow
// startup using only the normal read-only status command.
func winOperator(ctx context.Context, cmd command, run func(context.Context, command) (transaction, error)) (transaction, error) {
	t, err := run(ctx, cmd)
	if cmd.action != "rollback" || cmd.id != t.ID || !t.valid() || t.Phase != recovering ||
		t.Attempts != 1 || !onlyWinStartupTimeout(err) {
		return t, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	until, _ := ctx.Deadline() // WithTimeout always supplies a deadline.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return t, errors.Join(err, ctx.Err())
		case <-tick.C:
		}
		if ctx.Err() != nil || !time.Now().Before(until) {
			return t, errors.Join(err, ctx.Err())
		}
		next, readErr := run(ctx, command{action: "status"})
		if ctx.Err() != nil || !time.Now().Before(until) {
			return t, errors.Join(err, readErr, ctx.Err())
		}
		if readErr == errExclusive {
			continue
		}
		if readErr != nil {
			return t, errors.Join(err, errWinResultUnknown, readErr)
		}
		expected := t
		expected.Attempts, expected.Phase = next.Attempts, next.Phase
		if !next.valid() || next != expected || next.Attempts < t.Attempts {
			return t, errors.Join(err, errWinResultUnknown, errState)
		}
		switch next.Phase {
		case restored:
			if next.Attempts < maxAttempts {
				return next, nil
			}
		case rescue:
			if next.Attempts == maxAttempts {
				return next, err
			}
		case recovering:
			if next.Attempts < maxAttempts {
				t = next
				continue
			}
		}
		return t, errors.Join(err, errWinResultUnknown, errState)
	}
}

// revert joins the recovery marker and the failed check. Extra failures
// (including journal writes and releasing handles) must remain visible.
func onlyWinStartupTimeout(err error) bool {
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return false
	}
	parts := joined.Unwrap()
	return len(parts) == 2 && parts[0] == errRestore && parts[1] == errWinOriginalTimeout
}
