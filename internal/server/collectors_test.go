package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	rosterPath  = "/api/v1/collectors"
	approvePath = webPrefix + "collectors/approve"
	revokePath  = webPrefix + "collectors/revoke"
)

func collectorFixture(t *testing.T, secure bool) (*webTest, *browserTest) {
	t.Helper()
	f := makeWebTest(t, secure)
	access, err := storage.OpenCollectorAccess(t.Context(), filepath.Join(t.TempDir(), "collectors.sqlite"), WebScope(f.cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	})
	f.cfg.Collectors = access
	f.cfg.ServerIP = "100.64.0.2"
	old := f.cfg.WhoIs
	f.cfg.WhoIs = func(ctx context.Context, remote string) (string, error) {
		switch remote {
		case "100.64.0.5:1234":
			return "second", nil
		case "100.64.0.6:1234":
			return "third", nil
		case "100.64.0.2:1234":
			return "observer", nil
		}
		return old(ctx, remote)
	}
	f.restart(t)
	b := new(browserTest)
	f.session(t, b, "waiting")
	if err := f.accounts.AuthorizeBrowser(t.Context(), b.session.Fingerprint, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.session(t, b, "setup")
	w := f.request(t, b, webPrefix+"setup", mustJSON(t, passwordForm{"owner", rand.Text()}), 200)
	b.cookie = w.Result().Cookies()[0]
	f.session(t, b, "authenticated")
	return f, b
}

func machinePeer(address, token string) func(*http.Request) {
	return func(r *http.Request) {
		r.RemoteAddr = address + ":1234"
		r.Header.Del("Origin")
		r.Header.Del("X-CSRF-Token")
		r.Header.Del("X-Observer-Web")
		r.Header.Del("Cookie")
		r.Header.Set("X-Forwarded-For", "100.64.0.5")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}
}

func collectorToken() string {
	d := sha256.Sum256([]byte(rand.Text()))
	return hex.EncodeToString(d[:])
}

func collectorSample(ns protocol.NamespaceBinding, agent, ip, peer string, path protocol.PathType, at time.Time) (protocol.Registration, protocol.TelemetryBatch) {
	binding := protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: ns.TailnetID, NodeID: ns.LocalNodeID, TailnetIPv4: ip}
	reg := protocol.Registration{SchemaVersion: 1, AgentID: agent, InstanceID: ns.InstanceID, Binding: binding, TargetNamespaceKey: ns.Key()}
	caps := protocol.Capabilities{CanReadPathKind: true}
	p := protocol.PeerLinkSample{PeerNodeID: peer, Activity: protocol.ActivityActive, Observed: true, PathType: path, Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, LastSeenAt: at}
	extra := protocol.PeerLinkSample{PeerNodeID: "visible", Activity: protocol.ActivityIdle, PathType: protocol.PathTypeUnknown, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown}
	b := protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "sample", BootID: "boot", SentAt: at, TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: agent, InstanceID: ns.InstanceID, SessionID: "same-session", Sequence: 1},
		Node: protocol.NodeSnapshot{Binding: binding, Hostname: "duplicate-name", AgentMode: protocol.AgentModeLite, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, ProbeMode: protocol.ProbeModePassive, Capabilities: caps,
			Peers: []protocol.PeerLinkSample{extra, p}, LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: ns.LocalNodeID, SnapshotID: "sample", BootID: "boot", CapturedAt: at, TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty, Capabilities: caps, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}}
	return reg, b
}

