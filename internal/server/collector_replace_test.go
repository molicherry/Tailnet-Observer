package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const replacePath = webPrefix + "collectors/replace"

func TestReplaceCollectorFromPrivateDashboard(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f, admin := collectorFixture(t, secure)
			ctx := t.Context()
			at := time.Now().UTC().Add(-3 * time.Second)
			const node = "second"
			old := requestSyntheticWriter(t, f, node, at)
			if err := f.cfg.Collectors.Decide(ctx, old.agent, "approve", at); err != nil {
				t.Fatal(err)
			}
			_, batch := collectorSample(old.ns, old.agent, "100.64.0.5", f.cfg.Namespace.LocalNodeID, protocol.PathTypeDirectIPv4, at)
			if err := old.publish(ctx, f, batch); err != nil {
				t.Fatal(err)
			}
			next := requestSyntheticWriter(t, f, node, at)
			unrelated := requestSyntheticWriter(t, f, "third", at)
			request := func(node, before, after string) []byte {
				return mustJSON(t, map[string]string{"agent_id": after, "node_id": node, "previous_agent_id": before})
			}
			valid := request(node, old.agent, next.agent)
			snapshot := func() CollectorRoster {
				t.Helper()
				got := f.request(t, admin, webPrefix+"snapshot", nil, 200)
				var view dashboardView
				if err := json.Unmarshal(got.Body.Bytes(), &view); err != nil || view.Roster == nil || !view.Roster.CanReplace {
					t.Fatalf("missing replacement capability: %v", err)
				}
				return *view.Roster
			}
			if s := snapshot(); len(s.Pending) != 2 || len(s.Sources) != 2 || s.Sources[1].AgentID != old.agent || s.Sources[1].Delivery == nil {
				t.Fatal("administrator cannot identify the old writer")
			}
			reader := f.request(t, admin, rosterPath, nil, 200, machinePeer("100.64.0.3", f.reader))
			if strings.Contains(reader.Body.String(), "can_replace") || strings.Contains(reader.Body.String(), next.agent) {
				t.Fatal("reader received administration state")
			}
			f.request(t, new(browserTest), replacePath, valid, 401)
			f.request(t, admin, replacePath, nil, 404)
			f.request(t, admin, replacePath, valid, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
			f.request(t, admin, replacePath, valid, 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
			f.request(t, admin, replacePath, valid, 403, func(r *http.Request) { r.RemoteAddr = "100.64.0.5:1234" })
			f.request(t, admin, replacePath+"?replace=yes", valid, 403)
			f.request(t, admin, approvePath, valid, 400)
			f.request(t, admin, approvePath, mustJSON(t, map[string]string{"agent_id": next.agent}), 409)
			f.request(t, admin, replacePath, request("third", old.agent, next.agent), 409)
			f.request(t, admin, replacePath, request(node, old.agent, unrelated.agent), 409)
			f.request(t, admin, replacePath, request(node, old.agent, old.agent), 400)
			// A paired Lite is a valid grant, but belongs to another node.
			f.request(t, admin, replacePath, request(node, f.cfg.AgentID, next.agent), 409)
			f.request(t, admin, replacePath, request(f.cfg.Namespace.ServerNodeID, old.agent, next.agent), 400)
			f.request(t, admin, replacePath, request(f.cfg.ReaderNodeID, old.agent, next.agent), 400)
			for _, malformed := range []string{
				"{}", "null", "[]", string(valid) + "{}", string(valid[:len(valid)-1]),
				"{\"previous_agent_id\":\"" + old.agent + "\"," + string(valid[1:]),
				"{\"previous_\\u0061gent_id\":\"" + old.agent + "\"," + string(valid[1:]),
				"{\"unexpected\":false," + string(valid[1:]),
				strings.Replace(string(valid), "\"second\"", "null", 1),
				strings.Replace(string(valid), "\"second\"", "{}", 1),
				strings.Replace(string(valid), "node_id", "NODE_ID", 1),
				strings.Replace(string(valid), "agent_id", "agent", 1),
			} {
				f.request(t, admin, replacePath, []byte(malformed), 400)
			}
			if err := f.cfg.Collectors.Check(ctx, old.agent, old.ns.InstanceID, node, old.digest); err != nil {
				t.Fatal("a rejected decision revoked the active grant", err)
			}
			f.request(t, admin, replacePath, valid, 204)
			f.request(t, admin, replacePath, valid, 409)
			if err := old.publish(ctx, f, batch); !errors.Is(err, storage.ErrCollectorDenied) {
				t.Fatal("old writer accepted", err)
			}
			if s := snapshot(); len(s.Pending) != 1 || s.Pending[0].AgentID != unrelated.agent ||
				len(s.Sources) != 2 || s.Sources[1].AgentID != next.agent || s.Sources[1].Registered || s.Sources[1].Delivery != nil {
				t.Fatal("new writer inherited sampling evidence or another grant changed")
			}
			_, first := collectorSample(next.ns, next.agent, "100.64.0.5", f.cfg.Namespace.LocalNodeID, protocol.PathTypeDirectIPv6, at.Add(time.Second))
			if err := next.publish(ctx, f, first); err != nil {
				t.Fatal(err)
			}
			for _, w := range []syntheticWriter{old, next} {
				h, err := f.db.LinkHistory(ctx, w.ns, w.agent, f.cfg.Namespace.LocalNodeID, time.Now())
				if err != nil || h.Samples != 1 {
					t.Fatalf("missing or combined history: %v %d", err, h.Samples)
				}
			}
		})
	}
}
