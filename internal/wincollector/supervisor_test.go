package wincollector

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSupervisorBackoffRejectionAndDelivery(t *testing.T) {
	for _, terminal := range []error{ErrRejected, ErrSetup, errors.New("opaque agent detail")} {
		var waits []int
		var last Health
		attempts := 0
		var running atomic.Int32
		s := Supervisor{Run: func(ctx context.Context, send func(string)) error {
			if running.Add(1) != 1 {
				t.Error("overlapping writer")
			}
			defer running.Add(-1)
			attempts++
			if attempts == 11 {
				return terminal
			}
			if attempts == 10 {
				send(Sending)
			} else {
				send(Waiting)
			}
			send("raw actor data")
			return ErrTransient
		}, Publish: func(h Health) error {
			if !h.Valid() {
				t.Errorf("unverified output %+v", h)
			}
			last = h
			return nil
		}, wait: func(ctx context.Context, d time.Duration) error {
			waits = append(waits, int(d/time.Second))
			return ctx.Err()
		}}
		err := s.Serve(t.Context())
		if !slices.Equal(waits, []int{2, 4, 8, 16, 32, 64, 120, 120, 120, 2}) || attempts != 11 || last.LastAck == 0 || !last.blocked() {
			t.Fatalf("%v %+v %v", waits, last, err)
		}
		if terminal == ErrRejected {
			if !errors.Is(err, ErrRejected) || last.State != Rejected {
				t.Fatal("rejection lost")
			}
		} else if !errors.Is(err, ErrSetup) || last.State != Invalid {
			t.Fatal("unhandled worker error escaped")
		}
	}
}

func TestSupervisorServerHoldAndBackoff(t *testing.T) {
	for _, tc := range []struct {
		after  time.Duration
		want   time.Duration
		public int
	}{
		{time.Millisecond, 2 * time.Second, 2},
		{2500 * time.Millisecond, 2500 * time.Millisecond, 3},
		{120 * time.Second, 120 * time.Second, 120},
		{121 * time.Second, 121 * time.Second, 0},
		{24 * time.Hour, 24 * time.Hour, 0},
	} {
		err := RetryAfter(tc.after)
		d, seconds := retryDelay(2, err)
		if !errors.Is(err, ErrTransient) || err.Error() != ErrTransient.Error() || d != tc.want || seconds != tc.public {
			t.Fatal("service shortened, leaked or misrepresented a hold")
		}
	}
	if RetryAfter(-1) != ErrSetup || RetryAfter(24*time.Hour+time.Nanosecond) != ErrSetup {
		t.Fatal("invalid server hold accepted")
	}
	var waits []time.Duration
	attempts := 0
	s := Supervisor{
		Publish: func(Health) error { return nil },
		Run: func(ctx context.Context, notify func(string)) error {
			attempts++
			switch attempts {
			case 1:
				return RetryAfter(time.Minute)
			case 2:
				return RetryAfter(time.Second)
			case 3:
				notify(Sending)
				return RetryAfter(time.Second)
			default:
				return errors.Join(ErrSetup, RetryAfter(time.Minute))
			}
		},
		wait: func(ctx context.Context, d time.Duration) error {
			waits = append(waits, d)
			if len(waits) > 3 {
				return ErrSetup
			}
			return ctx.Err()
		},
	}
	if err := s.Serve(t.Context()); !errors.Is(err, ErrSetup) || attempts != 4 || !slices.Equal(waits, []time.Duration{time.Minute, 4 * time.Second, 2 * time.Second}) {
		t.Fatal("a server hold incorrectly reset, capped or replaced normal recovery")
	}
}

func TestSupervisorCancellationDuringServerHold(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var attempts atomic.Int32
	var last Health
	s := Supervisor{Run: func(context.Context, func(string)) error {
		attempts.Add(1)
		return RetryAfter(24 * time.Hour)
	}, Publish: func(h Health) error {
		last = h
		if h.State == Retrying {
			if h.RetrySeconds != 0 {
				t.Error("long wait was truncated in public state")
			}
			cancel()
		}
		return nil
	}}
	if err := s.Serve(ctx); !errors.Is(err, context.Canceled) || attempts.Load() != 1 || last.State != Stopped {
		t.Fatal("stop must cancel a long server hold without a second worker")
	}
}

func TestSupervisorCallbacksSerializedAndCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var last Health
	var exited atomic.Bool
	var running atomic.Int32
	s := Supervisor{pulse: time.Millisecond, Run: func(c context.Context, send func(string)) error {
		defer exited.Store(true)
		var g sync.WaitGroup
		for i := 0; i < 20; i++ {
			g.Go(func() {
				for n := 0; n < 200; n++ {
					send(Pending)
					send(Approved)
					send(Sending)
				}
			})
		}
		g.Wait()
		send(Buffering)
		<-c.Done()
		return c.Err()
	}, Publish: func(h Health) error {
		if running.Add(1) != 1 {
			t.Error("overlapping state writes")
		}
		defer running.Add(-1)
		if !h.Valid() {
			t.Error("bad pulse")
		}
		last = h
		if h.State == Buffering && h.LastAck > 0 {
			cancel()
		}
		return nil
	}}
	err := s.Serve(ctx)
	if !errors.Is(err, context.Canceled) || !exited.Load() || last.State != Stopped || last.LastAck == 0 {
		t.Fatalf("stop %+v %v", last, err)
	}
}

