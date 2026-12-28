package server

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const testCoreID = "mc-0123456789abcdef0123456789abcdef"

func TestReverseSelectionRequiresMatchingCore(t *testing.T) {
	now := time.Now().UTC()
	view := func(id string, full bool) pathEvidence {
		at, until := now.Add(-time.Second), now.Add(time.Second)
		l := dashboardLink{Target: "target", Core: full, ObservedAt: &at, PathUntil: &until, Path: protocol.PathTypeDirectIPv4,
			Confidence: protocol.ConfidenceMedium, Source: protocol.SourceObserved, Activity: protocol.ActivityActive}
		mode := protocol.AgentModeLite
		if full {
			at = now.Add(-5 * time.Second)
			l.Path, l.Confidence, mode = protocol.PathTypeDERP, protocol.ConfidenceHigh, protocol.AgentModeFull
		}
		return pathEvidence{link: l, binding: diagnostics.Binding{
			Direction: diagnostics.Direction{Tailnet: "lab", Node: "source", Core: testCoreID, Peer: "target"},
			Session:   diagnostics.Session{Agent: id, Instance: id, ID: "session"}, Mode: mode}}
	}
	full, lite := view("full", true), view("lite", false)
	for _, same := range []bool{true, false} {
		if !same {
			lite.binding.Core = ""
		}
		for _, order := range [][]pathEvidence{{full, lite}, {lite, full}} {
			got := reverseLink(order, now)
			if got.Core != same || got.Selection == nil || got.Selection.Comparable != same ||
				(same && got.Selection.Preferred != "full") || (!same && got.Selection.Preferred != "") {
				t.Fatalf("same core %t: %+v", same, got.Selection)
			}
		}
	}
}

func testCoreFrame(kind protocol.PathType, n uint64) full.Frame {
	paths := make(map[protocol.PathType]protocol.PathCounters)
	for _, path := range protocol.CorePaths() {
		paths[path] = protocol.PathCounters{}
	}
	paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: 1<<60 + 300*n, TxPackets: 3 * n}
	paths[protocol.PathTypeDERP] = protocol.PathCounters{RxBytes: 200 * n, RxPackets: n}
	return full.Frame{Self: "second", Revision: ingest.FullRevision, Source: testCoreID,
		Peers: map[string]protocol.CorePeer{"peer": {Generation: 1, Selected: kind, Paths: paths}}}
}

