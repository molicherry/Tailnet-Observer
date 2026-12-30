package wincollector

import (
	"context"
	"errors"
	"time"
)

// ErrInUse disallows renaming a published image when a running service or a
// concurrent administrator may be using it. Preserve both releases as found.
var ErrInUse = errors.New("collector service state changed during maintenance")

type Activate func(context.Context) error

// updateGuard is backed by one SCM handle for the whole exchange. No start
// command may run merely because an executable exists in the right directory.
type updateGuard struct {
	stopped     func() bool
	stop, start func(context.Context) error
	verify      func(context.Context, bool) bool // true identifies the pre-update release
}

func (g updateGuard) exchange(ctx context.Context, running bool, publish func(Activate) error) error {
	if ctx.Err() != nil || publish == nil || g.stopped == nil {
		return ErrSetup
	}
	if !running {
		// A paused or absent service must stay that way.
		if !g.stopped() {
			return ErrInUse
		}
		return publish(func(c context.Context) error {
			if !g.stopped() {
				return ErrInUse
			}
			return c.Err()
		})
	}
	if g.verify == nil || g.stop == nil || g.start == nil || !g.verify(ctx, true) || ctx.Err() != nil {
		return ErrSetup
	}
	// Once a stop is issued, don't abandon a pending SCM transition when
	// the wizard is canceled. The exchange itself still honors cancellation.
	stop, end := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	err := g.stop(stop)
	end()
	if !g.stopped() {
		return errors.Join(err, ErrInUse)
	}
	if err == nil && ctx.Err() == nil {
		activated := false
		err = publish(func(c context.Context) error {
			if activated || !g.stopped() {
				return ErrInUse
			}
			if c.Err() != nil || !g.verify(c, false) {
				return ErrSetup
			}
			start, done := context.WithTimeout(c, 30*time.Second)
			defer done()
			if e := g.start(start); e != nil {
				// A timeout does not prove that the new process exited.
				if !g.stopped() {
					return errors.Join(ErrInUse, e)
				}
				return errors.Join(ErrSetup, e)
			}
			activated = true
			return nil
		})
		if activated {
			return err
		}
		if err == nil {
			err = ErrSetup
		}
	}
	if errors.Is(err, ErrInUse) || !g.stopped() {
		return errors.Join(err, ErrInUse)
	}
	restore, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer done()
	// The caller first reverses the directory exchange. Verify only the
	// exact old release here. Never retry a failed candidate as the old one.
	if !g.verify(restore, true) || !g.stopped() {
		return errors.Join(err, ErrSetup)
	}
	return errors.Join(err, ctx.Err(), g.start(restore))
}
