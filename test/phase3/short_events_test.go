//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"flag"
	"net"
	"sync"
	"testing"
	"time"
)

var traceShortEvents = flag.Bool("trace-short-events", false, "report bounded test dial and receiver events after the short run")

// Keep raw requests, credentials, endpoint names and error text out of the
// log. A server acknowledgement does not prove the client has received it.
type shortEvent struct {
	at    time.Time
	kind  string
	spent time.Duration
}

type shortEvents struct {
	mu      sync.Mutex
	entries [256]shortEvent
	total   int
}

func (e *shortEvents) add(kind string, spent time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.total < len(e.entries) {
		e.entries[e.total] = shortEvent{time.Now(), kind, spent}
	}
	e.total++
}

func (e *shortEvents) request(path string) {
	switch path {
	case "/api/v1/collectors/embedded/verify":
		e.add("challenge", 0)
	case "/api/v1/agents/register":
		e.add("register", 0)
	case "/api/v1/telemetry/batch":
		e.add("upload", 0)
	default:
		e.add("other_request", 0)
	}
}

func (e *shortEvents) attach(a *instrument) {
	a.onAttempt = func(blocked bool) {
		if blocked {
			e.add("blocked", 0)
		} else {
			e.add("dial", 0)
		}
	}
	count := a.onConnect
	a.onConnect = func(elapsed time.Duration, err error) {
		e.add(dialResult(err), elapsed)
		count(elapsed, err)
	}
}

func (e *shortEvents) report(t *testing.T, writer int, origin time.Time) {
	e.mu.Lock()
	total := e.total
	rows := append([]shortEvent(nil), e.entries[:min(total, len(e.entries))]...)
	e.mu.Unlock()
	for _, row := range rows {
		t.Logf("source=%d event=%s at_us=%d spent_us=%d", writer, row.kind, row.at.Sub(origin).Microseconds(), row.spent.Microseconds())
	}
	if total != len(rows) {
		t.Errorf("source=%d truncated_events=%d", writer, total-len(rows))
	}
}

func TestShortEvents(t *testing.T) {
	w := mixWriter{a: new(instrument), events: new(shortEvents)}
	w.trackDials(time.Now(), true)
	w.events.attach(w.a)
	w.a.onAttempt(true)
	w.a.onAttempt(false)
	w.a.onConnect(time.Second, &net.OpError{Op: "private-marker", Err: nativeTimeout})
	for _, path := range []string{"/api/v1/collectors/embedded/verify", "/api/v1/agents/register", "/api/v1/telemetry/batch", "/private-marker"} {
		w.events.request(path)
	}
	e := w.events
	want := []string{"blocked", "dial", "os_timeout", "challenge", "register", "upload", "other_request"}
	if e.total != len(want) || e.entries[2].spent != time.Second ||
		w.snapshot().SystemTimeout != 1 || len(w.recent.snapshot()) != 1 {
		t.Fatal("altered connection trace or counts")
	}
	for i, kind := range want {
		if e.entries[i].kind != kind {
			t.Fatal("unexpected or unredacted event")
		}
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 64 {
				w.a.onAttempt(false)
				w.a.onConnect(time.Millisecond, nil)
			}
		})
	}
	group.Wait()
	if e.total != len(want)+1024 || e.entries[0].kind != "blocked" || e.entries[len(e.entries)-1].at.IsZero() || w.snapshot().Connects != 513 {
		t.Fatal("unexpected event accounting under load")
	}
}