func TestFullPrivateEndToEnd(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, b := collectorFixture(t, secure)
			token := collectorToken()
			agent, ns := ingest.WriterIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)), true)
			writer := machinePeer("100.64.0.5", token)
			reader := machinePeer("100.64.0.3", f.reader)
			request := mustJSON(t, map[string]string{"value": ns.Key()})
			decision := mustJSON(t, map[string]string{"agent_id": agent})
			const enroll = rosterPath + "/full"
			challenge := collectorToken()
			proof := f.request(t, b, enroll+"/verify", mustJSON(t, map[string]string{"value": challenge}), 200, machinePeer("100.64.0.5", ""))
			if !strings.Contains(proof.Body.String(), ingest.WriterProof(ns, "second", challenge, true)) ||
				strings.Contains(proof.Body.String(), ingest.CollectorProof(ns, "second", challenge)) {
				t.Fatal("mode proof")
			}
			f.request(t, b, rosterPath+"/request", request, 403, writer)
			f.request(t, b, enroll+"/request", request, 200, writer)
			at := time.Now().UTC().Add(-63 * time.Second)
			reg, _ := collectorSample(ns, agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, at)
			f.request(t, b, registerPath, mustJSON(t, reg), 401, writer)
			f.request(t, b, approvePath, decision, 204)
			f.request(t, b, registerPath, mustJSON(t, reg), 204, writer)
			f.request(t, b, rosterPath, nil, 401, writer)
			cursor := full.Cursor{IncludePassive: true, IncludeRelays: true}
			makeBatch := func(i int, seq uint64, frame full.Frame) protocol.TelemetryBatch {
				t.Helper()
				_, bat := collectorSample(ns, agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, at.Add(time.Duration(i)*30*time.Second))
				bat.BatchID = "frame-" + strconv.Itoa(i)
				bat.Node.LatestDiagnostic.SnapshotID = bat.BatchID
				bat.Node.LatestDiagnostic.MonotonicOffsetNS = int64(time.Duration(i+1) * 30 * time.Second)
				bat.IdempotencyKey.Sequence = seq
				bat.Node.OS = "linux"
				read := full.Reading{Received: uint64(99 * i), Missing: uint64(i), Path: protocol.PathTypeUnknown}
				if i > 0 {
					read.Pongs = 2
					read.Path = protocol.PathTypeDirectIPv4
					read.RTTUS = []uint32{18000, 11000}
				}
				frame.Quality = map[string]full.Reading{"peer": read}
				if err := cursor.Attach(&bat, frame); err != nil {
					t.Fatal(err)
				}
				return bat
			}
			base := makeBatch(0, 1, testCoreFrame(protocol.PathTypeDirectIPv4, 1))
			frame := testCoreFrame(protocol.PathTypeDERP, 2)
			frame.Cursor = 2
			frame.Events = []full.Change{
				{Peer: "peer", Sequence: 1, At: at.Add(24 * time.Second), AgeNS: int64(6 * time.Second), Previous: protocol.PathTypeDirectIPv4, Current: protocol.PathTypePeerRelay},
				{Peer: "peer", Sequence: 2, At: at.Add(25 * time.Second), AgeNS: int64(5 * time.Second), Previous: protocol.PathTypePeerRelay, Current: protocol.PathTypeDERP},
			}
			frame.Events[0].CurrentRelay = "test-hop"
			frame.Events[1].PreviousRelay, frame.Events[1].CurrentRelay = "test-hop", "lab/2a"
			middle := makeBatch(1, 2, frame)
			frame = testCoreFrame(protocol.PathTypeDERP, 3)
			peer := frame.Peers["peer"]
			peer.RelayName = "lab/2b"
			frame.Peers["peer"] = peer
			frame.Cursor = 2
			last := makeBatch(2, 4, frame)
			if middle.IdempotencyKey.Sequence != 3 || len(middle.Events) != 2 {
				t.Fatal("event sequence range")
			}
			web := webPrefix + "collectors/" + agent
			load := func() LinkHistory {
				t.Helper()
				w := f.request(t, b, web+"/links/peer/history", nil, 200)
				var h LinkHistory
				if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil || h.Traffic == nil || strings.Contains(w.Body.String(), testCoreID) ||
					strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "same-session") {
					t.Fatalf("unsafe/missing history: %v", err)
				}
				return h
			}
			push := func(bat protocol.TelemetryBatch, want int) protocol.BatchAck {
				t.Helper()
				w := f.request(t, b, ingestPath, mustJSON(t, bat), want, func(r *http.Request) {
					writer(r)
					version := "24d"
					if bat.IdempotencyKey.Sequence == 4 {
						version = "24e"
					}
					r.Header.Set(protocol.ClientVersionHeader, version)
					queue := "1/0/0/0"
					if version == "24e" {
						queue = "1/4/6/8"
					}
					r.Header.Set(protocol.QueueHealthHeader, queue)
				})
				version, relays := w.Header().Get(protocol.ServerVersionHeader), w.Header().Get(protocol.RelaysHeader)
				if want == 200 && (version != buildversion.Current || relays != "1") || want != 200 && (version != "" || relays != "") {
					t.Fatal("private version and relay capability must be bound to a successful receipt")
				}
				var ack protocol.BatchAck
				if want == 200 && json.Unmarshal(w.Body.Bytes(), &ack) != nil {
					t.Fatal("malformed ack")
				}
				return ack
			}
			if ack := push(base, 200); !ack.PassiveV1 {
				t.Fatal("private Full receipt did not advertise passive quality")
			}
			push(last, 200)
			if h := load(); h.Samples != 2 || len(h.Traffic.Paths) != 0 || h.Traffic.Breaks != 1 || h.Traffic.Passive != nil {
				t.Fatalf("gap not respected: %+v", h.Traffic)
			}
			if ack := push(middle, 200); ack.AcceptedCount != 2 || ack.AckedThroughSeq != 3 {
				t.Fatal("missing accepted events")
			}
			if ack := push(middle, 200); ack.DuplicateCount != 2 || ack.AcceptedCount != 0 {
				t.Fatal("duplicate event ACK")
			}
			overlap := base
			overlap.IdempotencyKey.Sequence = 2
			push(overlap, 409)
			h := load()
			p := h.Traffic.Passive
			if p == nil || p.Intervals != 2 || p.Positions != 200 || p.Missing != 2 || p.LossPercent == nil || *p.LossPercent != 1 ||
				len(p.Paths) != 1 || p.Paths[0].Path != protocol.PathTypeDirectIPv4 || p.Paths[0].Count != 2 ||
				p.Paths[0].Jitter == nil || *p.Paths[0].Jitter != 7 {
				t.Fatalf("late/duplicate passive intervals or stale heartbeat replay: %+v", p)
			}
			// The events happened before the next snapshot. Limit by event
			// time, even when only the first change falls in the window.
			for offset, expected := range map[int]int{23: 0, 24: 1, 26: 2} {
				end := at.Add(time.Duration(offset) * time.Second)
				past, err := f.db.HistoryRange(t.Context(), ns, agent, "peer", end.Add(-time.Hour), end, time.Now().UTC())
				if err != nil || past.Traffic == nil || len(past.Traffic.Events) != expected || len(past.Traffic.Paths) != 0 {
					t.Fatalf("event boundary at %ds: %+v, %v", offset, past.Traffic, err)
				}
			}
			if h.Samples != 3 || h.Traffic.Intervals != 2 || h.Traffic.CoveredMS != 60000 || len(h.Traffic.Paths) != 4 ||
				h.Traffic.Paths[0].TxBytes != 600 || h.Traffic.Paths[3].RxBytes != 400 || h.Traffic.Paths[3].RxPackets != 2 ||
				len(h.Traffic.Events) != 2 || h.Traffic.Events[0].Event != protocol.EventPathDegraded || h.Traffic.Events[1].Current != protocol.PathTypeDERP {
				t.Fatalf("late batch or uint64 precision: %+v", h.Traffic)
			}
			raw := f.request(t, b, rosterPath+"/"+agent+"/links/peer/history", nil, 200, reader)
			if h.Traffic.Events[0].CurrentRelay != "test-hop" || h.Traffic.Events[1].PreviousRelay != "test-hop" ||
				h.Traffic.Events[1].CurrentRelay != "lab/2a" || strings.Contains(raw.Body.String(), "lab/") || strings.Contains(raw.Body.String(), "test-hop") {
				t.Fatal("historical relay names were lost, relabelled or exposed to a legacy reader")
			}
			for _, read := range []struct{ route, name string }{{"/links/peer/history", "lab/2a"}, {"/links", "lab/2b"}} {
				modern := f.request(t, b, rosterPath+"/"+agent+read.route, nil, 200, func(r *http.Request) {
					reader(r)
					r.Header.Set(protocol.RelaysHeader, "1")
				})
				if !strings.Contains(modern.Body.String(), read.name) || strings.Contains(modern.Body.String(), "_version") {
					t.Error("private reader did not receive the scoped relay projection", read.route)
				}
			}
			if strings.Contains(raw.Body.String(), "rtt_us") || strings.Contains(raw.Body.String(), "since_ns") {
				t.Fatal("raw passive samples escaped the aggregated history")
			}
			if !strings.Contains(raw.Body.String(), `"tx_bytes":"600"`) {
				t.Fatal("precision not preserved on wire")
			}
			bad := last
			bad.Node.CoreRef = testCoreID
			push(bad, 400)
			bad = last
			bad.Node.AgentMode = protocol.AgentModeLite
			push(bad, 400)
			bad = middle
			bad.Events[0].ReasonCode = "guessed"
			push(bad, 400)
			// The same node must acquire a separate Lite grant. Neither its
			// credential nor its counters can stand in for the other writer.
			liteToken := collectorToken()
			other, liteNS := ingest.CollectorIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(liteToken)))
			lw := machinePeer("100.64.0.5", liteToken)
			f.request(t, b, rosterPath+"/request", mustJSON(t, map[string]string{"value": liteNS.Key()}), 200, lw)
			f.request(t, b, approvePath, mustJSON(t, map[string]string{"agent_id": other}), 204)
			lreg, lb := collectorSample(liteNS, other, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, at.Add(time.Minute))
			lb.Node.OS, lb.Node.CoreRef = "linux", testCoreID
			f.request(t, b, registerPath, mustJSON(t, lreg), 204, lw)
			f.request(t, b, ingestPath, mustJSON(t, last), 409, lw)
			f.request(t, b, ingestPath, mustJSON(t, lb), 200, lw)
			w := f.request(t, b, web+"/snapshot", nil, 200)
			var v dashboardView
			if json.Unmarshal(w.Body.Bytes(), &v) != nil || strings.Contains(w.Body.String(), testCoreID) || v.Roster == nil ||
				len(v.Roster.Sources) != 3 || v.Collector == nil || v.Collector.Mode != protocol.AgentModeFull || len(v.Links) != 2 ||
				!v.Collector.SampledAt.Equal(last.SentAt) || !v.Links[1].Core || v.Links[1].Path != protocol.PathTypeDERP {
				t.Fatal("Full projection lost current state or exposed core information")
			}
			if v.Roster.ServerVersion != buildversion.Current || v.Links[1].RelayName != "lab/2b" ||
				!strings.Contains(f.request(t, b, webPrefix+"topology", nil, 200).Body.String(), "lab/2b") {
				t.Fatal("current projection lost the server version or latest selected DERP")
			}
			diagnostic := func(r *http.Request) { r.Header.Set("X-Observer-Diagnostics", "1") }
			t.Run("private-correlation-opt-in", func(t *testing.T) {
				if strings.Contains(w.Body.String(), "correlations") {
					t.Fatal("ordinary read triggered diagnostic query")
				}
				test := f.request(t, b, web+"/snapshot", nil, 200, diagnostic)
				var current dashboardView
				if err := json.Unmarshal(test.Body.Bytes(), &current); err != nil || current.Correlations == nil ||
					current.Correlations.Version != diagnostics.CorrelationVersion || len(current.Correlations.Findings) != 0 ||
					strings.Contains(test.Body.String(), testCoreID) || strings.Contains(test.Body.String(), "time_quality_warning") {
					t.Fatal("wrong diagnostic evidence", err)
				}
				for _, wrong := range []string{"0", "true", "01", "1,1"} {
					call := f.request(t, b, web+"/snapshot", nil, 200, func(r *http.Request) { r.Header.Set("X-Observer-Diagnostics", wrong) })
					if strings.Contains(call.Body.String(), "correlations") {
						t.Fatal("unexpected opt-in")
					}
				}
			})
			versions := make(map[string]string)
			for _, source := range v.Roster.Sources {
				versions[source.AgentID] = source.ClientVersion
				d := source.Delivery
				if source.AgentID == agent && (d == nil || d.Queue == nil || *d.Queue != (protocol.QueueHealth{Pending: 4, Discarded: 6, SampleFailures: 8}) || !d.ReceivedAt.Equal(*v.Collector.ReceivedAt)) {
					t.Fatal("latest Full queue counters did not follow the winning snapshot")
				}
				if source.AgentID != agent && d != nil && d.Queue != nil {
					t.Fatal("queue counters from a different collector")
				}
			}
			if versions[agent] != "24e" || versions[other] != "" {
				t.Fatal("late, duplicate or unversioned sample overwrote another collector's version")
			}
			s := v.Links[1].Selection
			if s == nil || s.Preferred != agent || !s.Comparable || s.Outcome != protocol.ArbitrationConflict || len(s.Observations) != 2 {
				t.Fatalf("same core selection: %+v", s)
			}
			liteWeb := webPrefix + "collectors/" + other
			if w := f.request(t, b, liteWeb+"/links/peer/history", nil, 200); strings.Contains(w.Body.String(), `"traffic"`) {
				t.Fatal("counters escaped source")
			}
			public := f.cfg
			public.liteOnly = true
			pv, err := sourceSnapshot(t.Context(), f.db, public, other, time.Now, false)
			if err != nil || len(pv.Roster.Sources) != 2 || len(pv.Links) != 2 || pv.Links[1].Selection != nil {
				t.Fatal("Full leaked into public roster")
			}
			f.request(t, b, revokePath, decision, 204)
			f.request(t, b, ingestPath, mustJSON(t, last), 401, writer)
			f.request(t, b, web+"/snapshot", nil, 404)
			f.request(t, b, web+"/snapshot", nil, 404, diagnostic)
			f.request(t, b, ingestPath, mustJSON(t, lb), 200, lw)
			f.request(t, b, liteWeb+"/snapshot", nil, 200)
		})
	}
}

