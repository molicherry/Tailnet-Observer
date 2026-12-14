package server

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func seedHistory(t *testing.T, f *webTest) {
	t.Helper()
	ns := f.cfg.Namespace
	binding := protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: ns.TailnetID, NodeID: ns.LocalNodeID, TailnetIPv4: "100.64.0.4"}
	agent := func(r *http.Request) {
		r.RemoteAddr = "100.64.0.4:1234"
		r.Header.Set("Authorization", "Bearer "+f.agent)
	}
	reg := protocol.Registration{SchemaVersion: 1, AgentID: f.cfg.AgentID, InstanceID: ns.InstanceID, TargetNamespaceKey: ns.Key(), Binding: binding}
	f.request(t, &browserTest{}, registerPath, mustJSON(t, reg), 204, agent)
	caps := protocol.Capabilities{CanReadPathKind: true}
	start := time.Now().UTC().Add(-2 * time.Minute)
	for i := range 3 {
		at := start.Add(time.Duration(i) * 30 * time.Second)
		id := fmt.Sprintf("capture-%d", i)
		peer := protocol.PeerLinkSample{PeerNodeID: "a.b", Activity: protocol.ActivityActive, Observed: true, PathType: protocol.PathTypeDirectIPv6, Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, LastSeenAt: at}
		if i == 2 {
			peer.PathType = protocol.PathTypePeerRelay
		}
		monitor := protocol.PeerLinkSample{PeerNodeID: ns.ServerNodeID, Activity: protocol.ActivityIdle, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown, PathType: protocol.PathTypeUnknown}
		b := protocol.TelemetryBatch{SchemaVersion: 1, BatchID: id, BootID: "hidden-boot", SentAt: at, TargetNamespaceKey: ns.Key(),
			IdempotencyKey: protocol.IdempotencyKey{AgentID: f.cfg.AgentID, InstanceID: ns.InstanceID, SessionID: "hidden-session", Sequence: uint64(i + 1)},
			Node: protocol.NodeSnapshot{Binding: binding, Hostname: "hidden-machine", AgentMode: protocol.AgentModeLite, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, ProbeMode: protocol.ProbeModePassive, Capabilities: caps,
				Peers: []protocol.PeerLinkSample{peer, monitor}, LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: ns.LocalNodeID, SnapshotID: id, BootID: "hidden-boot", CapturedAt: at, MonotonicOffsetNS: at.Sub(start).Nanoseconds(), TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty, Capabilities: caps, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}}
		f.request(t, &browserTest{}, ingestPath, mustJSON(t, b), 200, agent)
	}
}

func TestHistoryReaders(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{true: "C", false: "A"}[secure], func(t *testing.T) {
			f := makeWebTest(t, secure)
			seedHistory(t, f)
			var browser browserTest
			const webURL = webPrefix + "links/a.b/history"
			const machineURL = "/api/v1/links/a.b/history"
			reader := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.reader) }
			badPeer := func(r *http.Request) { r.RemoteAddr = "100.64.0.4:1234" }
			f.request(t, &browser, webURL, nil, 401)
			f.request(t, &browser, webURL, nil, 403, reader)
			f.request(t, &browser, machineURL, nil, 401)
			f.request(t, &browser, machineURL, nil, 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.agent) })
			f.request(t, &browser, machineURL, nil, 403, reader, badPeer)
			f.request(t, &browser, machineURL+"?", nil, 404, reader)
			f.request(t, &browser, machineURL+"?source=another", nil, 403, reader)
			f.request(t, &browser, "/api/v1/links/%61.b/history", nil, 404, reader)
			f.request(t, &browser, machineURL, nil, 404, reader, func(r *http.Request) { r.Method = http.MethodHead })
			f.session(t, &browser, "waiting")
			f.request(t, &browser, webURL, nil, 401)
			if err := f.accounts.AuthorizeBrowser(t.Context(), browser.session.Fingerprint, time.Now()); err != nil {
				t.Fatal(err)
			}
			f.session(t, &browser, "setup")
			w := f.request(t, &browser, webPrefix+"setup", mustJSON(t, passwordForm{"owner", rand.Text()}), 200)
			browser.cookie = w.Result().Cookies()[0]
			f.session(t, &browser, "authenticated")
			f.request(t, &browser, machineURL, nil, 401)
			f.request(t, &browser, webURL, nil, 403, badPeer)
			f.request(t, &browser, webURL, nil, 403, func(r *http.Request) { r.Header.Del("X-Observer-Web") })
			f.request(t, &browser, webURL, nil, 403, func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.test") })
			f.request(t, &browser, webURL+"?source=another", nil, 403)
			f.request(t, &browser, webPrefix+"links/%61.b/history", nil, 403)
			for _, id := range []string{"source", "absent", "a/b", "a.b/other", ".."} {
				f.request(t, &browser, webPrefix+"links/"+id+"/history", nil, 404)
			}
			for _, raw := range []string{f.request(t, &browser, webURL, nil, 200).Body.String(), f.request(t, &browserTest{}, machineURL, nil, 200, reader).Body.String()} {
				for _, unexpected := range []string{"hidden-", "100.64.", "capture-", "agent_id", "instance_id", "session_id", "boot_id", "authorization"} {
					if strings.Contains(raw, unexpected) {
						t.Fatal("unexpected private data")
					}
				}
				var report LinkHistory
				if json.Unmarshal([]byte(raw), &report) != nil || report.Source != "source" || report.Target != "a.b" || report.ObserverServer || report.Samples != 3 || report.ChangeCount != 1 || report.Totals[history.Direct6] != 30000 || report.Totals[history.ActiveUnknown] != 30000 || len(report.Hours) != 24 || len(report.Minutes) != 60 {
					t.Fatal("wrong history response")
				}
			}
			var monitor LinkHistory
			w = f.request(t, &browser, webPrefix+"links/observer/history", nil, 200)
			if json.Unmarshal(w.Body.Bytes(), &monitor) != nil || !monitor.ObserverServer || monitor.Totals[history.Idle] != 60000 || monitor.Totals.KnownMS() != 0 {
				t.Fatal("monitor history not isolated")
			}
			for range 11 {
				f.request(t, &browser, machineURL, nil, 200, reader)
			}
			w = f.request(t, &browser, machineURL, nil, 429, reader)
			if w.Header().Get("Retry-After") != "60" {
				t.Fatal("no history rate limit")
			}
			f.request(t, &browser, webURL, nil, 200)
			f.request(t, &browser, webPrefix+"logout", []byte("{}"), http.StatusNoContent)
			f.request(t, &browser, webURL, nil, 401)
		})
	}
}
