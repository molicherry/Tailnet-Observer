package server

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestEmbeddedPrivateProjection(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, b := collectorFixture(t, secure)
			token, g, err := ingest.IssueEmbedded(f.cfg.Namespace, f.cfg.ServerIP, "second")
			if err != nil {
				t.Fatal(err)
			}
			defer token.Clear()
			defer g.Bearer.Clear()
			agent, ns := g.Agent, g.Namespace
			anon := machinePeer("100.64.0.5", "")
			writer := machinePeer("100.64.0.5", g.Bearer.Value())
			challenge := collectorToken()
			proofPath := rosterPath + "/embedded/verify"
			v := mustJSON(t, map[string]string{"value": challenge})
			proof := f.request(t, b, proofPath, v, 200, anon)
			if !strings.Contains(proof.Body.String(), ingest.ProofForMode(ns, "second", challenge, protocol.AgentModeEmbedded)) || strings.Contains(proof.Body.String(), ingest.WriterProof(ns, "second", challenge, true)) {
				t.Fatal("mode proof")
			}
			f.request(t, b, proofPath, v, 401, writer)
			f.request(t, b, rosterPath+"/embedded/request", v, 404, writer)
			digest := sha256.Sum256([]byte(g.Bearer.Value()))
			state, err := f.cfg.Collectors.RequestMode(t.Context(), f.cfg.Namespace, "second", digest, time.Now(), protocol.AgentModeEmbedded)
			if err != nil || state != "pending" {
				t.Fatal("no pending grant", err)
			}
			decision := mustJSON(t, map[string]string{"agent_id": agent})
			at := time.Now().UTC().Add(-time.Second)
			reg, batch := collectorSample(ns, agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, at)
			batch.Node.OS = "android"
			frame := testCoreFrame(protocol.PathTypeDERP, 1)
			frame.Revision = ingest.EmbeddedRevision
			frame.Dials = &full.DialCounts{Total: 18, Failed: 3}
			var cursor full.Cursor
			if err := cursor.Attach(&batch, frame); err != nil {
				t.Fatal(err)
			}
			f.request(t, b, registerPath, mustJSON(t, reg), 401, writer)
			f.request(t, b, approvePath, decision, 204)
			f.request(t, b, registerPath, mustJSON(t, reg), 401, machinePeer("100.64.0.6", g.Bearer.Value()))
			f.request(t, b, registerPath, mustJSON(t, reg), 204, writer)
			for _, change := range []func(*protocol.NodeSnapshot){
				func(n *protocol.NodeSnapshot) { n.AgentMode = protocol.AgentModeFull },
				func(n *protocol.NodeSnapshot) { n.UpstreamCommit = ingest.FullRevision },
				func(n *protocol.NodeSnapshot) { n.Underlay.Records = []protocol.UnderlayRecord{{}} },
				func(n *protocol.NodeSnapshot) { n.Underlay.FailedDials = 19 },
				func(n *protocol.NodeSnapshot) { n.Underlay.SampledAt = at.Add(-time.Minute) },
				func(n *protocol.NodeSnapshot) { n.Underlay = nil },
			} {
				bad := batch
				copyDial := *batch.Node.Underlay
				bad.Node.Underlay = &copyDial
				change(&bad.Node)
				f.request(t, b, ingestPath, mustJSON(t, bad), 400, writer)
			}
			f.request(t, b, ingestPath, mustJSON(t, batch), 200, writer)
			web := webPrefix + "collectors/" + agent
			w := f.request(t, b, web+"/snapshot", nil, 200)
			var d dashboardView
			if json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Collector == nil || d.Collector.Mode != protocol.AgentModeEmbedded || d.Roster == nil || len(d.Roster.Sources) != 2 || d.Roster.Sources[1].Mode != protocol.AgentModeEmbedded || len(d.Links) != 2 || !d.Links[1].Core || d.Links[1].Path != protocol.PathTypeDERP {
				t.Fatal("missing embedded view")
			}
			if u := d.Collector.Underlay; u == nil || u.Failed != 3 || u.Total != 18 || !u.SampledAt.Equal(at) {
				t.Fatal("invalid aggregate")
			}
			for _, private := range []string{token.Value(), g.Bearer.Value(), testCoreID, "same-session", "records", "err_summary"} {
				if strings.Contains(w.Body.String(), private) {
					t.Fatal("unsafe projection")
				}
			}
			stale, err := sourceSnapshot(t.Context(), f.db, f.cfg, agent, func() time.Time { return at.Add(3 * time.Minute) }, false)
			if err != nil || stale.Collector == nil || stale.Collector.Underlay != nil || stale.Links[1].Path != protocol.PathTypeUnknown {
				t.Fatal("stale layer retained")
			}
			public := f.cfg
			public.liteOnly = true
			active, pending, err := sources(t.Context(), public, time.Now())
			if err != nil || len(active) != 1 || len(pending) != 0 {
				t.Fatal("embedded visible to public origin")
			}
			f.request(t, b, revokePath, decision, 204)
			f.request(t, b, registerPath, mustJSON(t, reg), 401, writer)
			f.request(t, b, web+"/snapshot", nil, 404)
		})
	}
}