func TestWindowsFullPrivateLifecycle(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, b := collectorFixture(t, secure)
			token := collectorToken()
			agent, ns := ingest.WriterIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)), true)
			from := machinePeer("100.64.0.5", token)
			decision := mustJSON(t, map[string]string{"agent_id": agent})
			f.request(t, b, rosterPath+"/full/request", mustJSON(t, map[string]string{"value": ns.Key()}), 200, from)
			at := time.Now().UTC().Add(-32 * time.Second)
			reg, _ := collectorSample(ns, agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, at)
			f.request(t, b, registerPath, mustJSON(t, reg), 401, from)
			f.request(t, b, approvePath, decision, 204)
			f.request(t, b, registerPath, mustJSON(t, reg), 204, from)
			var cursor full.Cursor
			var last protocol.TelemetryBatch
			for i := range 2 {
				_, sample := collectorSample(ns, agent, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, at.Add(time.Duration(i)*30*time.Second))
				sample.BatchID = "windows-" + strconv.Itoa(i)
				sample.Node.OS = "windows"
				sample.Node.LatestDiagnostic.SnapshotID = sample.BatchID
				sample.Node.LatestDiagnostic.MonotonicOffsetNS = int64(i+1) * int64(30*time.Second)
				sample.IdempotencyKey.Sequence = uint64(i + 1)
				if err := cursor.Attach(&sample, testCoreFrame(protocol.PathTypeDirectIPv4, uint64(i+1))); err != nil || sample.Node.AgentVersion != ingest.WindowsFullVersion {
					t.Fatal("Windows Full envelope", err)
				}
				for _, badOS := range []string{"linux", "", "android"} {
					bad := sample
					bad.Node.OS = badOS
					f.request(t, b, ingestPath, mustJSON(t, bad), 400, from)
				}
				f.request(t, b, ingestPath, mustJSON(t, sample), 200, from)
				f.request(t, b, ingestPath, mustJSON(t, sample), 200, from)
				last = sample
			}
			web := webPrefix + "collectors/" + agent
			resp := f.request(t, b, web+"/links/peer/history", nil, 200)
			var h LinkHistory
			if json.Unmarshal(resp.Body.Bytes(), &h) != nil || h.Traffic == nil || strings.Contains(resp.Body.String(), token) || strings.Contains(resp.Body.String(), testCoreID) {
				t.Fatal("missing or unredacted Windows history")
			}
			if h.Samples != 2 || h.Traffic.Intervals != 1 || h.Traffic.CoveredMS != 30000 || len(h.Traffic.Paths) != 4 ||
				h.Traffic.Paths[0].TxBytes != 300 || h.Traffic.Paths[0].TxPackets != 3 || h.Traffic.Paths[3].RxBytes != 200 || h.Traffic.Paths[3].RxPackets != 1 {
				t.Fatal("Windows retransmission or interval accounting mismatch")
			}
			var v dashboardView
			if err := json.Unmarshal(f.request(t, b, web+"/snapshot", nil, 200).Body.Bytes(), &v); err != nil || v.Collector == nil || v.Collector.Mode != protocol.AgentModeFull || len(v.Links) != 2 || !v.Links[1].Core {
				t.Fatal("missing Windows Full snapshot")
			}
			f.request(t, b, revokePath, decision, 204)
			f.request(t, b, ingestPath, mustJSON(t, last), 401, from)
			f.request(t, b, web+"/snapshot", nil, 404)
		})
	}
}

