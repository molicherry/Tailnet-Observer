package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/alerts"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func testAlertCenter(t *testing.T, f *webTest) *AlertCenter {
	t.Helper()
	log, err := storage.OpenAlertLog(t.Context(), filepath.Join(t.TempDir(), "alerts.sqlite"), WebScope(f.cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Error(err)
		}
	})
	f.cfg.Alerts = NewAlertCenter(log, nil)
	return f.cfg.Alerts
}

const alertRoute = webPrefix + "alerts"

func TestPrivateAlertDashboard(t *testing.T) {
	f := makeWebTest(t, false)
	c := testAlertCenter(t, f)
	f.restart(t)
	password, second := rand.Text(), rand.Text()
	admin := signInAs(t, f, "owner", password, true)
	f.request(t, admin, webPrefix+"accounts", mustJSON(t, accountChange{"create", "reader", password, second}), 204)
	viewer := signInAs(t, f, "reader", second, false)
	f.request(t, viewer, alertRoute, nil, 403)
	f.request(t, viewer, alertRoute, []byte("{}"), 403)
	f.request(t, admin, alertRoute, []byte("{}"), 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	f.request(t, admin, alertRoute, []byte(`{"action":"enable_hook","revision":1,"url":"https://example.com"}`), 400)
	f.request(t, admin, alertRoute, []byte(`{"action":"enable_hook","revision":1}`), 409)
	at := time.Now().UTC().Add(-time.Second).Truncate(time.Second)
	reg, b := collectorSample(f.cfg.Namespace, f.cfg.AgentID, "100.64.0.4", "peer", protocol.PathTypeDirectIPv4, at)
	b.Node.Peers[1].Presence = protocol.NodePresence{MachineName: "neighbour", KeyExpiry: at.Add(time.Hour)}
	if err := f.db.Register(t.Context(), f.cfg.AgentID, f.cfg.Namespace.InstanceID, reg.Binding); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Ingest(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	read := func() alertView {
		t.Helper()
		w := f.request(t, admin, alertRoute, nil, 200)
		var v alertView
		if json.Unmarshal(w.Body.Bytes(), &v) != nil || strings.Contains(w.Body.String(), "100.64.") || strings.Contains(w.Body.String(), "session") || !v.Policy.Valid() || len(v.Sources) != 1 {
			t.Fatal("unexpected projection", w.Body.String())
		}
		return v
	}
	v := read()
	if len(v.Events) != 0 || v.Last != 0 || v.Delivery.Enabled {
		t.Fatal("GET created alert")
	}
	if err := c.sample(t.Context(), time.Now); err != nil {
		t.Fatal(err)
	}
	v = read()
	if len(v.Events) != 1 || v.Events[0].Rule != alerts.Expiry || v.Events[0].Name.Peer != "neighbour" || v.Last == 0 {
		t.Fatal(v)
	}
	id := v.Events[0].ID
	a := alertCommand{Action: "ack", Revision: 1, ID: id}
	f.request(t, admin, alertRoute, mustJSON(t, a), 204)
	f.request(t, admin, alertRoute, mustJSON(t, a), 409)
	a.Action, a.Revision = "mute_hour", 2
	f.request(t, admin, alertRoute, mustJSON(t, a), 204)
	v = read()
	if v.Events[0].Ack == 0 || v.Events[0].MutedUntil <= v.Now {
		t.Fatal("lost decision")
	}
	v.Policy.Watch = []string{v.Sources[0].Subject}
	change := alertCommand{Action: "policy", Revision: v.Revision, Policy: &v.Policy}
	f.request(t, admin, alertRoute, mustJSON(t, change), 204)
	f.request(t, admin, alertRoute, mustJSON(t, change), 409)
	change.Revision++
	change.Policy.Watch = []string{alerts.Subject("hidden")}
	f.request(t, admin, alertRoute, mustJSON(t, change), 409)
	if err := c.sample(t.Context(), func() time.Time { return at.Add(5 * time.Minute) }); err != nil {
		t.Fatal(err)
	}
	state, e := c.log.Read(t.Context())
	if e != nil || len(state.Open) != 2 || state.Open[1].Rule != alerts.Silence || state.Open[0].ID != id {
		t.Fatal("silence or false recovery", state, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not drain")
	}
}

func TestPrivateAlertHostCollection(t *testing.T) {
	f := hostFixture(t, false, sampleHost)
	c := testAlertCenter(t, f)
	f.restart(t)
	password := rand.Text()
	admin := signInAs(t, f, "owner", password, true)
	f.request(t, admin, webPrefix+"host-collector", mustJSON(t, map[string]string{"mode": "agent-lite", "current_password": password}), 202)
	if err := f.cfg.HostCollector.sample(t.Context(), f.cfg, f.db, 15); err != nil {
		t.Fatal(err)
	}
	if err := c.sample(t.Context(), time.Now); err != nil {
		t.Fatal(err)
	}
	var v alertView
	w := f.request(t, admin, alertRoute, nil, 200)
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || !v.Managed || len(v.Sources) != 1 || len(v.Events) != 0 || v.Sources[0].Agent == f.cfg.AgentID {
		t.Fatal("host-only writer missing", v)
	}
}

func TestPrivateAlertRevocation(t *testing.T) {
	f, _ := collectorFixture(t, true)
	c := testAlertCenter(t, f)
	f.restart(t)
	token := collectorToken()
	ns := f.cfg.Namespace
	digest := sha256.Sum256([]byte(token))
	agent, other := ingest.CollectorIdentity(ns, "second", digest)
	now := time.Now().UTC()
	if _, e := f.cfg.Collectors.Request(t.Context(), ns, "second", digest, now); e != nil {
		t.Fatal(e)
	}
	if e := f.cfg.Collectors.Decide(t.Context(), agent, "approve", now); e != nil {
		t.Fatal(e)
	}
	reg, b := collectorSample(other, agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, now.Add(-time.Second))
	b.Node.Presence = protocol.NodePresence{KeyExpired: true}
	if e := f.db.Register(t.Context(), agent, other.InstanceID, reg.Binding); e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Ingest(t.Context(), &b); e != nil {
		t.Fatal(e)
	}
	if e := c.sample(t.Context(), time.Now); e != nil {
		t.Fatal(e)
	}
	s, e := c.log.Read(t.Context())
	if e != nil || len(s.Open) != 1 {
		t.Fatal("no source incident", s, e)
	}
	before, e := c.scan(t.Context(), &s, time.Now(), false)
	if e != nil || len(c.project(s, before, now).Events) != 1 {
		t.Fatal(e)
	}
	if e := f.cfg.Collectors.Decide(t.Context(), agent, "revoke", now); e != nil {
		t.Fatal(e)
	}
	after, e := c.scan(t.Context(), &s, time.Now(), false)
	if e != nil || c.unchanged(t.Context(), now, before.writers) || len(c.project(s, after, now).Events) != 0 {
		t.Fatal("revocation missing", e)
	}
	if c.apply(now, &s, after, alertCommand{Action: "ack", ID: s.Open[0].ID, Revision: 1}) != alerts.ErrConflict {
		t.Fatal("hidden command")
	}
}

func TestAlertRelayMeterAndConsent(t *testing.T) {
	f := makeWebTest(t, false)
	c := testAlertCenter(t, f)
	f.restart(t)
	now := time.Now().UTC()
	o := usageView(now.Unix(), 80)
	o.Nodes[0].State = "conflict"
	o.Nodes[0].Counters = nil
	c.observeRelays(o, nil, now)
	if !o.Valid() || len(c.relay.checks) != 1 || !c.relay.checks[0].Trigger {
		t.Fatal("missing health")
	}
	o = usageView(now.Unix(), 80)
	m := storage.RelayMonth{BudgetChange: storage.BudgetChange{Node: "east", Revision: o.Nodes[0].Revision, Budget: storage.RelayBudget{LimitGiB: 1}}, Start: now.Add(-time.Hour).Unix(), Current: true, Covered: 250, Level: "critical", Percent: 93}
	c.observeRelays(o, []storage.RelayMonth{m}, now)
	if len(c.relay.checks) != 2 || c.relay.checks[0].Trigger || !c.relay.checks[1].Trigger || c.relay.checks[1].Value != 93 {
		t.Fatal("quota missing")
	}
	m.Current = false
	c.observeRelays(o, []storage.RelayMonth{m}, now)
	if len(c.relay.checks) != 1 {
		t.Fatal("unverified quota")
	}
	state := alerts.Initial()
	var e error
	c.hook, e = alerts.NewEndpoint("example.com", "1.2.3.4")
	if e != nil {
		t.Fatal(e)
	}
	cmd := alertCommand{Action: "enable_hook", Revision: 1, Fingerprint: c.hook.Fingerprint()}
	if c.apply(now, &state, alertScan{}, cmd) != nil || !c.project(state, alertScan{}, now).Delivery.Enabled {
		t.Fatal("consent failed")
	}
	c.hook, e = alerts.NewEndpoint("example.com", "1.2.3.5")
	if e != nil {
		t.Fatal(e)
	}
	view := c.project(state, alertScan{}, now)
	if view.Delivery.Enabled || !view.Delivery.Changed {
		t.Fatal("consent crossed targets")
	}
}
