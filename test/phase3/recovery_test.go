//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// This test deliberately uses wall time and the ordinary reporting ticker.
// Only the instrument's route is unavailable. Never modify host networking.
func TestTwoHourRecovery(t *testing.T)  { recoveryModes(t, 2*time.Hour) }
func TestRecoveryPipeline(t *testing.T) { recoveryModes(t, interval) }

func recoveryModes(t *testing.T, offlineFor time.Duration) {
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			exerciseRecovery(t, mode, offlineFor)
		})
	}
}

// Keep the original response writer, only copying the first small ACK in
// memory to compare its send/receive timestamps to the old observation.
type receiptWriter struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (w *receiptWriter) Write(p []byte) (int, error) {
	if w.body.Len()+len(p) <= 4096 {
		w.body.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

type receipt struct {
	observed time.Time
	ack      protocol.BatchAck
}

type backlog struct {
	count                   int64
	oldest, newest, encoded int64
}

func readBacklog(t *testing.T, ctx context.Context, db *sql.DB) backlog {
	t.Helper()
	var b backlog
	if err := db.QueryRowContext(ctx, "SELECT count(*),coalesce(min(captured),0),coalesce(max(captured),0),coalesce(sum(length(payload)),0) FROM pending").Scan(&b.count, &b.oldest, &b.newest, &b.encoded); err != nil {
		t.Fatal("cannot read the temporary queue counts")
	}
	return b
}

func openQueueReader(t *testing.T, p *participant, dir string) *sql.DB {
	t.Helper()
	path := filepath.Join(dir, "outbox.sqlite")
	if p.in.Mode == protocol.AgentModeEmbedded {
		path = filepath.Join(dir, "observer-private", p.in.Agent+".sqlite")
	}
	uri := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/"), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)"}
	queue, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatal("open temporary reader")
	}
	queue.SetMaxOpenConns(1)
	return queue
}

func exerciseRecovery(t *testing.T, mode protocol.AgentMode, offlineFor time.Duration) {
	ctx, stop := context.WithTimeout(t.Context(), offlineFor+8*time.Minute)
	defer stop()
	db, cfg, handler := newReceiver(t, ctx, 1)
	seen := make(chan receipt, 1)
	var first atomic.Bool
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/telemetry/batch" || !first.CompareAndSwap(false, true) {
			handler.ServeHTTP(w, r)
			return
		}
		response := &receiptWriter{ResponseWriter: w}
		handler.ServeHTTP(response, r)
		var result receipt
		readers, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
		if err == nil && len(readers) == 1 && readers[0].Snapshot != nil && readers[0].Snapshot.LatestDiagnostic != nil && json.Unmarshal(response.body.Bytes(), &result.ack) == nil {
			result.observed = readers[0].Snapshot.LatestDiagnostic.CapturedAt
		}
		seen <- result
	})
	p := newParticipant(t, cfg, capture, mode, 0, false)
	a := newInstrument(t, p.in)
	a.offline.Store(true)
	dir := t.TempDir()
	queue := openQueueReader(t, p, dir)
	defer func() {
		if err := queue.Close(); err != nil {
			t.Error("close temporary reader")
		}
	}()
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	var runErr error
	started := time.Now()
	go func() { defer close(done); runErr = a.run(run, p.in, dir) }()
	defer func() {
		cancel()
		<-done
		if !errors.Is(runErr, context.Canceled) {
			t.Error("writer did not cancel cleanly")
		}
	}()
	// The first sample is immediate. Leave five seconds after the last
	// offline tick so the ordinary SQLite transaction can finish.
	ready := time.NewTimer(offlineFor + 5*time.Second)
	defer ready.Stop()
	progress := time.NewTicker(15 * time.Minute)
	defer progress.Stop()
	t.Logf("private route unavailable, actual elapsed target %s", offlineFor)
