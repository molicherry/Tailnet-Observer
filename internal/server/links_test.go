package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPrivateCurrentLinks(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			f := makeWebTest(t, secure)
			b := &browserTest{}
			reader := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.reader) }
			for _, path := range []string{"/api/v1/links", "/api/v1/topology"} {
				f.request(t, b, path, nil, 401)
				f.request(t, b, path, nil, 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.agent) })
				f.request(t, b, path, nil, 403, reader, func(r *http.Request) { r.RemoteAddr = "100.64.0.4:1234" })
				f.request(t, b, path, nil, 403, reader, func(r *http.Request) { r.Host = "outside.invalid" })
				f.request(t, b, path+"?source=another", nil, 403, reader)
				f.request(t, b, path+"?", nil, 404, reader)
				f.request(t, b, path, nil, 404, reader, func(r *http.Request) { r.Method = http.MethodHead })
				f.request(t, b, path, []byte("{}"), 405, reader)
				w := f.request(t, b, path, nil, 200, reader)
				var empty CurrentLinks
				if json.Unmarshal(w.Body.Bytes(), &empty) != nil || empty.Source != "" || empty.Links == nil || len(empty.Links)+len(empty.Nodes) != 0 {
					t.Fatal("invented graph before registration")
				}
			}
			f.request(t, b, "/api/v1/%6cinks", nil, 404, reader)
			const diagnose = "/api/v1/diagnostics"
			f.request(t, b, diagnose, nil, 401)
			f.request(t, b, diagnose, nil, 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.agent) })
			f.request(t, b, diagnose, nil, 403, reader, func(r *http.Request) { r.RemoteAddr = "100.64.0.4:1234" })
			f.request(t, b, diagnose+"?target=other", nil, 403, reader)
			var d diagnostics.Report
			if json.Unmarshal(f.request(t, b, diagnose, nil, 200, reader).Body.Bytes(), &d) != nil || d.State != "waiting" || len(d.Findings) > 0 {
				t.Fatal("invented finding before registration")
			}
			seedHistory(t, f)
			result := f.request(t, b, diagnose, nil, 200, reader).Body
			if json.Unmarshal(result.Bytes(), &d) != nil || d.State != "sample_stale" || len(d.Findings) > 0 || strings.Contains(result.String(), "hidden-") {
				t.Fatal("recent upload of old evidence must not imply loss of contact")
			}
			for _, path := range []string{"/api/v1/links", "/api/v1/topology"} {
				w := f.request(t, b, path, nil, 200, reader)
				body := w.Body.String()
				var v CurrentLinks
				if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Source != f.cfg.Namespace.LocalNodeID ||
					v.ServerTime.IsZero() || v.FreshUntil == nil || v.SampledAt == nil || v.ServerTime.Before(*v.FreshUntil) ||
					len(v.Links) != 2 || v.Links[0].Target != "a.b" || v.Links[0].ObserverServer || !v.Links[1].ObserverServer {
					t.Fatal("wrong direction, time window or monitor scope")
				}
				for _, l := range v.Links {
					if l.Activity != protocol.ActivityUnknown || l.Path != protocol.PathTypeUnknown || l.ObservedAt != nil || l.PathUntil != nil {
						t.Fatal("stale direction retained a current selection")
					}
				}
				if path == "/api/v1/links" {
					if len(v.Nodes) != 0 || strings.Contains(body, "hidden-machine") {
						t.Fatal("label leak in link summary")
					}
				} else if len(v.Nodes) != 3 || v.Nodes[0].ID != v.Source || v.Nodes[0].MachineName != "hidden-machine" || v.Nodes[1].ID != v.Links[0].Target || v.Nodes[2].ID != v.Links[1].Target {
					t.Fatal("topology did not match the visible source and two targets")
				}
				for _, hidden := range []string{f.agent, f.reader, "hidden-session", "hidden-boot", "agent_id", "instance_id", "100.64.", "control_url", "key_expiry"} {
					if strings.Contains(body, hidden) {
						t.Fatal("private per-agent field escaped projection")
					}
				}
			}
		})
	}
}

func TestCurrentLinksDoNotFabricateReverseOrCrossPeerEdges(t *testing.T) {
	now := time.Now().UTC()
	sample := now.Add(-10 * time.Second)
	until := sample.Add(time.Minute)
	view := dashboardView{ServerTime: now, Collector: &dashboardCollector{NodeID: "source", Hostname: "desktop", dashboardPresence: dashboardPresence{MachineName: "studio"}, SampledAt: &sample, FreshUntil: &until}}
	for _, id := range []string{"same-1", "same-2", "monitor"} {
		view.Links = append(view.Links, dashboardLink{Target: id, ObserverServer: id == "monitor", Activity: protocol.ActivityActive,
			dashboardPresence: dashboardPresence{MachineName: "same"}, Path: protocol.PathTypeDirectIPv4, Source: protocol.SourceObserved,
			Confidence: protocol.ConfidenceMedium, ObservedAt: &sample, PathUntil: &until})
	}
	v := projectLinks(view, true)
	if v.Source != "source" || len(v.Links) != 3 || len(v.Nodes) != 4 || v.Nodes[0].MachineName != "studio" {
		t.Fatal("expected one source and three distinct targets")
	}
	for i, l := range v.Links {
		if l.Target != v.Nodes[i+1].ID || l.Target != view.Links[i].Target || l.ObserverServer != (i == 2) ||
			l.Activity != "active" || l.Path != "direct_ipv4" || l.ObservedAt == nil || !l.ObservedAt.Equal(sample) || !l.PathUntil.Equal(until) {
			t.Fatal("directed edge or evidence changed")
		}
	}
}