func TestCollectorAccessBoundaries(t *testing.T) {
	f, b := collectorFixture(t, false)
	token := collectorToken()
	agent, ns := ingest.CollectorIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)))
	challenge := collectorToken()
	verify := rosterPath + "/verify"
	request := rosterPath + "/request"
	body := mustJSON(t, map[string]string{"value": ns.Key()})
	decision := mustJSON(t, map[string]string{"agent_id": agent})
	from := machinePeer("100.64.0.5", token)
	anon := machinePeer("100.64.0.5", "")
	reader := machinePeer("100.64.0.3", f.reader)
	for _, ip := range []string{"100.64.0.2", "100.64.0.3", "100.64.0.7", "127.0.0.1"} {
		f.request(t, b, verify, body, 403, machinePeer(ip, ""))
		f.request(t, b, request, body, 403, machinePeer(ip, token))
	}
	// An existing writer can verify its own target, but cannot request a
	// grant using the binding derived for "second", even with that key.
	f.request(t, b, verify, body, 200, machinePeer("100.64.0.4", ""))
	f.request(t, b, request, body, 403, machinePeer("100.64.0.4", token))
	f.request(t, b, verify, body, 401, from)
	f.request(t, b, request, body, 401, anon)
	f.request(t, b, request, body, 403, machinePeer("100.64.0.6", token))
	f.request(t, b, request, body, 403, from, func(r *http.Request) { r.Header.Set("Origin", f.cfg.Namespace.ServerURL) })
	f.request(t, b, request, body, 403, from, func(r *http.Request) { r.Header.Set("Cookie", "test=value") })
	f.request(t, b, request, body, 401, from, func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+token) })
	f.request(t, b, request, body, 401, machinePeer("100.64.0.5", f.agent))
	f.request(t, b, request, body, 401, machinePeer("100.64.0.5", f.reader))
	f.request(t, b, request, []byte(`{"value":"x","node_id":"source"}`), 400, from)
	f.request(t, b, request, []byte(`{"value":"x","value":"`+ns.Key()+`"}`), 400, from)
	w := f.request(t, b, verify, mustJSON(t, map[string]string{"value": challenge}), 200, anon)
	var proof map[string]string
	if json.Unmarshal(w.Body.Bytes(), &proof) != nil || len(proof) != 1 || proof["proof"] != ingest.CollectorProof(ns, "second", challenge) {
		t.Fatal("wrong proof")
	}
	for range 2 {
		w := f.request(t, b, request, body, 200, from)
		if !strings.Contains(w.Body.String(), agent) || !strings.Contains(w.Body.String(), "pending") || strings.Contains(w.Body.String(), token) {
			t.Fatal("invalid enrollment")
		}
	}
	f.request(t, b, registerPath, []byte("{}"), 401, from)
	f.request(t, b, ingestPath, []byte("{}"), 401, from)
	f.request(t, b, rosterPath, nil, 401, from)
	f.request(t, b, webPrefix+"snapshot", nil, 403, anon)
	f.request(t, b, rosterPath+"/"+agent+"/links", nil, 404, reader)
	w = f.request(t, b, rosterPath, nil, 200, reader)
	if strings.Contains(w.Body.String(), agent) || strings.Contains(w.Body.String(), "tailnet_id") || strings.Contains(w.Body.String(), "pending") {
		t.Fatal("reader learned about approval data")
	}
	w = f.request(t, b, webPrefix+"snapshot", nil, 200)
	if !strings.Contains(w.Body.String(), agent) || !strings.Contains(w.Body.String(), "pending") || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), ns.Key()) {
		t.Fatal("missing or unsafe admin request data")
	}
	f.request(t, new(browserTest), approvePath, decision, 401)
	f.request(t, b, approvePath, decision, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	f.request(t, b, approvePath, decision, 403, func(r *http.Request) { r.Header.Add("Origin", f.cfg.Namespace.ServerURL) })
	f.request(t, b, approvePath, nil, 404)
	f.request(t, b, approvePath, []byte(`{"agent_id":"agent"}`), 400)
	f.request(t, b, approvePath, []byte(`{"agent_id":"other","agent_id":"`+agent+`"}`), 400)
	f.request(t, b, webPrefix+"collectors/deny", decision, 204)
	f.request(t, b, approvePath, decision, 403)
	f.request(t, b, request, body, 403, from)
	bad := f.cfg
	bad.Namespace.InstanceID = "changed"
	if _, err := NewPrivateHandler(f.db, bad); err == nil {
		t.Fatal("mismatched collector scope")
	}
}

type revokeOnRead struct {
	io.ReadCloser
	before func()
}

func (r *revokeOnRead) Read(p []byte) (int, error) {
	if r.before != nil {
		r.before()
		r.before = nil
	}
	return r.ReadCloser.Read(p)
}

