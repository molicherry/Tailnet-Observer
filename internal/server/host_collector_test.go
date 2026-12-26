package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func hostFixture(t *testing.T, secure bool, capture HostCapture) *webTest {
	t.Helper()
	f := makeWebTest(t, secure)
	db, err := storage.OpenCollectorAccess(t.Context(), filepath.Join(t.TempDir(), "collectors.sqlite"), WebScope(f.cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f.cfg.Collectors = db
	f.cfg.HostServer = true
	f.cfg.ServerIP = "100.64.0.2"
	f.cfg.HostCollector = NewHostCollector(capture)
	old := f.cfg.WhoIs
	f.cfg.WhoIs = func(ctx context.Context, addr string) (string, error) {
		if addr == "100.64.0.2:1234" {
			return "observer", nil
		}
		return old(ctx, addr)
	}
	f.restart(t)
	return f
}

func sampleHost(ctx context.Context, agent string, ns protocol.NamespaceBinding) (*protocol.TelemetryBatch, error) {
	_, b := collectorSample(ns, agent, "100.64.0.2", "source", protocol.PathTypeDirectIPv4, time.Now().UTC())
	b.Node.OS = "linux"
	return &b, ctx.Err()
}

func TestHostDashboardRole(t *testing.T) {
	f := hostFixture(t, false, sampleHost)
	const route = webPrefix + "host-collector"
	pw, secret := rand.Text(), rand.Text()
	admin := signInAs(t, f, "owner", pw, true)
	f.request(t, admin, webPrefix+"accounts", mustJSON(t, accountChange{"create", "staff", pw, secret}), 204)
	viewer := signInAs(t, f, "staff", secret, false)
	f.request(t, viewer, route, nil, 403)
	f.request(t, viewer, route, mustJSON(t, map[string]string{"mode": "agent-lite", "current_password": pw}), 403)
}

func TestHostDashboardPrivateGrant(t *testing.T) {
	ctx := t.Context()
	const route = webPrefix + "host-collector"
	for _, secure := range []bool{false, true} {
		var calls atomic.Int32
		f := hostFixture(t, secure, func(c context.Context, agent string, ns protocol.NamespaceBinding) (*protocol.TelemetryBatch, error) {
			calls.Add(1)
			return sampleHost(c, agent, ns)
		})
		pw := rand.Text()
		admin := signInAs(t, f, "owner", pw, true)
		status := func(want string) hostStatus {
			t.Helper()
			resp := f.request(t, admin, route, nil, 200)
			var v hostStatus
			if json.Unmarshal(resp.Body.Bytes(), &v) != nil || v.State != want {
				t.Fatalf("wanted %s, got %s", want, v.State)
			}
			return v
		}
		h := f.cfg.HostCollector
		if err := h.sample(ctx, f.cfg, f.db, 15); err != nil || calls.Load() != 0 {
			t.Fatal("unsolicited capture")
		}
		status("off")
		post := func(pass, mode string) []byte {
			return mustJSON(t, map[string]string{"mode": mode, "current_password": pass})
		}
		form := post(pw, "agent-lite")
		f.request(t, admin, route, form, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
		f.request(t, admin, route, form, 403, func(r *http.Request) { r.Header.Del("Origin") })
		f.request(t, admin, route, post(pw, "agent-embedded"), 400)
		f.request(t, admin, route, post(rand.Text(), "agent-lite"), 422)
		f.request(t, admin, route, form, 202)
		f.request(t, admin, route, post(pw, "agent-full"), 409)
		g := status("starting")
		if g.LastSample != nil || calls.Load() != 0 {
			t.Fatal("invented capture")
		}
		for _, path := range []string{registerPath, ingestPath, rosterPath + "/request"} {
			body := mustJSON(t, map[string]string{"value": f.cfg.Namespace.Key()})
			f.request(t, admin, path, body, 403, machinePeer("100.64.0.2", collectorToken()))
		}
		if err := h.sample(ctx, f.cfg, f.db, 15); err != nil {
			t.Fatal(err)
		}
		if v := status("collecting"); v.Agent != g.Agent || v.LastSample == nil || v.Mode != protocol.AgentModeLite {
			t.Fatal("unconfirmed receipt")
		}
		for _, support := range []bool{false, true} {
			read := f.request(t, admin, rosterPath, nil, 200, func(r *http.Request) {
				machinePeer("100.64.0.3", f.reader)(r)
				if support {
					r.Header.Set("X-Observer-Host-Sources", "1")
				}
			})
			var roster CollectorRoster
			if err := json.Unmarshal(read.Body.Bytes(), &roster); err != nil || len(roster.Sources) != map[bool]int{false: 1, true: 2}[support] ||
				roster.ServerVersion != "" || support && (!roster.Sources[1].Local || roster.Sources[1].ClientVersion != "") {
				t.Fatal("reader projection incompatibility")
			}
		}
		network := f.request(t, admin, webPrefix+"topology", nil, 200)
		var graph networkTopology
		if json.Unmarshal(network.Body.Bytes(), &graph) != nil || len(graph.Sources) != 2 || graph.Sources[1].Reports != nil ||
			len(graph.Sources[1].Usage) != 1 || graph.Sources[1].Usage[0].Purpose != "mixed" {
			t.Fatal("host treated as remote or business")
		}
		resp := f.request(t, admin, webPrefix+"collectors/"+g.Agent+"/snapshot", nil, 200)
		var view dashboardView
		if err := json.Unmarshal(resp.Body.Bytes(), &view); err != nil || view.Collector == nil || view.Roster == nil || len(view.Roster.Sources) != 2 ||
			view.Roster.ServerVersion != buildversion.Current || view.Roster.Sources[1].ClientVersion != buildversion.Current ||
			!view.Roster.Sources[1].Local || view.Roster.Sources[1].SampleSeconds != 15 {
			t.Fatalf("local roster missing: %v", err)
		}
		f.request(t, admin, revokePath, mustJSON(t, map[string]string{"agent_id": g.Agent}), 204)
		status("off")
		if err := h.sample(ctx, f.cfg, f.db, 15); err != nil || calls.Load() != 1 {
			t.Fatal("revoked grant still sampling")
		}
		nodes, err := f.db.Nodes(ctx, f.cfg.Namespace.TailnetID)
		if err != nil || len(nodes) != 1 {
			t.Fatal("history lost")
		}
	}
}

func TestHostRevokedDuringCapture(t *testing.T) {
	ctx := t.Context()
	start, release := make(chan struct{}), make(chan struct{})
	f := hostFixture(t, false, func(c context.Context, agent string, ns protocol.NamespaceBinding) (*protocol.TelemetryBatch, error) {
		close(start)
		select {
		case <-release:
			return sampleHost(c, agent, ns)
		case <-c.Done():
			return nil, c.Err()
		}
	})
	if err := f.cfg.Collectors.EnableHost(ctx, f.cfg.Namespace, protocol.AgentModeLite, time.Now()); err != nil {
		t.Fatal(err)
	}
	w, err := f.cfg.Collectors.Host(ctx, f.cfg.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.cfg.HostCollector.sample(ctx, f.cfg, f.db, 30) }()
	select {
	case <-start:
	case <-time.After(3 * time.Second):
		t.Fatal("sample not started")
	}
	if err := f.cfg.Collectors.Decide(ctx, w.Agent, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; !errors.Is(err, storage.ErrCollectorDenied) {
		t.Fatal("inflight write not rejected", err)
	}
	if nodes, err := f.db.Nodes(ctx, f.cfg.Namespace.TailnetID); err != nil || len(nodes) != 0 {
		t.Fatal("persisted unapproved sample")
	}
}

func TestHostRejectInvalidOrUnavailable(t *testing.T) {
	ctx := t.Context()
	f := hostFixture(t, false, func(ctx context.Context, agent string, ns protocol.NamespaceBinding) (*protocol.TelemetryBatch, error) {
		b, err := sampleHost(ctx, agent, ns)
		b.Node.Binding.TailnetIPv4 = "100.64.0.11"
		return b, err
	})
	if err := f.cfg.Collectors.EnableHost(ctx, f.cfg.Namespace, protocol.AgentModeLite, time.Now()); err != nil {
		t.Fatal(err)
	}
	w, err := f.cfg.Collectors.Host(ctx, f.cfg.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	h := f.cfg.HostCollector
	if err := h.sample(ctx, f.cfg, f.db, 10); !errors.Is(err, storage.ErrInvalid) || h.status(w, time.Now()).State != "unavailable" {
		t.Fatal("wrong IP accepted", err)
	}
	f.cfg.HostServer = false
	if _, err := NewPrivateHandler(f.db, f.cfg); err == nil {
		t.Fatal("host capture on standalone")
	}
}
