//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Model the final failed tick in the TCP run. First deliver a normal batch,
// then fail three connections per writer before HTTP, then allow the very
// next dial. Keep the original process, session, timers and queue throughout.
// This cannot establish the cause or duration of an actual OS outage.
func TestRetryThreeTimeoutsWithoutRestart(t *testing.T) {
	runThreeTimeouts(t, true)
}

// All non-injected connections here must actually cross the test's own
// TCP loopback. Any additional socket error remains a failed observation.
func TestRetryThreeTimeoutsLoopback(t *testing.T) {
	runThreeTimeouts(t, false)
}

func runThreeTimeouts(t *testing.T, inMemory bool) {
	ctx, stop := context.WithTimeout(t.Context(), 85*time.Second)
	defer stop()
	db, cfg, h := newReceiver(t, ctx, writers)
	var all [writers]*mixWriter
	var injected [writers]atomic.Int64
	for i := range all {
		mode := protocol.AgentModeFull
		if i%2 == 1 {
			mode = protocol.AgentModeEmbedded
		}
		w := &mixWriter{events: new(shortEvents)}
		if inMemory {
			l := newMixPipe()
			w.p = newParticipantOn(t, cfg, w.audit(h), mode, i, false, l)
			w.a = newInstrument(t, w.p.in)
			w.a.pipeConnect = l.connect
		} else {
			w.p = newParticipant(t, cfg, w.audit(h), mode, i, false)
			w.a = newInstrument(t, w.p.in)
		}
		w.queue = openQueueReader(t, w.p, w.p.scratch)
		t.Cleanup(func() {
			if err := w.queue.Close(); err != nil {
				t.Error("queue reader close")
			}
		})
		w.trackDials(time.Now(), false)
		w.events.attach(w.a)
		w.a.beforeConnect = func(ctx context.Context) error {
			if w.committed.Load() == 1 && injected[i].Load() < 3 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
					injected[i].Add(1)
					return nativeTimeout
				}
			}
			return nil
		}
		all[i] = w
	}
	live, cancel := context.WithCancel(ctx)
	var group sync.WaitGroup
	origin := time.Now()
	stopAndWait := sync.OnceFunc(func() { cancel(); group.Wait() })
	defer func() {
		stopAndWait()
		if t.Failed() {
			for i, w := range all {
				w.logConnections(t)
				t.Logf("writer=%d injected=%d", i, injected[i].Load())
				w.events.report(t, i, origin)
			}
		}
	}()
	for i, w := range all {
		group.Go(func() {
			if err := w.a.run(live, w.p.in, w.p.scratch); !errors.Is(err, context.Canceled) {
				t.Errorf("writer=%d unexpected stop", i)
			}
		})
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var observed [writers]bool
	for {
		select {
		case <-ctx.Done():
			t.Fatal("missing recovery or fresh sample")
		case <-tick.C:
		}
		ready := true
		for i, w := range all {
			n := w.committed.Load()
			if !observed[i] && n == 1 && injected[i].Load() == 3 {
				b := readBacklog(t, ctx, w.queue)
				if w.a.reads.Load() != 2 || w.p.uploads.Load() != 1 ||
					b.count != 1 || b.encoded <= 0 || b.oldest <= 0 || b.oldest != b.newest {
					t.Fatal("failed batch not preserved", i)
				}
				observed[i] = true
			}
			if n != 3 || readBacklog(t, ctx, w.queue).count != 0 {
				ready = false
			}
		}
		if ready {
			break
		}
	}
	stopAndWait()
	end := time.Now().UTC()
	for i, w := range all {
		sent, pending := w.check(t, ctx, 3)
		challenges := int64(0)
		if w.p.in.Mode == protocol.AgentModeEmbedded {
			challenges = 3
		}
		s := w.snapshot()
		if !observed[i] || injected[i].Load() != 3 || sent != 3 || pending != 0 || w.a.blocked.Load() != 0 ||
			s.Connects != 6+challenges || s.SystemTimeout != 3 || s.Rejected != 3 || s.Deadline != 0 ||
			w.p.registrations.Load() != 3 || w.p.challenges.Load() != challenges {
			t.Errorf("unexpected traffic after recovery writer=%d injected=%d", i, injected[i].Load())
			continue
		}
		checkBurstOrder(t, w)
		checkReplay(t, ctx, db, w.p, sent, end)
	}
	if !t.Failed() {
		t.Logf("synthetic pipe=%t writers=%d injected_timeouts=%d recovered=%d fresh=%d committed=%d pending=0 directions=%d intervals_each=2",
			inMemory, writers, 3*writers, writers, writers, 3*writers, writers*active)
	}
}

func checkBurstOrder(t *testing.T, w *mixWriter) {
	t.Helper()
	e := w.events
	e.mu.Lock()
	rows := append([]shortEvent(nil), e.entries[:min(e.total, len(e.entries))]...)
	e.mu.Unlock()
	batch := []string{"dial", "ok", "register", "upload", "server_ack"}
	if w.p.in.Mode == protocol.AgentModeEmbedded {
		batch = append([]string{"dial", "ok", "challenge"}, batch...)
	}
	want := append([]string{}, batch...)
	for range 3 {
		want = append(want, "dial", "os_timeout")
	}
	want = append(want, batch...)
	want = append(want, batch...)
	if len(rows) != len(want) {
		t.Fatal("unexpected event count", w.p.in.Index)
	}
	for i, kind := range want {
		if rows[i].kind != kind {
			t.Fatal("unexpected event order", w.p.in.Index, i)
		}
	}
	failed := rows[len(batch):]
	var waits [3]int64
	for i := range waits {
		retry := failed[2*i+2].at.Sub(failed[2*i+1].at)
		if retry < time.Second<<i || failed[2*i+1].spent < time.Second {
			t.Fatal("timeout or backoff ended early", w.p.in.Index, i)
		}
		waits[i] = retry.Milliseconds()
	}
	t.Logf("writer=%d wait_ms=%v ack_after_first_dial_ms=%d", w.p.in.Index, waits,
		failed[6+len(batch)-1].at.Sub(failed[0].at).Milliseconds())
}
