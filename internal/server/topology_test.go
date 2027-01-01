package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type heldTopology struct {
	*httptest.ResponseRecorder
	first sync.Once
	start chan struct{}
	allow chan struct{}
}

func (w *heldTopology) Write(p []byte) (int, error) {
	w.first.Do(func() {
		close(w.start)
		<-w.allow
	})
	return w.ResponseRecorder.Write(p)
}

func TestNetworkTopologyConcurrentRead(t *testing.T) {
	f, b := collectorFixture(t, true)
	const path = webPrefix + "topology"
	req := httptest.NewRequest(http.MethodGet, f.cfg.Namespace.ServerURL+path, nil)
	req.RemoteAddr = "100.64.0.3:1234"
	req.Header.Set("X-Observer-Web", "1")
	req.AddCookie(b.cookie)
	w := &heldTopology{ResponseRecorder: httptest.NewRecorder(), start: make(chan struct{}), allow: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.handler.ServeHTTP(w, req)
	}()
	release := sync.OnceFunc(func() { close(w.allow); <-done })
	defer release()
	select {
	case <-w.start:
	case <-done:
		t.Fatal("no topology returned")
	case <-time.After(5 * time.Second):
		t.Fatal("topology read stalled")
	}
	f.request(t, b, path, nil, http.StatusServiceUnavailable)
	f.request(t, b, webPrefix+"events", nil, http.StatusServiceUnavailable)
	f.request(t, b, webPrefix+"snapshot", nil, http.StatusOK)
	release()
	if w.Code != http.StatusOK {
		t.Fatal("initial read failed", w.Code)
	}
	f.request(t, b, path, nil, http.StatusOK)
}

