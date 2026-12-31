package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type bbServiceLab struct {
	*lab
	instance                        string
	broken, writerBroken            bool
	coreStarts, writerStarts, stops int
	collecting, requested           bool
}

func (l *bbServiceLab) findCore(context.Context, transaction) (string, error) { return l.instance, nil }
func (l *bbServiceLab) restartCore(context.Context, transaction) (string, error) {
	l.coreStarts++
	if l.broken {
		return "", errBBStart
	}
	l.instance = strings.Repeat("c", 32)
	return l.instance, nil
}
func (l *bbServiceLab) stopWriter(context.Context, transaction) error {
	l.stops++
	l.collecting = false
	if l.writerBroken {
		return errBBWriter
	}
	return nil
}
func (l *bbServiceLab) runWriter(_ context.Context, _ transaction, valid bool, _ time.Time) error {
	if l.requested && valid && !l.collecting {
		l.writerStarts++
		if l.writerBroken {
			return errBBWriter
		}
		l.collecting = true
	}
	return nil
}

func TestBusyBoxWatchRestartsCoreAndWriterIndependently(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		m := &bbServiceLab{lab: newLab(), requested: enabled}
		m.must(t, "begin", "verify", "confirm")
		current := m.disk
		now := time.Unix(500, 0)
		var state bbWatchState
		step := func(after time.Duration) error {
			return state.tick(t.Context(), m, &current, now.Add(after))
		}
		m.pending = true
		if !errors.Is(step(0), errPending) || m.collecting || m.coreStarts != 1 || current.Invocation != m.instance {
			t.Fatal("collected before boot proof")
		}
		if !errors.Is(step(3*time.Second), errPending) || m.collecting || m.coreStarts != 1 {
			t.Fatal("boot reported ready between probes")
		}
		m.pending = false
		if step(16*time.Second) != nil || m.collecting != enabled {
			t.Fatal("autostart preference not respected")
		}
		if enabled {
			m.collecting = false
			m.writerBroken = true
			if !errors.Is(step(19*time.Second), errBBWriter) || current.Phase != committed || m.coreStarts != 1 {
				t.Fatal("monitor failure affected VPN")
			}
			m.writerBroken = false
			if step(22*time.Second) != nil || !m.collecting || m.writerStarts != 3 {
				t.Fatal("writer did not recover")
			}
		}
		m.instance = ""
		m.writerBroken = true
		if !errors.Is(step(32*time.Second), errBBWriter) || m.coreStarts != 2 || m.collecting || current.Phase != committed {
			t.Fatal("collector blocked confirmed VPN restart")
		}
		m.writerBroken = false
		if step(36*time.Second) != nil || m.collecting != enabled {
			t.Fatal("writer survived wrong generation")
		}
		m.live.Network = hash([]byte("foreign network"))
		if !errors.Is(step(time.Minute), errIdentity) || m.collecting || current.Phase != committed {
			t.Fatal("no fence for identity drift")
		}
		if !errors.Is(step(63*time.Second), errIdentity) || m.collecting {
			t.Fatal("unverified identity reported ready between probes")
		}
	}
}

func TestBusyBoxCrashLoopRevertsOnlyVerifiedOriginal(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		m := &bbServiceLab{lab: newLab(), requested: true, broken: true}
		m.must(t, "begin", "verify", "confirm")
		if blocked {
			m.fail = "precheck revert"
		}
		current := m.disk
		var state bbWatchState
		for _, sec := range []int64{0, 5, 15} {
			if e := state.tick(t.Context(), m, &current, time.Unix(sec, 0)); !errors.Is(e, errBBStart) || current.Phase != committed {
				t.Fatal("incorrect boot budget")
			}
			if e := state.tick(t.Context(), m, &current, time.Unix(sec+2, 0)); !errors.Is(e, errBBStart) || current.Phase != committed {
				t.Fatal("missing core reported ready during restart backoff")
			}
		}
		err := state.tick(t.Context(), m, &current, time.Unix(35, 0))
		if m.coreStarts != 3 || m.collecting {
			t.Fatal("unbounded crash loop")
		}
		if blocked {
			if !errors.Is(err, errInjected) || current.Phase != committed {
				t.Fatal("modified stock accepted")
			}
		} else if !errors.Is(err, errBBStart) || current.Phase != restored || m.disk.Phase != restored {
			t.Fatal("no durable fallback")
		}
	}
}
