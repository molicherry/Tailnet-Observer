package server

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestEmbeddedFallbackScopeAndDuplicate(t *testing.T) {
	ctx := t.Context()
	f, b := collectorFixture(t, false)
	access := NewFallbackAccess(f.db, f.cfg)
	f.cfg.Fallback = access
	f.restart(t)
	e := testOrigin(false)
	set := access.enable(e.Host)
	defer access.disable(set)
	h := guardOrigin(e, access.batchOnly(set), false)
	token, g, err := ingest.IssueEmbedded(f.cfg.Namespace, f.cfg.ServerIP, "second")
	if err != nil {
		t.Fatal(err)
	}
	defer token.Clear()
	defer g.Bearer.Clear()
	writer := machinePeer("100.64.0.5", g.Bearer.Value())
	issue := mustJSON(t, map[string]string{"embedded_host": e.Host})
	hash := sha256.Sum256([]byte(g.Bearer.Value()))
	now := time.Now().UTC()
	if _, err := f.cfg.Collectors.RequestMode(ctx, f.cfg.Namespace, "second", hash, now, protocol.AgentModeEmbedded); err != nil {
		t.Fatal(err)
	}
	f.request(t, b, fallbackPath, issue, 401, writer)
	if err := f.cfg.Collectors.Decide(ctx, g.Agent, "approve", now); err != nil {
		t.Fatal(err)
	}
	f.request(t, b, fallbackPath, issue, 403, writer)
	reg, batch := collectorSample(g.Namespace, g.Agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, now)
	batch.Node.OS = "android"
	frame := testCoreFrame(protocol.PathTypeDERP, 1)
	frame.Revision = ingest.EmbeddedRevision
	frame.Dials = &full.DialCounts{Total: 9, Failed: 1}
	var cursor full.Cursor
	if err := cursor.Attach(&batch, frame); err != nil {
		t.Fatal(err)
	}
	f.request(t, b, registerPath, mustJSON(t, reg), 204, writer)
	f.request(t, b, fallbackPath, mustJSON(t, map[string]string{"host": e.Host}), 400, writer)
	f.request(t, b, fallbackPath, mustJSON(t, map[string]string{"embedded_host": "other.example.test"}), 403, writer)
	w := f.request(t, b, fallbackPath, issue, 200, writer)
	var grant ingest.FallbackGrant
	if json.Unmarshal(w.Body.Bytes(), &grant) != nil || grant.Agent != g.Agent || grant.Host != e.Host || grant.Namespace != g.Namespace.Key() || grant.Token == g.Bearer.Value() || len(grant.Token) != 64 {
		t.Fatal("invalid fallback binding")
	}
	use := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+grant.Token) }
	// The namespace is known only at the HTTP boundary. Even a structurally
	// valid probe must not use this deployment's server as its target.
	serverID := g.Namespace.ServerNodeID
	_, probe := collectorSample(g.Namespace, g.Agent, "100.64.0.5", serverID, protocol.PathTypeDirectIPv4, now)
	probe.Node.OS = "android"
	foreign := testCoreFrame(protocol.PathTypeDERP, 1)
	foreign.Revision, foreign.Dials = ingest.EmbeddedRevision, &full.DialCounts{}
	foreign.Peers = map[string]protocol.CorePeer{serverID: foreign.Peers["peer"]}
	var probeCursor full.Cursor
	if err := probeCursor.Attach(&probe, foreign); err != nil {
		t.Fatal(err)
	}
	probe.Node.ProbeMode = protocol.ProbeModeAdaptive
	probe.Node.Capabilities.CanRunActiveRTTProbe = true
	probe.Node.LatestDiagnostic.Capabilities = probe.Node.Capabilities
	k := probe.IdempotencyKey
	probe.Events = []protocol.Event{{
		SchemaVersion: probe.SchemaVersion, AgentID: k.AgentID, InstanceID: k.InstanceID, SessionID: k.SessionID, Sequence: k.Sequence,
		TailnetID: g.Namespace.TailnetID, SourceNodeID: g.Namespace.LocalNodeID, TargetNodeID: serverID, ObservedAt: now,
		CounterSourceID: foreign.Source, Event: protocol.EventProbeCompleted, Severity: protocol.SeverityInfo, Source: protocol.SourceProbed, Confidence: protocol.ConfidenceHigh,
		ReasonCode: ingest.ProbeReasonFocus, Attributes: map[string]string{"method": "disco", "outcome": "timeout", "attempt": "1", "hourly_session": "1", "path": string(protocol.PathTypeUnknown)},
	}}
	if !ingest.ValidBatchForChannel(&probe, g.Namespace.Channel) {
		t.Fatal("bad diagnostic fixture")
	}
	f.request(t, b, ingestPath, mustJSON(t, probe), 400, writer)
	originCall(t, h, e, ingestPath, mustJSON(t, probe), 400, use)
	data := mustJSON(t, batch)
	for _, path := range []string{registerPath, nodesPath, fallbackPath, rosterPath + "/embedded/verify", rosterPath + "/embedded/bootstrap", rosterPath + "/embedded/bootstrap-state"} {
		originCall(t, h, e, path, data, 404, use)
	}
	originCall(t, h, e, ingestPath, data, 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+g.Bearer.Value()) })
	originCall(t, h, e, ingestPath, data, 200, use)
	before, err := f.db.Nodes(ctx, g.Namespace.TailnetID)
	if err != nil || len(before) != 1 || before[0].ReceivedAt == nil {
		t.Fatal("missing public batch", err)
	}
	f.request(t, b, ingestPath, data, 200, writer)
	after, err := f.db.Nodes(ctx, g.Namespace.TailnetID)
	if err != nil || len(after) != 1 || after[0].ReceivedAt == nil || !after[0].ReceivedAt.Equal(*before[0].ReceivedAt) {
		t.Fatal("cross-channel double count", err)
	}
	if err := f.cfg.Collectors.Decide(ctx, g.Agent, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	originCall(t, h, e, ingestPath, data, 403, use)
}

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
