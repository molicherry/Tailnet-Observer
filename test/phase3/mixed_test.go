//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Both workloads use the ordinary 30 second production ticker. Only
// the number and spacing of checkpoints differ. Never adjust the system
// clock, existing services or the network outside these synthetic writers.
func TestMixedPipeline(t *testing.T) {
	runMixed(t, interval, [5]int{1, 2, 4, 5, 7}, false)
}

func TestTwelveHourMixed(t *testing.T) {
	runMixed(t, 15*time.Minute, [5]int{8, 16, 32, 36, 48}, false)
}

type mixWriter struct {
	p         *participant
	a         *instrument
	queue     *sql.DB
	committed atomic.Uint64
	invalid   atomic.Int64

	connectionCounters
	recent *dialWindow
	events *shortEvents

	// The following fields belong to the checkpoint loop alone.
	stoppedAt   int64
	pausedBytes int64
	restoring   time.Time
	beforeDrain int64
	caughtUp    bool
}

func (w *mixWriter) logConnections(t *testing.T) {
	t.Helper()
	w.snapshot().log(t, w.p)
}

// Accumulate only sequence/counter information, without retaining the
// request, a response body, a credential, or a protocol identifier.
func (w *mixWriter) audit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if w.events != nil {
			w.events.request(r.URL.Path)
		}
		if r.URL.Path != "/api/v1/telemetry/batch" {
			next.ServeHTTP(out, r)
			return
		}
		response := &receiptWriter{ResponseWriter: out}
		next.ServeHTTP(response, r)
		var ack protocol.BatchAck
		if json.Unmarshal(response.body.Bytes(), &ack) != nil || ack.ConflictCount != 0 || ack.QuarantinedCount != 0 ||
			ack.AckedThroughSeq == 0 || ack.AckedThroughSeq != ack.IdempotencyKey.Sequence ||
			ack.ClockExchange == nil || ack.ClockExchange.T2.Before(ack.ClockExchange.T1) ||
			ack.ClockExchange.T3.Before(ack.ClockExchange.T2) ||
			!w.committed.CompareAndSwap(ack.AckedThroughSeq-1, ack.AckedThroughSeq) {
			w.invalid.Add(1)
		} else if w.events != nil {
			if ack.DuplicateCount != 0 {
				w.events.add("duplicate", 0)
			}
			w.events.add("server_ack", 0)
		}
	})
}

// Cut only this pair's private dialers, after both have already reported.
// At least six other writers must continue through both interruptions.
func interruptPair(t *testing.T, pair []*mixWriter, cuts bool, now time.Time) {
	t.Helper()
	for _, w := range pair {
		if cuts {
			w.stoppedAt = w.a.reads.Load()
			w.pausedBytes = w.a.tx.Load() + w.a.rx.Load()
			w.a.offline.Store(true)
		} else {
			w.beforeDrain = w.a.reads.Load()
			w.restoring = now
			w.a.offline.Store(false)
		}
	}
}

func (w *mixWriter) checkDrain(t *testing.T, ctx context.Context) {
	t.Helper()
	if w.restoring.IsZero() || w.caughtUp {
		return
	}
	n := w.a.reads.Load()
	if n > w.beforeDrain && w.committed.Load() == uint64(n) && readBacklog(t, ctx, w.queue).count == 0 {
		w.caughtUp = true
		t.Logf("writer=%d drained=%d recovered_after=%s including_live_sample=true", w.p.in.Index, w.beforeDrain-w.stoppedAt, time.Since(w.restoring).Round(time.Millisecond))
	}
}

func (w *mixWriter) check(t *testing.T, ctx context.Context, want int64) (int64, int64) {
	t.Helper()
	a, p := w.a, w.p
	b := readBacklog(t, ctx, w.queue)
	sent := int64(w.committed.Load())
	if a.reads.Load() != want || a.captures.Load() != 2*want || b.count+sent != want || p.uploads.Load() != sent || w.invalid.Load() != 0 {
		t.Errorf("writer=%d expected=%d sampled=%d core_reads=%d queued=%d uploads=%d committed=%d invalid=%d",
			p.in.Index, want, a.reads.Load(), a.captures.Load(), b.count, p.uploads.Load(), sent, w.invalid.Load())
	}
	if a.offline.Load() {
		if a.blocked.Load() == 0 || sent != w.stoppedAt || a.tx.Load()+a.rx.Load() != w.pausedBytes ||
			b.count != want-w.stoppedAt || b.encoded <= 0 || b.oldest <= 0 || b.newest < b.oldest {
			t.Errorf("writer=%d interruption isolation failed", p.in.Index)
		}
	} else if b.count != 0 || b.encoded != 0 {
		w.logConnections(t)
		w.logWindow(t, b)
		t.Errorf("writer=%d pending while online=%d", p.in.Index, b.count)
	}
	return sent, b.count
}

