package server

import (
	"net/http"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// The API returns a desired interval. A private uploader can independently
// confirm which timer it actually used. Never assume old writers switched.
type samplePeriods struct {
	mu       sync.Mutex
	byWriter map[string]periodRecord
}

type periodRecord struct {
	instance, snapshot string
	captured, received time.Time
	seconds            int
}

func (p *samplePeriods) remember(agent, instance string, d *protocol.DiagnosticSnapshot, h http.Header, now time.Time) {
	if p == nil || d == nil || d.SnapshotID == "" || d.CapturedAt.After(now.Add(liteInterval)) ||
		!d.CapturedAt.After(now.Add(-2*liteInterval)) {
		return
	}
	values := h.Values("X-Observer-Sample-Seconds")
	if len(values) != 1 {
		return
	}
	var seconds int
	switch values[0] {
	case "10":
		seconds = 10
	case "15":
		seconds = 15
	case "30":
		seconds = 30
	default:
		return
	}
	p.record(agent, instance, d, seconds, now)
}

func (p *samplePeriods) record(agent, instance string, d *protocol.DiagnosticSnapshot, seconds int, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byWriter == nil {
		p.byWriter = make(map[string]periodRecord)
	}
	if old, ok := p.byWriter[agent]; ok && !d.CapturedAt.After(old.captured) && old.captured.Sub(now) <= liteInterval {
		return
	}
	if len(p.byWriter) >= storage.MaxAdditionalCollectors+1 {
		for k, v := range p.byWriter {
			if !v.captured.After(now.Add(-2*liteInterval)) || v.captured.After(now.Add(liteInterval)) {
				delete(p.byWriter, k)
			}
		}
		if _, ok := p.byWriter[agent]; !ok && len(p.byWriter) >= storage.MaxAdditionalCollectors+1 {
			return
		}
	}
	p.byWriter[agent] = periodRecord{instance, d.SnapshotID, d.CapturedAt, now, seconds}
}

// Check the server's own persisted receipt time as well. Repeating an
// eventless heartbeat returns a fresh T2 but does not update its DB row.
func (p *samplePeriods) applied(agent, instance string, d *protocol.DiagnosticSnapshot, received time.Time) int {
	if p == nil || d == nil {
		return 0
	}
	p.mu.Lock()
	rec, ok := p.byWriter[agent]
	p.mu.Unlock()
	if !ok || rec.instance != instance || rec.snapshot != d.SnapshotID || !d.CapturedAt.Equal(rec.captured) || !received.Equal(rec.received) {
		return 0
	}
	return rec.seconds
}

func sampleEnd(observed, received time.Time, seconds int) time.Time {
	end := windowEnd(observed, received)
	if seconds == 10 || seconds == 15 {
		return end.Add(-2 * (liteInterval - time.Duration(seconds)*time.Second))
	}
	return end
}
