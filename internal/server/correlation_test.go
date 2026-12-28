package server

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestCorrelationCurrentBusinessScope(t *testing.T) {
	at := time.Now().UTC()
	end := at.Add(time.Minute)
	prior := at.Add(-4 * time.Minute)
	silent := at.Add(-2 * time.Minute)
	id, ns := ingest.WriterIdentity(protocol.NamespaceBinding{ServerNodeID: "server", TailnetID: "test"}, "source", sha256.Sum256([]byte("full")), true)
	fresh := func() dashboardView {
		src := &dashboardCollector{Mode: protocol.AgentModeFull, AgentID: id, NodeID: ns.LocalNodeID, InstanceID: ns.InstanceID, ReceivedAt: &at, SampledAt: &at, FreshUntil: &end, ReportingUntil: &end}
		links := []dashboardLink{}
		for _, node := range []string{"one", "two"} {
			links = append(links, dashboardLink{Target: node, Core: true, Purpose: "business", Activity: protocol.ActivityActive,
				Path: protocol.PathTypeDERP, Source: protocol.SourceObserved, ObservedAt: &at, PathUntil: &end})
		}
		roster := &CollectorRoster{Sources: []CollectorSummary{
			{AgentID: id, NodeID: ns.LocalNodeID, InstanceID: ns.InstanceID, Registered: true, SampledAt: &at, ReportingUntil: &end},
			{AgentID: "other", NodeID: "one", InstanceID: "x", Registered: true, SampledAt: &prior, ReportingUntil: &silent},
		}}
		return dashboardView{ServerTime: at, Collector: src, Roster: roster, Links: links}
	}
	signal := history.Signals{Fallback: &history.SustainedFallback{Direct: at.Add(-time.Minute), FirstRelay: at.Add(-30 * time.Second), LastRelay: at}, Inbound: &history.IncomingProof{Start: at.Add(-30 * time.Second), End: at}}
	all := map[string]history.Signals{"one": signal, "two": signal, "hidden": signal}
	run := func(v dashboardView) string {
		t.Helper()
		got := correlateSnapshot(v, all)
		if got == nil {
			return "unavailable"
		}
		result := got.State
		for _, f := range got.Findings {
			for _, e := range f.Evidence {
				if e.Target == "hidden" {
					t.Fatal("evidence outside projection")
				}
			}
			result += "/" + f.Rule
		}
		return result
	}
	if r := run(fresh()); r != "observed/R01/R10" {
		t.Fatal("expected grouped and per-peer finding", r)
	}
	for _, tc := range []struct {
		name, want string
		change     func(*dashboardView)
	}{
		{"Lite", "unavailable", func(v *dashboardView) { v.Collector.Mode = protocol.AgentModeLite }},
		{"expired source", "unavailable", func(v *dashboardView) { v.Collector.KeyExpired = true }},
		{"unregistered", "unavailable", func(v *dashboardView) { v.Roster = nil }},
		{"clock", "check_clock", func(v *dashboardView) { v.Collector.clockWarning = true }},
		{"remote clock", "check_clock/R01", func(v *dashboardView) { v.Roster.Sources[1].clockWarning = true }},
		{"mixed", "observed", func(v *dashboardView) { v.Links[0].Purpose = "mixed" }},
		{"monitor", "observed", func(v *dashboardView) { v.Links[0].ObserverServer = true }},
		{"expired key", "observed", func(v *dashboardView) { v.Links[0].KeyExpiry = at }},
		{"stale path", "observed", func(v *dashboardView) { v.Links[0].PathUntil = &at }},
		{"missing", "observed", func(v *dashboardView) { v.Links = v.Links[1:] }},
		{"wrong frame", "observed", func(v *dashboardView) { v.Links[0].ObservedAt = &prior }},
		{"idle", "observed", func(v *dashboardView) { v.Links[0].Activity = protocol.ActivityIdle }},
		{"only one relay", "observed/R10", func(v *dashboardView) { v.Links[1].Path = protocol.PathTypeDirectIPv6 }},
		{"two grants", "observed/R01", func(v *dashboardView) { v.Roster.Sources = append(v.Roster.Sources, v.Roster.Sources[1]) }},
		{"stopped before sample", "observed/R01", func(v *dashboardView) { v.Roster.Sources[1].SampledAt = nil }},
		{"not registered", "observed/R01", func(v *dashboardView) { v.Roster.Sources[1].Registered = false }},
		{"reporting", "observed/R01", func(v *dashboardView) { v.Roster.Sources[1].ReportingUntil = &end }},
	} {
		v := fresh()
		tc.change(&v)
		if r := run(v); r != tc.want {
			t.Errorf("%s: got %s want %s", tc.name, r, tc.want)
		}
	}
}