waiting:
	for {
		select {
		case <-ctx.Done():
			t.Fatal("offline timeout")
		case <-done:
			t.Fatal("writer stopped during outage")
		case <-progress.C:
			b := readBacklog(t, ctx, queue)
			if b.count == 0 || p.uploads.Load() != 0 || a.tx.Load() != 0 || a.rx.Load() != 0 {
				t.Fatal("offline state lost")
			}
			t.Logf("elapsed=%s queued=%d attempts=%d", time.Since(started).Round(time.Second), b.count, a.blocked.Load())
		case <-ready.C:
			break waiting
		}
	}
	b := readBacklog(t, ctx, queue)
	attempts := a.blocked.Load()
	if b.count != int64(offlineFor/interval)+1 || b.count != a.reads.Load() || b.encoded <= 0 || b.oldest <= 0 || b.newest <= b.oldest ||
		time.Since(time.Unix(0, b.oldest)) < offlineFor || a.tx.Load() != 0 || a.rx.Load() != 0 || attempts == 0 || p.uploads.Load() != 0 {
		t.Fatalf("offline continuity failed: records=%d collected=%d attempts=%d", b.count, a.reads.Load(), attempts)
	}
	restored := time.Now()
	t.Logf("restoring private test route after %s: queued=%d encoded_B=%d attempts=%d", restored.Sub(started).Round(time.Millisecond), b.count, b.encoded, attempts)
	a.offline.Store(false)
	select {
	case <-ctx.Done():
		t.Fatal("recovery timeout")
	case <-done:
		t.Fatal("writer stopped during retry")
	case result := <-seen:
		c := result.ack.ClockExchange
		if result.observed.UnixNano() != b.oldest || result.ack.AckedThroughSeq != 1 || result.ack.QuarantinedCount != 0 || c == nil ||
			c.T1.Before(restored) || c.T2.Before(c.T1) || c.T3.Before(c.T2) || c.T3.Sub(c.T1) >= 30*time.Second {
			t.Fatal("late sample changed capture time, was quarantined, or affected the clock exchange")
		}
		t.Logf("oldest capture age=%s, first commit after %s, exchange span=%s", c.T2.Sub(result.observed).Round(time.Millisecond), c.T2.Sub(restored).Round(time.Millisecond), c.T3.Sub(c.T1).Round(time.Millisecond))
	}
	// Wait for the backlog and at least one newly sampled heartbeat to be
	// acknowledged. Stopping immediately after the oldest ACK is insufficient.
	inspect := time.NewTicker(500 * time.Millisecond)
	defer inspect.Stop()
draining:
	for {
		select {
		case <-ctx.Done():
			t.Fatal("backlog did not drain")
		case <-done:
			t.Fatal("writer stopped before queue drained")
		case <-inspect.C:
			if a.reads.Load() > b.count && p.uploads.Load() == a.reads.Load() && readBacklog(t, ctx, queue).count == 0 {
				break draining
			}
		}
	}
	cancel()
	<-done
	elapsed := time.Since(restored)
	count := a.reads.Load()
	if p.uploads.Load() != count || a.captures.Load() != count*2 || readBacklog(t, ctx, queue).count != 0 {
		t.Fatal("unexpected replay counts")
	}
	rows, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
	if err != nil || len(rows) != 1 || rows[0].Snapshot == nil || rows[0].Snapshot.AgentMode != mode || rows[0].Snapshot.LatestDiagnostic == nil ||
		rows[0].Snapshot.LatestDiagnostic.CapturedAt.Before(restored) {
		t.Fatal("newest sample was not current")
	}
	checkReplay(t, ctx, db, p, count, time.Now().UTC())
	t.Logf("caught up after %s, committed=%d intervals_per_direction=%d pending=0 directions=%d", elapsed.Round(time.Millisecond), count, count-1, active)
}

func checkReplay(t *testing.T, ctx context.Context, db *storage.Store, p *participant, count int64, end time.Time) {
	t.Helper()
	for j := 1; j <= active; j++ {
		hist, err := db.LinkHistory(ctx, p.in.Namespace, p.in.Agent, node((p.in.Index+j)%nodes), end)
		if err != nil || hist.Limited || hist.Excluded != 0 || hist.Samples != int(count) || hist.Traffic == nil || hist.Traffic.Intervals != int(count)-1 || hist.Traffic.Breaks != 0 ||
			hist.Traffic.EventGaps != 0 || hist.Traffic.Resets != 0 || len(hist.Traffic.Paths) != 4 {
			t.Fatalf("writer=%d discontinuous replay direction=%d", p.in.Index, j)
		}
		for _, path := range hist.Traffic.Paths {
			var n uint64
			if path.Path == protocol.PathTypeDirectIPv4 {
				n = uint64(count - 1)
			}
			if path.TxBytes != n*128 || path.RxBytes != n*64 || path.TxPackets != n*2 || path.RxPackets != n {
				t.Fatalf("writer=%d replay counters direction=%d", p.in.Index, j)
			}
		}
	}
}
