package androidfull

import (
	"context"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
)

// Receipt retries for already-approved batches remain owned by lite. This
// covers the earlier gap: reconnecting to the SAME private enrollment owner.
// A retry never reselects a receiver or rotates/creates another credential.
type waitEnrollment func(context.Context, time.Duration, bool) error
type checkEnrollment func(context.Context) (string, error)

func reconnectEnrollment(lifetime, pending context.Context, wasActive bool, r *Report, emit func(string), wait waitEnrollment, check checkEnrollment) error {
	if !wasActive {
		return retryEnrollment(pending, r, emit, wait, check)
	}
	return retryEnrollment(lifetime, r, emit, wait, func(ctx context.Context) (string, error) {
		state, err := check(ctx)
		if err == nil && state != "active" {
			// The receiver no longer recognizes an active approval. Never
			// poll a replacement application indefinitely on a past grant.
			return "", enroll.ErrJoin
		}
		return state, err
	})
}

func (m *monitor) wakeAfterLink() {
	if m == nil || m.resume == nil {
		return
	}
	select {
	case m.resume <- struct{}{}:
	default:
	}
}

func (m *monitor) wait(ctx context.Context, delay time.Duration, linkMayWake bool) error {
	var resume <-chan struct{}
	if linkMayWake {
		resume = m.resume
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-resume:
		return nil
	case <-timer.C:
		return nil
	}
}

func retryEnrollment(ctx context.Context, r *Report, emit func(string), wait waitEnrollment, check checkEnrollment) error {
	const base = 5 * time.Second
	delay := base
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := check(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.RetryAt = 0
		if err == nil {
			if state == "active" {
				return nil
			}
			if state != "pending" {
				return enroll.ErrJoin
			}
			delay = base
			emit("pending")
			if err := wait(ctx, 15*time.Second, false); err != nil {
				return err
			}
			continue
		}
		var temporary *enroll.Temporary
		if !errors.As(err, &temporary) {
			return err
		}
		// Do not let a link change shorten a server-imposed wait.
		after := max(delay, temporary.After)
		r.RetryAt = time.Now().Add(after).UnixMilli()
		emit("reconnecting")
		e := wait(ctx, after, temporary.After == 0)
		r.RetryAt = 0
		if e != nil {
			return e
		}
		delay = min(2*delay, 2*time.Minute)
	}
}
