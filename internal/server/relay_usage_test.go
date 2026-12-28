package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func usageView(now int64, bytes int64) d.Overview {
	return d.Overview{Now: now, Nodes: []d.Node{{Report: d.Report{
		Node: "east", Version: d.Version, State: "running", Revision: d.Hash("one"), Endpoint: "100.64.0.9:33433",
		Since: 1, Checked: now, Counters: &d.Counters{Sent: 10, Received: 30, In: 2 * bytes, Out: bytes}}, Seen: now}}}
}
func webUsage(t *testing.T, scope string) *storage.RelayUsage {
	t.Helper()
	s, err := storage.OpenRelayUsage(t.Context(), filepath.Join(t.TempDir(), "usage.sqlite"), scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}
func TestRelayUsageBackgroundAndShutdown(t *testing.T) {
	store := webUsage(t, d.Hash("private"))
	base := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC).Unix()
	tick, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	read := make(chan struct{}, 1)
	go func() {
		defer close(done)
		MonitorRelayUsage(tick, func(ctx context.Context, p *d.Draft) (d.Overview, error) {
			if _, ok := ctx.Deadline(); !ok || p != nil {
				t.Error("unsafe manager call")
			}
			read <- struct{}{}
			return usageView(base, 100), nil
		}, store, func() { t.Error("failed initial observation") })
	}()
	defer cancel()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("expected immediate read without a browser")
	}
	until := time.Now().Add(3 * time.Second)
	for {
		rows, err := store.Months(t.Context(), usageView(base, 100))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("observation not saved")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop")
	}
	if err := observeRelayUsage(t.Context(), func(context.Context, *d.Draft) (d.Overview, error) {
		return d.Overview{}, errors.New("offline")
	}, store); err != nil {
		t.Fatal(err)
	}
	view := usageView(base+20, 300)
	if err := observeRelayUsage(t.Context(), func(context.Context, *d.Draft) (d.Overview, error) { return view, nil }, store); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Months(t.Context(), view)
	if err != nil || len(rows) != 1 || rows[0].Out != 200 || rows[0].Covered != 20 {
		t.Fatal(rows, err)
	}
}

func TestPrivateRelayBudgetBoundary(t *testing.T) {
	for _, secure := range []bool{false, true} {
		f := makeWebTest(t, secure)
		meter := webUsage(t, WebScope(f.cfg))
		at := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC).Unix()
		current := usageView(at+20, 8<<30)
		for _, view := range []d.Overview{usageView(at, 0), current} {
			if err := meter.Observe(t.Context(), view); err != nil {
				t.Fatal(err)
			}
		}
		offline := false
		f.cfg.DERP = func(ctx context.Context, p *d.Draft) (d.Overview, error) {
			if _, ok := ctx.Deadline(); !ok || p != nil {
				t.Fatalf("budget request reached a mutation")
			}
			if offline {
				return d.Overview{}, errors.New("unavailable")
			}
			return current, nil
		}
		f.cfg.RelayUsage = webUsage(t, d.Hash("foreign"))
		if _, err := NewPrivateDashboard(f.db, f.cfg, f.accounts, f.assets); err == nil {
			t.Fatal("accepted foreign meter")
		}
		f.cfg.RelayUsage = meter
		f.restart(t)
		path := webPrefix + "derp-usage"
		q := storage.BudgetChange{Node: "east", Revision: d.Hash("one"), Budget: storage.RelayBudget{LimitGiB: 10, Direction: "out", CycleDay: 1}}
		body := mustJSON(t, q)
		f.request(t, &browserTest{}, path, body, 401)
		pw, other := rand.Text(), rand.Text()
		admin := signInAs(t, f, "admin", pw, true)
		f.request(t, admin, webPrefix+"accounts", mustJSON(t, accountChange{"create", "guest", pw, other}), 204)
		reader := signInAs(t, f, "guest", other, false)
		f.request(t, reader, path, body, 403)
		for _, name := range []string{"X-CSRF-Token", "Origin", "X-Observer-Web"} {
			f.request(t, admin, path, body, 403, func(r *http.Request) { r.Header.Del(name) })
		}
		f.request(t, admin, path, []byte("{\"action\":\"stop\"}"), 400)
		f.request(t, admin, path, []byte("{\"node\":\"east\"}"), 400)
		invalid := q
		invalid.Budget.LimitGiB = -1
		f.request(t, admin, path, mustJSON(t, invalid), 400)
		changed := q
		changed.Revision = d.Hash("new")
		f.request(t, admin, path, mustJSON(t, changed), 409)
		offline = true
		f.request(t, admin, path, body, 503)
		offline = false
		f.request(t, admin, path, body, 204)
		f.request(t, admin, path, body, 409)
		w := f.request(t, admin, webPrefix+"derp", nil, 200)
		var status struct {
			Usage []storage.RelayMonth `json:"usage"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || len(status.Usage) != 1 {
			t.Fatalf("missing projection: %v", err)
		}
		got := status.Usage[0]
		if got.Level != "warning" || got.Percent != 80 || got.Counted != 8<<30 || got.Covered != 20 || got.Version != 1 {
			t.Fatalf("bad observation: %+v", got)
		}
	}
}
