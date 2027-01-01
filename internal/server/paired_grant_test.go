package server

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/alerts"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestRemovePairedLiteAndLastGrant(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, b := collectorFixture(t, secure)
			ctx, at := t.Context(), time.Now().UTC().Add(-time.Second)
			ns, old := f.cfg.Namespace, f.cfg.AgentID
			writer, reader := machinePeer("100.64.0.4", f.agent), machinePeer("100.64.0.3", f.reader)
			reg, batch := collectorSample(ns, old, "100.64.0.4", "other", protocol.PathTypeDirectIPv4, at)
			f.request(t, b, registerPath, mustJSON(t, reg), 204, writer)
			f.request(t, b, ingestPath, mustJSON(t, batch), 200, writer)
			decision := func(agent string) []byte {
				return mustJSON(t, map[string]string{"agent_id": agent})
			}
			snapshot := func() dashboardView {
				t.Helper()
				body := f.request(t, b, webPrefix+"snapshot", nil, 200).Body
				var v dashboardView
				if json.Unmarshal(body.Bytes(), &v) != nil || v.Roster == nil || v.Roster.Sources == nil || v.Roster.Target == nil ||
					v.Links == nil || v.ServerTime.IsZero() || strings.Contains(body.String(), `"primary"`) {
					t.Fatal("invalid managed dashboard")
				}
				return v
			}
			fullKey := collectorToken()
			full, fullNS := ingest.WriterIdentity(ns, ns.LocalNodeID, sha256.Sum256([]byte(fullKey)), true)
			fullWriter := machinePeer("100.64.0.4", fullKey)
			f.request(t, b, rosterPath+"/full/request", mustJSON(t, map[string]string{"value": fullNS.Key()}), 200, fullWriter)
			f.request(t, b, approvePath, decision(full), 204)
			if v := snapshot(); len(v.Roster.Sources) != 2 {
				t.Fatal("missing coexisting grants")
			}
			f.request(t, b, revokePath, decision(old), 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
			f.request(t, b, revokePath, decision("unknown"), 400)
			f.request(t, b, ingestPath, mustJSON(t, batch), 403, writer, func(r *http.Request) {
				r.Body = &revokeOnRead{r.Body, func() { f.request(t, b, revokePath, decision(old), 204) }}
			})
			f.request(t, b, registerPath, mustJSON(t, reg), 403, writer)
			f.request(t, b, ingestPath, mustJSON(t, batch), 403, writer)
			f.request(t, b, revokePath, decision(old), 403)
			f.request(t, b, rosterPath, nil, 200, reader)
			for _, path := range []string{nodesPath, "/api/v1/links", "/api/v1/topology", "/api/v1/links/other/history", rosterPath + "/" + old + "/links"} {
				f.request(t, b, path, nil, 404, reader)
			}
			for _, path := range []string{"receipts", "links/other/history", "collectors/" + old + "/snapshot", "collectors/" + old + "/receipts", "collectors/" + old + "/links/other/history"} {
				f.request(t, b, webPrefix+path, nil, 404)
			}
			fullReg, _ := collectorSample(fullNS, full, "100.64.0.4", "other", protocol.PathTypeDirectIPv4, at)
			f.request(t, b, registerPath, mustJSON(t, fullReg), 204, fullWriter)
			if v := snapshot(); len(v.Roster.Sources) != 1 || v.Collector == nil || v.Collector.AgentID != full || v.Collector.Mode != protocol.AgentModeFull {
				t.Fatal("the remaining Full writer was lost")
			}
			f.request(t, b, revokePath, decision(full), 204)
			if v := snapshot(); len(v.Roster.Sources) != 0 || v.Collector != nil || len(v.Links) != 0 {
				t.Fatal("stale data after final removal")
			}
			for _, path := range []string{"topology", "events"} {
				var v networkTopology
				body := f.request(t, b, webPrefix+path, nil, 200).Body
				if json.Unmarshal(body.Bytes(), &v) != nil || !v.Managed || v.Sources == nil || len(v.Sources) != 0 || v.ServerTime.IsZero() {
					t.Fatal("expected an empty managed projection")
				}
			}
			if got := f.request(t, b, rosterPath, nil, 200, reader); !strings.Contains(got.Body.String(), `"sources":[]`) {
				t.Fatal("reader lost its paired access")
			}
			center := AlertCenter{cfg: f.cfg, db: f.db}
			if scan, err := center.scan(ctx, &alerts.State{}, at, true); err != nil || len(scan.writers) > 0 || len(scan.checks) > 0 {
				t.Fatal("empty alert scan failed", err)
			}
			if rows, err := f.db.Nodes(ctx, ns.TailnetID); err != nil || len(rows) != 2 {
				t.Fatal("removal erased history", err)
			}
			// A new key must go through approval, even on the paired device.
			token := collectorToken()
			lite, liteNS := ingest.CollectorIdentity(ns, ns.LocalNodeID, sha256.Sum256([]byte(token)))
			liteWriter := machinePeer("100.64.0.4", token)
			f.request(t, b, rosterPath+"/verify", mustJSON(t, map[string]string{"value": collectorToken()}), 200, machinePeer("100.64.0.4", ""))
			f.request(t, b, rosterPath+"/request", mustJSON(t, map[string]string{"value": liteNS.Key()}), 200, liteWriter)
			if v := snapshot(); len(v.Roster.Pending) != 1 || len(v.Roster.Sources) != 0 {
				t.Fatal("empty roster cannot administer requests")
			}
			f.request(t, b, approvePath, decision(lite), 204)
			if v := snapshot(); len(v.Roster.Sources) != 1 || v.Roster.Sources[0].AgentID != lite || v.Collector != nil {
				t.Fatal("new writer inherited an old snapshot")
			}
			f.restart(t)
			f.request(t, b, ingestPath, mustJSON(t, batch), 403, writer)
			f.request(t, b, rosterPath, nil, 200, reader)
		})
	}
}

