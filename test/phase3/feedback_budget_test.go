//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Retain counts and timestamps only. The HTTP body, bearer, and node names
// never enter the budget report. One observer belongs to one private writer.
type feedbackMeter struct {
	mixWriter
	lastT1       atomic.Int64
	clockReports atomic.Int64
	headerBytes  atomic.Int64
}

func (m *feedbackMeter) inspect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clocks := r.Header.Values(protocol.ClockReceiptHeader)
		health := r.Header.Values(protocol.QueueHealthHeader)
		if r.URL.Path != "/api/v1/telemetry/batch" {
			if len(clocks) != 0 || len(health) != 0 {
				m.invalid.Add(1)
			}
			next.ServeHTTP(w, r)
			return
		}

		out := &receiptWriter{ResponseWriter: w}
		next.ServeHTTP(out, r)
		var ack protocol.BatchAck
		q := protocol.ReportedQueueHealth(health)
		if json.Unmarshal(out.body.Bytes(), &ack) != nil || ack.ClockExchange == nil || ack.DuplicateCount != 0 ||
			ack.IdempotencyKey.AgentID != m.p.in.Agent || ack.IdempotencyKey.InstanceID != m.p.in.Namespace.InstanceID ||
			r.Proto != "HTTP/1.1" || protocol.ReportedVersion(r.Header.Values(protocol.ClientVersionHeader)) != buildversion.Current ||
			protocol.ReportedVersion(w.Header().Values(protocol.ServerVersionHeader)) != buildversion.Current ||
			q == nil || *q != (protocol.QueueHealth{}) {
			m.invalid.Add(1)
			return
		}
		x := ack.ClockExchange
		previous := m.lastT1.Swap(x.T1.UnixNano())
		if ack.AckedThroughSeq == 1 {
			if previous != 0 || len(clocks) != 0 {
				m.invalid.Add(1)
			}
			return
		}
		receipt := protocol.ReportedClockReceipt(clocks)
		if receipt == nil || receipt.Sequence+1 != ack.AckedThroughSeq || receipt.T1.UnixNano() != previous ||
			receipt.T4.Before(receipt.T1) || receipt.T4.After(x.T1) {
			m.invalid.Add(1)
			return
		}
		// HTTP/1.1 uses "Name: value\r\n" per header. This is a subset
		// of measuredConn's actual duplex byte counts, not extra traffic.
		m.headerBytes.Add(int64(len(protocol.QueueHealthHeader) + len(health[0]) + len(protocol.ClockReceiptHeader) + len(clocks[0]) + 8))
		m.clockReports.Add(1)
	})
}

// TestFullFeedbackBudget uses real registration, queue, gzip, HTTP and
// SQLite. Only the source observations and stream transport are synthetic.
// The first report pays for registration and has no previous exchange.
// Use the following two intervals to estimate steady-state HTTP bytes.
func TestFullFeedbackBudget(t *testing.T) {
	const rounds = 3
	ctx, stop := context.WithTimeout(t.Context(), rounds*interval)
	defer stop()
	db, cfg, h := newReceiver(t, ctx, writers)
	var meters [writers]*feedbackMeter
	for i := range meters {
		l := newMixPipe()
		m := new(feedbackMeter)
		m.p = newParticipantOn(t, cfg, m.audit(m.inspect(h)), protocol.AgentModeFull, i, false, l)
		m.a = newInstrument(t, m.p.in)
		m.a.pipeConnect = l.connect
		m.queue = openQueueReader(t, m.p, m.p.scratch)
		defer func() {
			if err := m.queue.Close(); err != nil {
				t.Error("queue reader close")
			}
		}()
		meters[i] = m
	}

	live, cancel := context.WithCancel(ctx)
	var group sync.WaitGroup
	exited := make(chan int, writers)
	defer func() { cancel(); group.Wait() }()
	start := time.Now()
	for i, m := range meters {
		group.Go(func() {
			if !errors.Is(m.a.run(live, m.p.in, m.p.scratch), context.Canceled) {
				t.Errorf("writer=%d did not cancel cleanly", i)
			}
			exited <- i
		})
	}

	var warm, steady, extra [writers]int64
	for n := 1; n <= rounds; n++ {
		checkpoint := start.Add(time.Duration(n-1)*interval + 10*time.Second)
		timer := time.NewTimer(time.Until(checkpoint))
		select {
		case <-ctx.Done():
			timer.Stop()
			t.Fatal("feedback budget timeout")
		case i := <-exited:
			timer.Stop()
			t.Fatalf("writer=%d stopped early", i)
		case <-timer.C:
		}
		for i, m := range meters {
			m.check(t, ctx, int64(n))
			if m.clockReports.Load() != int64(n-1) || m.p.registrations.Load() == 0 {
				t.Fatalf("writer=%d incomplete exchange at sample %d", i, n)
			}
			duplex := m.a.tx.Load() + m.a.rx.Load()
			if n == 1 {
				warm[i] = duplex
			} else {
				steady[i], extra[i] = duplex-warm[i], m.headerBytes.Load()
			}
		}
	}
	cancel()
	group.Wait()

	rows, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
	if err != nil || len(rows) != writers {
		t.Fatal("unexpected collector roster")
	}
	end := time.Now().UTC()
	var total, headers, peak int64
	for i, m := range meters {
		matches := 0
		for _, row := range rows {
			if row.AgentID == m.p.in.Agent && row.NodeID == node(i) && row.Snapshot != nil &&
				row.Snapshot.AgentMode == protocol.AgentModeFull && row.ClientVersion == buildversion.Current &&
				row.Queue != nil && *row.Queue == (protocol.QueueHealth{}) {
				matches++
			}
		}
		if matches != 1 || extra[i] <= 0 || steady[i] <= extra[i] || warm[i] <= 0 {
			t.Fatalf("writer=%d missing durable health or byte accounting", i)
		}
		checkReplay(t, ctx, db, m.p, rounds, end)
		total += steady[i]
		headers += extra[i]
		peak = max(peak, steady[i])
	}
	const perDay = float64(24*time.Hour/interval) / (rounds - 1) / (1 << 20)
	t.Logf("Full writers=%d nodes=%d samples=%d completed_clock_receipts=%d directional_intervals=%d pending=0",
		writers, nodes, writers*rounds, writers*(rounds-1), writers*active*(rounds-1))
	t.Logf("HTTP/1.1 steady_bytes=%d feedback_header_bytes=%d projected_MiB_day_per_client mean=%.4f max=%.4f headers=%.4f",
		total, headers, float64(total)*perDay/writers, float64(peak)*perDay, float64(headers)*perDay/writers)
	if float64(peak)*perDay > 20 {
		t.Error("projected steady HTTP traffic exceeds the PRD §12.1 target")
	}
}