func TestNoSamplingAfterFailedHealthOrCancelledStartup(t *testing.T) {
	for _, first := range []bool{true, false} {
		var runs atomic.Int32
		var writes int
		s := Supervisor{Run: func(ctx context.Context, send func(string)) error {
			runs.Add(1)
			send(Pending)
			<-ctx.Done()
			return ctx.Err()
		}, Publish: func(h Health) error {
			writes++
			if first || writes > 1 {
				return errors.New("write blocked")
			}
			return nil
		}}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		err := s.Serve(ctx)
		cancel()
		if !errors.Is(err, ErrSetup) || first && runs.Load() != 0 || !first && runs.Load() != 1 {
			t.Fatalf("%v %d", err, runs.Load())
		}
		if !errors.Is(s.Serve(ctx), context.Canceled) {
			t.Error("cancelled run started")
		}
	}
}

func TestStartupChecksStayVisibleDuringBackoff(t *testing.T) {
	for _, stage := range []string{CheckingCore, CheckingFeed, CheckingReceiver} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			seen := make(chan Health, 1)
			var attempts int
			s := Supervisor{
				Run: func(c context.Context, send func(string)) error {
					attempts++
					if attempts > 1 {
						return ErrRejected
					}
					send(stage)
					send("untrusted detail")
					return ErrTransient
				},
				Publish: func(h Health) error {
					if !h.Valid() || h.LastAck != 0 || h.State == Pending || h.State == Approved || h.State == Sending {
						t.Errorf("incorrect stage before enrollment: %+v", h)
					}
					if h.RetrySeconds > 0 {
						select {
						case seen <- h:
						default:
						}
					}
					return nil
				},
				wait: func(c context.Context, delay time.Duration) error {
					select {
					case h := <-seen:
						if h.State != stage || h.RetrySeconds != 2 || delay != 2*time.Second {
							t.Errorf("stage lost during retry: %+v", h)
						}
						return nil
					case <-c.Done():
						return c.Err()
					}
				},
			}
			if err := s.Serve(ctx); !errors.Is(err, ErrRejected) || attempts != 2 {
				t.Fatalf("expected one retry and a final rejection, got %d attempts and %v", attempts, err)
			}
		})
	}
}

func TestSupervisorStartupWithoutNetworkAndLateApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var sequence []string
	var polls int
	step := make(chan struct{}, 1)
	s := Supervisor{pulse: time.Millisecond,
		Run: func(c context.Context, send func(string)) error {
			polls++
			var states []string
			if polls == 1 {
				states = []string{Waiting}
			} else {
				states = []string{Pending, Approved, Sending, Buffering, Sending}
			}
			for _, state := range states {
				send(state)
				select {
				case <-c.Done():
					return c.Err()
				case <-step:
				}
			}
			if polls == 1 {
				return ErrTransient
			}
			return ErrRejected
		},
		Publish: func(h Health) error {
			if !slices.Contains([]string{Waiting, Pending, Approved, Sending, Buffering}, h.State) {
				return nil
			}
			if len(sequence) > 0 && sequence[len(sequence)-1] == h.State {
				return nil
			}
			if len(sequence) < 3 && h.LastAck != 0 {
				t.Error("receipt before first successful delivery")
			}
			sequence = append(sequence, h.State)
			select {
			case step <- struct{}{}:
			default:
			}
			return nil
		},
		wait: func(c context.Context, d time.Duration) error { return c.Err() },
	}
	if err := s.Serve(ctx); !errors.Is(err, ErrRejected) || polls != 2 || !slices.Equal(sequence, []string{Waiting, Pending, Approved, Sending, Buffering, Sending}) {
		t.Fatalf("incorrect startup %v %v", sequence, err)
	}
}

func TestOnlyClosedHealthVocabulary(t *testing.T) {
	for _, h := range []Health{
		{State: "arbitrary", Updated: 1}, {State: Sending, Updated: 10}, {State: Waiting, Updated: 1, RetrySeconds: 121},
		{State: Pending, Updated: 1, RetrySeconds: 4}, {State: Stopped, Updated: 1, LastAck: 2}, {State: Stopped, Updated: 1, LastAck: -1}, {State: Starting},
	} {
		if h.Valid() {
			t.Fatalf("invalid field accepted %+v", h)
		}
	}
}