func runMixed(t *testing.T, step time.Duration, milestones [5]int, inMemory bool) {
	end := milestones[4]
	horizon := time.Duration(end) * step
	ctx, stop := context.WithTimeout(t.Context(), horizon+10*time.Minute)
	defer stop()
	db, cfg, h := newReceiver(t, ctx, writers)
	var all []*mixWriter
	for i := 0; i < writers; i++ {
		mode := protocol.AgentModeFull
		if i%2 == 1 {
			mode = protocol.AgentModeEmbedded
		}
		w := new(mixWriter)
		if *traceShortEvents && step == interval {
			w.events = new(shortEvents)
		}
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
		defer func() {
			if err := w.queue.Close(); err != nil {
				t.Error("queue reader close")
			}
		}()
		all = append(all, w)
	}
	live, cancel := context.WithCancel(ctx)
	var group sync.WaitGroup
	exited := make(chan int, writers)
	defer func() { cancel(); group.Wait() }()
	baseline := measure(t)
	if all[0].events != nil {
		t.Logf("mixed_origin_us=%d", baseline.at.UnixMicro())
	}
	for i, w := range all {
		w.trackDials(baseline.at, *traceShortDials && step == interval)
		if w.events != nil {
			w.events.attach(w.a)
		}
		group.Go(func() {
			err := w.a.run(live, w.p.in, w.p.scratch)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("writer=%d did not cancel cleanly", i)
			}
			exited <- i
		})
	}
	// The first sample is immediate. Always inspect between regular
	// ticks, with the same ten seconds to commit in both workload sizes.
	check := time.NewTicker(time.Second)
	defer check.Stop()
	var peak uint64
	var want int64
	for index := 0; index <= end; index++ {
		elapsed := time.Duration(index) * step
		gate := time.NewTimer(time.Until(baseline.at.Add(elapsed + 10*time.Second)))
	waiting:
		for {
			select {
			case <-ctx.Done():
				gate.Stop()
				t.Fatal("mixed workload timeout")
			case id := <-exited:
				gate.Stop()
				t.Fatalf("writer=%d stopped before final check", id)
			case <-check.C:
				for _, w := range all {
					w.checkDrain(t, ctx)
				}
			case <-gate.C:
				break waiting
			}
		}
		want = int64(elapsed/interval) + 1
		var commits, queued, bytes int64
		for _, w := range all {
			sent, pending := w.check(t, ctx, want)
			commits += sent
			queued += pending
			bytes += w.a.tx.Load() + w.a.rx.Load()
		}
		now := measure(t)
		peak = max(peak, now.rss)
		t.Logf("elapsed=%s sampled_each=%d committed=%d pending=%d http_B=%d combined_rss_B=%d combined_cpu_pct=%.3f",
			now.at.Sub(baseline.at).Round(time.Second), want, commits, queued, bytes, now.rss, percent(baseline, now))
		switch index {
		case milestones[0], milestones[1]:
			interruptPair(t, all[0:2], index == milestones[0], now.at)
		case milestones[2], milestones[3]:
			interruptPair(t, all[2:4], index == milestones[2], now.at)
		}
	}
	cancel()
	group.Wait()
	if time.Since(baseline.at) < horizon {
		t.Fatal("short measurement")
	}
	// Preserve the final counters for every stopped writer, even if a
	// subsequent receiver query or the first history assertion is fatal.
	for i, w := range all {
		w.logConnections(t)
		if w.events != nil {
			w.events.report(t, i, baseline.at)
		}
		t.Logf("writer=%d mode=%s committed=%d blocked=%d http_B=%d", i, w.p.in.Mode, w.committed.Load(), w.a.blocked.Load(), w.a.tx.Load()+w.a.rx.Load())
	}
	rows, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
	if err != nil || len(rows) != len(all) {
		t.Fatal("mixed receiver node count")
	}
	at := time.Now().UTC()
	for i, w := range all {
		p := w.p
		if i < 4 && !w.caughtUp || i >= 4 && w.a.blocked.Load() != 0 {
			t.Error("unexpected route state", i)
		}
		if p.registrations.Load() == 0 || (p.challenges.Load() > 0) != (p.in.Mode == protocol.AgentModeEmbedded) {
			t.Error("unexpected mode handshake", i)
		}
		var matched int
		for _, r := range rows {
			if r.AgentID == p.in.Agent && r.NodeID == node(i) && r.Snapshot != nil && r.Snapshot.AgentMode == p.in.Mode &&
				r.Snapshot.LatestDiagnostic != nil && !r.Snapshot.LatestDiagnostic.CapturedAt.Before(baseline.at.Add(horizon-interval/2)) {
				matched++
			}
		}
		if matched != 1 {
			t.Error("stale or mismatched final sample", i)
		}
		w.check(t, ctx, want)
	}
	for _, w := range all {
		checkReplay(t, ctx, db, w.p, want, at)
	}
	if !t.Failed() {
		t.Logf("mixed verified writers=%d directions=%d committed=%d intervals=%d pending=0 peak_combined_checkpoint_rss_B=%d", writers, writers*active, want*writers, (want-1)*writers*active, peak)
	}
}
