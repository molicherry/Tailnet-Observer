package main

import (
	"context"
	"errors"
	"time"
)

// The boot decision and restart limits are shared by the early boot hook
// and all subsequent watchdog ticks. Only the native host supplies services.
type bbServices interface {
	machine
	findCore(context.Context, transaction) (string, error)
	restartCore(context.Context, transaction) (string, error)
	stopWriter(context.Context, transaction) error
	runWriter(context.Context, transaction, bool, time.Time) error
}

type bbWatchState struct {
	core      bbFailures
	nextProbe time.Time
	good      string
	probeErr  error
}

func (w *bbWatchState) tick(ctx context.Context, m bbServices, t *transaction, now time.Time) error {
	if !t.valid() || t.Phase != committed || !t.Original.Enabled {
		return errState
	}
	instance, e := m.findCore(ctx, *t)
	if e != nil {
		w.good, w.nextProbe, w.core.up = "", time.Time{}, time.Time{}
		return e
	}
	var writerErr error
	if instance == "" {
		w.good = ""
		w.nextProbe = time.Time{}
		// A damaged/absent writer must not block restoration of the same
		// committed core. An actual rollback separately fences the writer.
		writerErr = m.stopWriter(ctx, *t)
		start, exhausted := w.core.absent(now)
		if exhausted {
			if e = m.prepareRevert(ctx, *t); e != nil {
				return errors.Join(e, writerErr)
			}
			return errors.Join(revert(m, t, errBBStart), writerErr)
		}
		if !start {
			return errors.Join(errBBStart, writerErr)
		}
		instance, e = m.restartCore(ctx, *t)
		if e != nil {
			return errors.Join(e, writerErr)
		}
	}
	if !runID.MatchString(instance) {
		w.good, w.nextProbe, w.core.up = "", time.Time{}, time.Time{}
		return errConflict
	}
	if t.Invocation != instance {
		// Require a fresh proof after every process change, even before the
		// next scheduled check, and only accept a durably bound invocation.
		w.good = ""
		w.nextProbe = time.Time{}
		w.core.up = time.Time{}
		next := *t
		next.Invocation = instance
		if e = m.save(next); e != nil {
			return e
		}
		*t = next
	}
	if !now.Before(w.nextProbe) {
		w.nextProbe = now.Add(15 * time.Second)
		id, err := m.inspect(ctx, *t)
		if err == nil && !bbMatch(*t, id) {
			err = errIdentity
		}
		w.probeErr = err
		if err == nil {
			w.good = instance
			w.core.healthy(now)
		} else {
			w.good, w.core.up = "", time.Time{}
		}
	}
	// No new probe does not imply recovery. Preserve the failure until a
	// fresh proof and retry the writer fence on an identity mismatch.
	if errors.Is(w.probeErr, errIdentity) {
		return errors.Join(w.probeErr, m.stopWriter(ctx, *t), writerErr)
	}
	if writerErr != nil {
		return writerErr
	}
	// A control-plane outage alone does not count as a VPN crash. A live
	// writer still verifies its own source and destination before reporting.
	return errors.Join(w.probeErr, m.runWriter(ctx, *t, w.good == instance, now))
}
