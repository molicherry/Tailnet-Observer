//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const retryChild = "OBSERVER_TEST_P3_RETRY_CHILD"

// The restart test below stops with three queued batches. This control keeps
// the *same* sampler, delivery loop and session alive through the sixth error.
// Only the test transport is interrupted. No sleeps replace production backoff.
func TestRetryQueueInPlace(t *testing.T) {
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			checkInPlace(t, mode)
		})
	}
}

func checkInPlace(t *testing.T, mode protocol.AgentMode) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	db, cfg, handler := newReceiver(t, ctx, 1)
	w := &mixWriter{events: new(shortEvents)}
	listener := newMixPipe()
	p := newParticipantOn(t, cfg, w.audit(handler), mode, 0, false, listener)
	a := newInstrument(t, p.in)
	w.a, w.p = a, p
	queue := openQueueReader(t, p, p.scratch)
	defer func() {
		if err := queue.Close(); err != nil {
			t.Error("queue reader close")
		}
	}()
	w.queue = queue
	a.offline.Store(true)
	w.trackDials(time.Now(), false)
	w.events.attach(a)
	record := a.onAttempt
	a.onAttempt = func(blocked bool) {
		record(blocked)
		// The current attempt already took its gate snapshot.
		if blocked && a.blocked.Load() == 3 {
			a.offline.Store(false)
		}
	}
	var firstLive atomic.Int64
	a.pipeConnect = func(ctx context.Context) (net.Conn, error) {
		if w.snapshot().SystemTimeout < 2 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
				return nil, nativeTimeout
			}
		}
		firstLive.CompareAndSwap(0, a.reads.Load())
		return listener.connect(ctx)
	}
	var queued int64
	runQueueWriterUntil(t, ctx, a, p, p.scratch, func() bool {
		n := a.reads.Load()
		if n >= 3 && w.committed.Load() == 0 {
			queued = max(queued, readBacklog(t, ctx, queue).count)
		}
		return firstLive.Load() >= 3 && n > firstLive.Load() && w.committed.Load() == uint64(n) && readBacklog(t, ctx, queue).count == 0
	})
	count, pending := w.check(t, ctx, a.reads.Load())
	challenges := int64(0)
	if mode == protocol.AgentModeEmbedded {
		challenges = count
	}
	stats := w.snapshot()
	if queued < 3 || pending != 0 || a.blocked.Load() != 4 || stats.Connects != 2+count+challenges ||
		stats.SystemTimeout != 2 || stats.Rejected != 2 || stats.Deadline != 0 || p.registrations.Load() != count || p.challenges.Load() != challenges {
		t.Fatal("unexpected recovery traffic")
	}
	// Check the order and minimum intervals against actual transport events.
	// The elapsed times include scheduling and verification, not just timers.
	e := w.events
	e.mu.Lock()
	first := [9]shortEvent(e.entries[:9])
	e.mu.Unlock()
	for i, want := range []string{"blocked", "blocked", "blocked", "blocked", "dial", "os_timeout", "dial", "os_timeout", "dial"} {
		if first[i].kind != want {
			t.Fatal("unexpected delivery sequence", i)
		}
	}
	for i, j := range []int{0, 1, 2, 3, 5, 7} {
		delay := first[j+1].at.Sub(first[j].at)
		if delay < time.Second<<i {
			t.Fatal("early retry", i)
		}
		t.Logf("retry=%d observed_wait_ms=%d", i+1, delay.Milliseconds())
	}
	checkReplay(t, ctx, db, p, count, time.Now().UTC())
	t.Logf("synthetic blocked=4 timeouts=2 observed_queued=%d sampled_before_retry=%d committed=%d directions=%d intervals_each=%d remaining=0", queued, firstLive.Load(), count, active, count-1)
}

// A distinct test from the online-backlog gate. Exercise a normal writer
// shutdown with three pending samples, then reopen its on-disk queue in
// another process. No sockets, VPN, real identities or clock changes.
func TestRetryQueueAfterProcessExit(t *testing.T) {
	if os.Getenv(retryChild) == "1" {
		writePending(t)
		return
	}
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			checkRestart(t, mode)
		})
	}
}