func TestNetworkTopologyEventGrantRevokedDuringRead(t *testing.T) {
	f, _ := collectorFixture(t, false)
	ctx, now := t.Context(), time.Now().UTC()
	w := requestSyntheticWriter(t, f, "rotating", now)
	if err := f.cfg.Collectors.Decide(ctx, w.agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	_, batch := collectorSample(w.ns, w.agent, "100.64.0.5", "shared", protocol.PathTypePeerRelay, now)
	if err := w.publish(ctx, f, batch); err != nil {
		t.Fatal(err)
	}
	api := &dashboardAPI{cfg: f.cfg, db: f.db, now: func() time.Time { return now }}
	if initial, err := api.networkView(ctx, true); err != nil || len(initial.Sources) != 2 || !initial.Sources[1].Registered {
		t.Fatal("missing approved writer before read", err)
	}
	calls := 0
	api.now = func() time.Time {
		calls++
		if calls == 2 {
			if err := f.cfg.Collectors.Decide(ctx, w.agent, "revoke", now); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}
	if result, err := api.networkView(ctx, true); !errors.Is(err, storage.ErrConflict) || len(result.Sources) != 0 {
		t.Fatal("a grant withdrawn while reading events returned a partial or stale view", err)
	}
	if next, err := api.networkView(ctx, true); err != nil || len(next.Sources) != 1 || next.Sources[0].AgentID != f.cfg.AgentID {
		t.Fatal("withdrawn writer in subsequent event feed", err)
	}
}

// A host may receive both monitoring and application traffic. Keep the actual
// stable node as the link target for all sources without creating a writer.
func TestReceiverIdentityAcrossCollectors(t *testing.T) {
	f, _ := collectorFixture(t, false)
	ctx, now := t.Context(), time.Now().UTC()
	extra := requestSyntheticWriter(t, f, "additional", now)
	if err := f.cfg.Collectors.Decide(ctx, extra.agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	paired := syntheticWriter{agent: f.cfg.AgentID, ns: f.cfg.Namespace, digest: f.cfg.AgentDigest}
	for i, writer := range []syntheticWriter{paired, extra} {
		ip := []string{"100.64.0.4", "100.64.0.5"}[i]
		_, batch := collectorSample(writer.ns, writer.agent, ip, "business", protocol.PathTypeDirectIPv4, now)
		batch.Node.Peers[0].PeerNodeID = f.cfg.Namespace.ServerNodeID
		if err := writer.publish(ctx, f, batch); err != nil {
			t.Fatal(err)
		}
	}
	api := &dashboardAPI{cfg: f.cfg, db: f.db, now: func() time.Time { return now }}
	for _, mode := range []string{"standalone", "host"} {
		api.cfg.HostServer = mode == "host"
		view, err := api.topology(ctx)
		if err != nil || view.ReceiverMode != mode || len(view.Sources) != 2 {
			t.Fatalf("%s: receiver was treated as a collector or mode lost: %v", mode, err)
		}
		for _, source := range view.Sources {
			if len(source.Links) != 2 || source.Links[0].Target != f.cfg.Namespace.ServerNodeID ||
				!source.Links[0].ObserverServer || source.Links[1].ObserverServer || source.Links[1].Target != "business" {
				t.Fatalf("%s: receiver or business link misclassified", mode)
			}
			snap, err := sourceSnapshot(ctx, f.db, api.cfg, source.AgentID, api.now, true)
			if err != nil || len(snap.Links) != 2 || !snap.Links[0].ObserverServer ||
				snap.Links[0].HostReceiver != api.cfg.HostServer || snap.Links[1].HostReceiver {
				t.Fatalf("%s: receiver role lost in source details: %v", mode, err)
			}
		}
	}
	if !errors.Is((OriginConfig{}).Validate(api.cfg), ErrOrigin) {
		t.Fatal("host receiver accepted origin configuration")
	}
}

func TestNetworkTopologyRead(t *testing.T) {
	f, b := collectorFixture(t, false)
	ctx, now := t.Context(), time.Now().UTC()
	const route = webPrefix + "topology"
	const events = webPrefix + "events"
	f.request(t, new(browserTest), events, nil, 401)
	f.request(t, b, events, []byte("{}"), 404)
	f.request(t, b, events+"?peer=any", nil, 403)
	f.request(t, b, events, nil, 403, func(r *http.Request) { r.RemoteAddr = "100.64.0.5:1234" })
	f.request(t, new(browserTest), route, nil, 401)
	f.request(t, b, route, []byte("{}"), 404)
	f.request(t, b, route+"?all=true", nil, 403)
	f.request(t, b, route, nil, 403, func(r *http.Request) { r.RemoteAddr = "100.64.0.5:1234" })
	f.request(t, b, route, nil, 403, machinePeer("100.64.0.3", f.reader))
	w := requestSyntheticWriter(t, f, "second", now)
	pending := requestSyntheticWriter(t, f, "unapproved", now)
	if err := f.cfg.Collectors.Decide(ctx, w.agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	f.request(t, b, webPrefix+"collectors/"+w.agent+"/topology", nil, 404)
	f.request(t, b, webPrefix+"collectors/"+w.agent+"/events", nil, 404)
	read := func() networkTopology {
		t.Helper()
		r := f.request(t, b, route, nil, 200)
		for _, forbidden := range []string{"pending", "server_ip", "server_url", "tailnet_id", "same-session", "reverse", "100.64.", pending.agent, "unapproved"} {
			if strings.Contains(r.Body.String(), forbidden) {
				t.Fatal("unexpected topology field", forbidden)
			}
		}
		var graph networkTopology
		if err := json.Unmarshal(r.Body.Bytes(), &graph); err != nil || graph.ServerTime.IsZero() {
			t.Fatal("missing topology result", err)
		}
		return graph
	}
	if initial := read(); !initial.Managed || len(initial.Sources) != 2 || initial.Sources[1].Registered || initial.Sources[0].Links == nil {
		t.Fatal("unregistered collector did not get an explicit empty list")
	}
	paired := syntheticWriter{agent: f.cfg.AgentID, ns: f.cfg.Namespace, digest: f.cfg.AgentDigest}
	_, batch := collectorSample(paired.ns, paired.agent, "100.64.0.4", "shared", protocol.PathTypeDirectIPv4, now)
	batch.Node.Peers[0].PeerNodeID = f.cfg.Namespace.ServerNodeID
	if err := paired.publish(ctx, f, batch); err != nil {
		t.Fatal(err)
	}
	_, second := collectorSample(w.ns, w.agent, "100.64.0.5", "shared", protocol.PathTypePeerRelay, now.Add(-20*time.Second))
	if err := w.publish(ctx, f, second); err != nil {
		t.Fatal(err)
	}
	graph := read()
	visible := f.request(t, b, events, nil, 200)
	var all networkTopology
	if err := json.Unmarshal(visible.Body.Bytes(), &all); err != nil || len(all.Sources) != 2 || all.Sources[0].Events != nil || all.Sources[1].Events != nil || strings.Contains(visible.Body.String(), pending.agent) {
		t.Fatal("unapproved source or made-up Lite history", err)
	}
	if len(graph.Sources) != 2 || graph.Sources[0].Primary || graph.Sources[0].AgentID != f.cfg.AgentID || graph.Sources[1].AgentID != w.agent ||
		len(graph.Sources[0].Links) != 2 || len(graph.Sources[1].Links) != 2 || !graph.Sources[0].Links[0].ObserverServer ||
		graph.Sources[0].Links[1].Path != protocol.PathTypeDirectIPv4 || graph.Sources[1].Links[1].Path != protocol.PathTypePeerRelay {
		t.Fatal("missing shared target or wrong direction")
	}
	api := &dashboardAPI{cfg: f.cfg, db: f.db, now: func() time.Time { return now.Add(40 * time.Second) }}
	aged, err := api.topology(ctx)
	if err != nil || aged.Sources[0].Links[1].Path != protocol.PathTypeDirectIPv4 ||
		aged.Sources[1].Links[1].ObservedAt != nil || aged.Sources[1].Links[1].Activity != protocol.ActivityUnknown {
		t.Fatal("different sample ages conflated", err)
	}
	calls := 0
	api.now = func() time.Time {
		calls++
		if calls == 2 {
			if err := f.cfg.Collectors.Decide(ctx, w.agent, "revoke", now); err != nil {
				t.Fatal(err)
			}
		}
		return now
	}
	if view, err := api.topology(ctx); !errors.Is(err, storage.ErrConflict) || len(view.Sources) != 0 {
		t.Fatal("revocation during the read was not detected")
	}
	if len(read().Sources) != 1 {
		t.Fatal("removed source still visible")
	}
	if strings.Contains(f.request(t, b, events, nil, 200).Body.String(), w.agent) {
		t.Fatal("revoked history still visible")
	}
	api.cfg.Collectors = nil
	if view, err := api.topology(ctx); err != nil || view.Managed || len(view.Sources) != 1 || view.Sources[0].Primary || view.Sources[0].AgentID != f.cfg.AgentID || len(view.Sources[0].Links) != 2 {
		t.Fatal("single collector read failed", err)
	}
}