func TestReplacePairedLiteFromDashboard(t *testing.T) {
	f, b := collectorFixture(t, false)
	next := requestSyntheticWriter(t, f, f.cfg.Namespace.LocalNodeID, time.Now())
	f.request(t, b, approvePath, mustJSON(t, map[string]string{"agent_id": next.agent}), 409)
	body := mustJSON(t, map[string]string{"agent_id": next.agent, "previous_agent_id": f.cfg.AgentID, "node_id": f.cfg.Namespace.LocalNodeID})
	f.request(t, b, replacePath, body, 204)
	f.request(t, b, replacePath, body, 409)
	f.request(t, b, ingestPath, []byte("{}"), 403, machinePeer("100.64.0.4", f.agent))
	f.request(t, b, webPrefix+"collectors/"+next.agent+"/snapshot", nil, 200)
}

func TestInitialViewPrefersCurrentDataAndHonorsExplicitSelection(t *testing.T) {
	f, b := collectorFixture(t, false)
	now := time.Now().UTC()
	old := syntheticWriter{agent: f.cfg.AgentID, ns: f.cfg.Namespace, digest: f.cfg.AgentDigest}
	next := requestSyntheticWriter(t, f, "second", now)
	if err := f.cfg.Collectors.Decide(t.Context(), next.agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	for i, item := range []syntheticWriter{old, next} {
		at := now.Add(-time.Second)
		if i == 0 {
			at = now.Add(-3 * time.Hour)
		}
		_, batch := collectorSample(item.ns, item.agent, []string{"100.64.0.4", "100.64.0.5"}[i], "other", protocol.PathTypeDirectIPv4, at)
		if err := item.publish(t.Context(), f, batch); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]string{
		"snapshot":                               next.agent,
		"collectors/" + old.agent + "/snapshot":  old.agent,
		"collectors/" + next.agent + "/snapshot": next.agent,
	} {
		var v dashboardView
		if err := json.Unmarshal(f.request(t, b, webPrefix+path, nil, 200).Body.Bytes(), &v); err != nil ||
			v.Collector == nil || v.Collector.AgentID != want || len(v.Links) != 2 || len(v.Roster.Sources) != 2 {
			t.Fatal("selected view or grant set changed", path, err)
		}
	}
}