func TestCollectorDirectionsAndRevocation(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, b := collectorFixture(t, secure)
			ns := f.cfg.Namespace
			token := collectorToken()
			agent, other := ingest.CollectorIdentity(ns, "second", sha256.Sum256([]byte(token)))
			request := mustJSON(t, map[string]string{"value": other.Key()})
			decision := mustJSON(t, map[string]string{"agent_id": agent})
			reader := machinePeer("100.64.0.3", f.reader)
			primary := machinePeer("100.64.0.4", f.agent)
			writer := machinePeer("100.64.0.5", token)
			scope := rosterPath + "/" + agent
			web := webPrefix + "collectors/" + agent
			f.request(t, b, rosterPath+"/request", request, 200, writer)
			f.request(t, b, approvePath, decision, 204)
			if w := f.request(t, b, rosterPath+"/request", request, 200, writer); !strings.Contains(w.Body.String(), "active") {
				t.Fatal("approval not visible")
			}
			load := func(path string) dashboardView {
				t.Helper()
				w := f.request(t, b, path, nil, 200)
				var v dashboardView
				if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Roster == nil || len(v.Roster.Pending) > 0 || strings.Contains(w.Body.String(), token) {
					t.Fatal("invalid roster")
				}
				return v
			}
			if v := load(web + "/snapshot"); v.Collector != nil || len(v.Roster.Sources) != 2 || v.Roster.Sources[1].Registered {
				t.Fatal("invented sample before registration")
			}
			at := time.Now().UTC().Add(-3 * time.Second)
			reg1, batch1 := collectorSample(ns, f.cfg.AgentID, "100.64.0.4", "second", protocol.PathTypeDirectIPv4, at)
			reg2, batch2 := collectorSample(other, agent, "100.64.0.5", "source", protocol.PathTypePeerRelay, at.Add(-20*time.Second))
			f.request(t, b, registerPath, mustJSON(t, reg1), 204, primary)
			f.request(t, b, registerPath, mustJSON(t, reg1), 409, writer)
			f.request(t, b, registerPath, mustJSON(t, reg2), 401, machinePeer("100.64.0.6", token))
			spoof := reg2
			spoof.Binding.TailnetIPv4 = "100.64.0.4"
			f.request(t, b, registerPath, mustJSON(t, spoof), 409, writer)
			f.request(t, b, registerPath, mustJSON(t, reg2), 204, writer)
			f.request(t, b, ingestPath, mustJSON(t, batch1), 200, primary)
			f.request(t, b, ingestPath, mustJSON(t, batch1), 409, writer)
			if v := load(webPrefix + "snapshot"); v.Links[1].Reverse != nil {
				t.Fatal("mirrored one-sided evidence")
			}
			for range 2 {
				f.request(t, b, ingestPath, mustJSON(t, batch2), 200, writer)
			}
			ft := load(webPrefix + "snapshot")
			rt := load(web + "/snapshot")
			for _, v := range []dashboardView{ft, rt} {
				if len(v.Roster.Sources) != 2 || !v.Roster.Sources[1].Registered || len(v.Links) != 2 || v.Links[0].Reverse != nil || v.Links[1].Reverse == nil ||
					v.Links[1].Reverse.Target != v.Collector.NodeID || v.Links[1].Reverse.Path == v.Links[1].Path {
					t.Fatal("directions collapsed")
				}
			}
			if ft.Links[1].Path != "direct_ipv4" || rt.Links[1].Path != "peer_relay" || ft.Links[1].Reverse.Path != rt.Links[1].Path {
				t.Fatal("wrong reverse path")
			}
			when := *rt.Collector.FreshUntil
			aged, err := sourceSnapshot(t.Context(), f.db, f.cfg, "", func() time.Time { return when }, true)
			if err != nil || aged.Links[1].Path != "direct_ipv4" || aged.Links[1].Reverse.Path != "unknown" || aged.Links[1].Reverse.ObservedAt != nil {
				t.Fatal("independent expiry lost")
			}
			f.request(t, b, scope+"/topology", nil, 401, writer)
			f.request(t, b, scope+"/links", nil, 403, machinePeer("100.64.0.5", f.reader))
			w := f.request(t, b, nodesPath, nil, 200, reader)
			var nodes []storage.Node
			if json.Unmarshal(w.Body.Bytes(), &nodes) != nil || len(nodes) != 1 || nodes[0].AgentID != f.cfg.AgentID {
				t.Fatal("legacy reader changed")
			}
			for _, path := range []string{scope + "/links", scope + "/topology"} {
				w := f.request(t, b, path, nil, 200, reader)
				var v CurrentLinks
				if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Source != "second" || len(v.Links) != 2 || v.Links[1].Target != "source" {
					t.Fatal("wrong selected source")
				}
			}
			for _, path := range []string{web + "/links/source/history", scope + "/links/source/history"} {
				var modifiers []func(*http.Request)
				if strings.HasPrefix(path, scope) {
					modifiers = append(modifiers, reader)
				}
				w := f.request(t, b, path, nil, 200, modifiers...)
				var h LinkHistory
				if json.Unmarshal(w.Body.Bytes(), &h) != nil || h.Source != "second" || h.Target != "source" || h.Samples != 1 {
					t.Fatalf("history mixed or duplicate: %s %s samples=%d", h.Source, h.Target, h.Samples)
				}
			}
			// Revoke while the sender is still streaming a valid body.
			f.request(t, b, ingestPath, mustJSON(t, batch2), 403, writer, func(r *http.Request) {
				r.Body = &revokeOnRead{r.Body, func() { f.request(t, b, revokePath, decision, 204) }}
			})
			f.request(t, b, ingestPath, mustJSON(t, batch2), 401, writer)
			f.request(t, b, scope+"/links", nil, 404, reader)
			f.request(t, b, web+"/snapshot", nil, 404)
			f.request(t, b, web+"/links/source/history", nil, 404)
			if v := load(webPrefix + "snapshot"); len(v.Roster.Sources) != 1 || v.Links[1].Reverse != nil || v.Links[1].Path != "direct_ipv4" {
				t.Fatal("revoked source remains or damaged primary")
			}
			if rows, err := f.db.Nodes(t.Context(), ns.TailnetID); err != nil || len(rows) != 2 {
				t.Fatal("audit data removed")
			}
		})
	}
}