// T22/T28: pending uploads can outlive the Windows daemon. An old retry
// must not replace the new snapshot or bridge two independent counters.
func TestWindowsUpgradePrivateHistory(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, b := collectorFixture(t, secure)
			const address = "100.64.0.5"
			const newSource = "mc-abcdef0123456789abcdef0123456789"
			token := collectorToken()
			agent, ns := ingest.WriterIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)), true)
			from := machinePeer(address, token)
			f.request(t, b, rosterPath+"/full/request", mustJSON(t, map[string]string{"value": ns.Key()}), 200, from)
			f.request(t, b, approvePath, mustJSON(t, map[string]string{"agent_id": agent}), 204)
			start := time.Now().UTC().Add(-92 * time.Second)
			reg, _ := collectorSample(ns, agent, address, "peer", protocol.PathTypeDirectIPv4, start)
			f.request(t, b, registerPath, mustJSON(t, reg), 204, from)
			push := func(sample protocol.TelemetryBatch) {
				t.Helper()
				w := f.request(t, b, ingestPath, mustJSON(t, sample), 200, from)
				var ack protocol.BatchAck
				if json.Unmarshal(w.Body.Bytes(), &ack) != nil || ack.BatchID != sample.BatchID ||
					ack.IdempotencyKey != sample.IdempotencyKey || ack.AckedThroughSeq != sample.IdempotencyKey.Sequence {
					t.Fatal("upgrade ACK no longer identifies the original batch")
				}
			}
			var replay protocol.TelemetryBatch
			for generation, revision := range []string{ingest.FullRevision, ingest.WindowsFullRevision} {
				var cursor full.Cursor
				for i := range 2 {
					index := 2*generation + i
					at := start.Add(time.Duration(index) * 30 * time.Second)
					_, sample := collectorSample(ns, agent, address, "peer", protocol.PathTypeDirectIPv4, at)
					sample.BatchID = "win-upgrade-" + strconv.Itoa(index)
					sample.Node.OS = "windows"
					sample.Node.LatestDiagnostic.SnapshotID = sample.BatchID
					sample.Node.LatestDiagnostic.MonotonicOffsetNS = int64(i+1) * int64(30*time.Second)
					sample.IdempotencyKey.SessionID = "win-session-" + strconv.Itoa(generation)
					sample.IdempotencyKey.Sequence = uint64(i + 1)
					// Keep the counters increasing across the change so a
					// missing boundary cannot be hidden by reset detection.
					frame := testCoreFrame(protocol.PathTypeDirectIPv4, uint64(100*generation+i+1))
					if generation == 1 {
						frame.Source = newSource
					}
					frame.Revision = revision
					if err := cursor.Attach(&sample, frame); err != nil || sample.Node.UpstreamCommit != revision {
						t.Fatal("missing Windows revision", err)
					}
					push(sample)
					if generation == 0 {
						replay = sample
					}
				}
			}
			push(replay)
			nodes, err := f.db.AuthorizedNodes(t.Context(), ns.TailnetID, []string{agent})
			if err != nil || len(nodes) != 1 || nodes[0].Snapshot == nil || nodes[0].SessionID != "win-session-1" ||
				nodes[0].Snapshot.UpstreamCommit != ingest.WindowsFullRevision || nodes[0].Snapshot.LatestDiagnostic == nil ||
				nodes[0].Snapshot.LatestDiagnostic.SnapshotID != "win-upgrade-3" {
				t.Fatal("old retry displaced the current Windows snapshot", err)
			}
			w := f.request(t, b, webPrefix+"collectors/"+agent+"/links/peer/history", nil, 200)
			var h LinkHistory
			if json.Unmarshal(w.Body.Bytes(), &h) != nil || h.Traffic == nil || h.Samples != 4 ||
				h.Traffic.Intervals != 2 || h.Traffic.Breaks != 1 || h.Traffic.CoveredMS != 60000 ||
				len(h.Traffic.Paths) != 4 || h.Traffic.Paths[0].TxBytes != 600 || h.Traffic.Paths[3].RxBytes != 400 ||
				strings.Contains(w.Body.String(), newSource) || strings.Contains(w.Body.String(), testCoreID) {
				t.Fatal("Windows upgrade crossed a counter boundary, duplicated history or exposed a core identifier")
			}
		})
	}
}