func runQueueWriterUntil(t *testing.T, ctx context.Context, a *instrument, p *participant, dir string, ready func() bool) {
	t.Helper()
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	var result error
	go func() {
		defer close(stopped)
		result = a.run(live, p.in, dir)
	}()
	defer func() {
		cancel()
		<-stopped
		if !errors.Is(result, context.Canceled) {
			t.Error("writer did not stop cleanly")
		}
	}()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("restart phase timed out")
		case <-stopped:
			t.Fatal("unexpected writer exit")
		case <-poll.C:
			if ready() {
				return
			}
		}
	}
}

// Keep the production backoff. Four gated attempts followed by two timed
// failures give the 30-second sampler time to persist three real ticks.
// Cancel only after the read-only queue connection sees the third commit.
func writePending(t *testing.T) {
	var p participant
	in := &p.in
	root, err := os.Getwd()
	if err != nil || root != os.TempDir() || json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(in) != nil ||
		in.Index != 0 || in.Addr != "lab-pipe" || in.Namespace.LocalNodeID != node(0) ||
		(in.Mode != protocol.AgentModeFull && in.Mode != protocol.AgentModeEmbedded) {
		t.Fatal("invalid child setup")
	}
	dir := filepath.Join(root, "queued")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal("missing fresh test directory")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	a := newInstrument(t, *in)
	a.offline.Store(true)
	var attempts connectionCounters
	a.onConnect = attempts.connected
	a.pipeConnect = func(ctx context.Context) (net.Conn, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
			return nil, nativeTimeout
		}
	}
	queue := openQueueReader(t, &p, dir)
	defer func() {
		if err := queue.Close(); err != nil {
			t.Error("queue reader close")
		}
	}()
	runQueueWriterUntil(t, ctx, a, &p, dir, func() bool {
		if a.offline.Load() && a.blocked.Load() == 4 {
			a.offline.Store(false)
		}
		return a.reads.Load() == 3 && attempts.snapshot().SystemTimeout == 2 && readBacklog(t, ctx, queue).count == 3
	})
	stats := attempts.snapshot()
	if a.captures.Load() != 6 || a.blocked.Load() != 4 || stats.Connects != 2 || stats.SystemTimeout != 2 ||
		stats.Deadline != 0 || a.rx.Load() != 0 || a.tx.Load() != 0 || readBacklog(t, ctx, queue).count != 3 {
		t.Fatal("unexpected backlog or transport outcome")
	}
	t.Log("synthetic blocked=4 timeouts=2 sampled=3 pending=3")
}