func TestFullPathArbitration(t *testing.T) {
	f, b := collectorFixture(t, false)
	const address = "100.64.0.5"
	var liteWeb string
	now := time.Now().UTC()
	for _, isFull := range []bool{false, true} {
		token := collectorToken()
		agent, ns := ingest.WriterIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)), isFull)
		var writer func(*http.Request) = machinePeer(address, token)
		path, at := rosterPath, now.Add(-time.Second)
		if isFull {
			path += "/full"
			at = now.Add(-2 * time.Minute)
		} else {
			liteWeb = webPrefix + "collectors/" + agent
		}
		f.request(t, b, path+"/request", mustJSON(t, map[string]string{"value": ns.Key()}), 200, writer)
		f.request(t, b, approvePath, mustJSON(t, map[string]string{"agent_id": agent}), 204)
		reg, bat := collectorSample(ns, agent, address, "peer", protocol.PathTypeDirectIPv4, at)
		f.request(t, b, registerPath, mustJSON(t, reg), 204, writer)
		if isFull {
			var c full.Cursor
			bat.Node.OS = "linux"
			if err := c.Attach(&bat, testCoreFrame(protocol.PathTypeDERP, 1)); err != nil {
				t.Fatal(err)
			}
		} else {
			bat.Node.CoreRef, bat.Node.OS = testCoreID, "linux"
		}
		f.request(t, b, ingestPath, mustJSON(t, bat), 200, writer)
	}
	w := f.request(t, b, liteWeb+"/snapshot", nil, 200)
	var v dashboardView
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Links) != 2 {
		t.Fatal("missing link")
	}
	s := v.Links[1].Selection
	if s == nil || !s.Comparable || s.Outcome != protocol.ArbitrationSingleObserved || s.Preferred != v.Collector.AgentID {
		t.Fatalf("stale core superseded Lite: %+v", s)
	}
}