func checkRestart(t *testing.T, mode protocol.AgentMode) {
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	db, cfg, handler := newReceiver(t, ctx, 1)
	var received atomic.Int64
	seen := make(chan receipt, 4)
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/telemetry/batch" {
			handler.ServeHTTP(w, r)
			return
		}
		response := &receiptWriter{ResponseWriter: w}
		handler.ServeHTTP(response, r)
		var rec receipt
		now, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
		if err != nil || len(now) != 1 || now[0].Snapshot == nil || now[0].Snapshot.LatestDiagnostic == nil ||
			now[0].Snapshot.AgentMode != mode || json.Unmarshal(response.body.Bytes(), &rec.ack) != nil {
			t.Error("missing private receipt")
			return
		}
		rec.observed = now[0].Snapshot.LatestDiagnostic.CapturedAt
		if received.Add(1) <= 4 {
			seen <- rec
		}
	})
	listener := newMixPipe()
	p := newParticipantOn(t, cfg, capture, mode, 0, false, listener)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("test executable unavailable")
	}
	setupBytes, err := json.Marshal(p.in)
	if err != nil {
		t.Fatal("encode synthetic setup")
	}
	defer clear(setupBytes)
	child := exec.CommandContext(ctx, exe, "-test.run=^TestRetryQueueAfterProcessExit$", "-test.timeout=90s", "-test.v")
	child.WaitDelay = 2 * time.Second
	child.Dir = p.scratch
	child.Env = append(os.Environ(), retryChild+"=1", "TEMP="+p.scratch, "TMP="+p.scratch, "TMPDIR="+p.scratch)
	child.Stdin = bytes.NewReader(setupBytes)
	out, err := child.Output()
	if err != nil || !bytes.Contains(out, []byte("synthetic blocked=4 timeouts=2 sampled=3 pending=3")) {
		t.Fatal("isolated writer did not verify its backlog")
	}
	dir := filepath.Join(p.scratch, "queued")
	queue := openQueueReader(t, p, dir)
	defer func() {
		if err := queue.Close(); err != nil {
			t.Error("queue reader close")
		}
	}()
	var before [3]int64
	if readBacklog(t, ctx, queue).count != 3 {
		t.Fatal("writer exit changed the queue")
	}
	for i := range before {
		if err := queue.QueryRowContext(ctx, "SELECT captured FROM pending ORDER BY id LIMIT 1 OFFSET ?", i).Scan(&before[i]); err != nil ||
			before[i] <= 0 || (i > 0 && before[i] <= before[i-1]) {
			t.Fatal("missing or unordered persisted capture")
		}
	}
	a := newInstrument(t, p.in)
	a.pipeConnect = listener.connect
	start := time.Now()
	runQueueWriterUntil(t, ctx, a, p, dir, func() bool {
		return received.Load() >= 4 && readBacklog(t, ctx, queue).count == 0
	})
	challenges := int64(0)
	if mode == protocol.AgentModeEmbedded {
		challenges = 4
	}
	if received.Load() != 4 || len(seen) != 4 || p.uploads.Load() != 4 || p.registrations.Load() != 4 ||
		p.challenges.Load() != challenges || a.reads.Load() != 1 || a.captures.Load() != 2 ||
		readBacklog(t, ctx, queue).count != 0 {
		t.Fatal("unexpected restart traffic")
	}
	var session string
	for i := range 4 {
		rec := <-seen
		ack, key := rec.ack, rec.ack.IdempotencyKey
		if key.AgentID != p.in.Agent || key.SessionID == "" || ack.AckedThroughSeq != key.Sequence ||
			ack.DuplicateCount != 0 || ack.ConflictCount != 0 || ack.QuarantinedCount != 0 || ack.ClockExchange == nil ||
			ack.ClockExchange.T1.Before(start) || ack.ClockExchange.T2.Before(ack.ClockExchange.T1) || ack.ClockExchange.T3.Before(ack.ClockExchange.T2) {
			t.Fatal("invalid acknowledgement after restart", i)
		}
		if i == 0 {
			session = key.SessionID
		}
		if i < 3 {
			if key.SessionID != session || key.Sequence != uint64(i+1) || rec.observed.UnixNano() != before[i] {
				t.Fatal("persisted session, sequence or capture time changed", i)
			}
		} else if key.SessionID == session || key.Sequence != 1 || rec.observed.Before(start) {
			t.Fatal("fresh sample reused prior session")
		}
	}
	end := time.Now()
	for j := 1; j <= active; j++ {
		hist, err := db.LinkHistory(ctx, p.in.Namespace, p.in.Agent, node(j), end.UTC())
		if err != nil || hist.Limited || hist.Excluded != 0 || hist.Samples != 4 || hist.Traffic == nil ||
			hist.Traffic.Intervals != 2 || hist.Traffic.Breaks != 1 || hist.Traffic.EventGaps != 0 ||
			hist.Traffic.Resets != 0 || len(hist.Traffic.Paths) != 4 {
			t.Fatal("history did not preserve the session boundary", j)
		}
		for _, path := range hist.Traffic.Paths {
			var n uint64
			if path.Path == protocol.PathTypeDirectIPv4 {
				n = 2
			}
			if path.TxBytes != n*128 || path.RxBytes != n*64 || path.TxPackets != n*2 || path.RxPackets != n {
				t.Fatal("bytes counted across restart", j)
			}
		}
	}
	t.Logf("synthetic blocked=4 timeouts=2 replay=3 fresh=1 remaining=0 directions=%d intervals_each=2 breaks_each=1 recovered_ms=%d",
		active, end.Sub(start).Milliseconds())
}
