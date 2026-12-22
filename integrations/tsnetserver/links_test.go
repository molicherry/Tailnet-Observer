package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestFormatLinks(t *testing.T) {
	now := time.Now().UTC()
	at := now.Add(-time.Second)
	until := at.Add(time.Minute)
	ns := protocol.NamespaceBinding{LocalNodeID: "source", ServerNodeID: "monitor"}
	fixture := func() server.CurrentLinks {
		return server.CurrentLinks{Source: "source", ServerTime: now, SampledAt: &at, FreshUntil: &until,
			Nodes: []server.LinkNode{{ID: "source", MachineName: "laptop"}, {ID: "a", MachineName: "lab"}, {ID: "b", MachineName: "lab"}, {ID: "monitor"}},
			Links: []server.DirectedLink{
				{Target: "a", Activity: protocol.ActivityActive, Path: protocol.PathTypeDirectIPv6, Evidence: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, ObservedAt: &at, PathUntil: &until},
				{Target: "b", Activity: protocol.ActivityActive, Path: protocol.PathTypeUnknown, Evidence: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown},
				{Target: "monitor", ObserverServer: true, Activity: protocol.ActivityIdle, Path: protocol.PathTypeUnknown, Evidence: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown},
			},
		}
	}
	v := fixture()
	report, err := formatLinks(v, ns, true)
	if err != nil || !strings.Contains(report, "Business 2, monitor 1") || !strings.Contains(report, "Business active 2, selected path known 1, idle 0") ||
		!strings.Contains(report, "laptop (source) -> lab (a)") || !strings.Contains(report, "laptop (source) -> lab (b)") || strings.Count(report, " -> ") != 3 {
		t.Fatal("wrong link counts or direction display")
	}
	v.Nodes = nil
	summary, err := formatLinks(v, ns, false)
	if err != nil || strings.Contains(summary, "source") || strings.Contains(summary, " -> ") || !strings.Contains(summary, "Reverse unobserved") {
		t.Fatal("unexpected label or missing scope in summary")
	}
	v.ServerTime = until
	v.Links = []server.DirectedLink{{Target: "a", Activity: protocol.ActivityUnknown, Path: protocol.PathTypeUnknown, Evidence: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown}}
	if s, err := formatLinks(v, ns, false); err != nil || !strings.Contains(s, "No fresh sample") || strings.Contains(s, "Business active 0") {
		t.Fatal("invented zero active paths from stale evidence")
	}
	v.ServerTime = now
	if s, err := formatLinks(v, ns, false); err != nil || !strings.Contains(s, "Business activity unavailable, activity unknown 1") || strings.Contains(s, "Business active 0") {
		t.Fatal("invented zero active paths from unknown activity")
	}
	for name, mutate := range map[string]func(*server.CurrentLinks){
		"source":             func(v *server.CurrentLinks) { v.Source = "other" },
		"no sample":          func(v *server.CurrentLinks) { v.SampledAt = nil },
		"expired":            func(v *server.CurrentLinks) { v.ServerTime = until },
		"wrong monitor":      func(v *server.CurrentLinks) { v.Links[2].ObserverServer = false },
		"self":               func(v *server.CurrentLinks) { v.Links[0].Target = v.Source },
		"duplicate":          func(v *server.CurrentLinks) { v.Links[0].Target = "b" },
		"forged ID":          func(v *server.CurrentLinks) { v.Nodes[0].ID = "unknown" },
		"duplicate label ID": func(v *server.CurrentLinks) { v.Nodes[1].ID = "b" },
		"terminal injection": func(v *server.CurrentLinks) { v.Nodes[2].MachineName = "\x1b[31m" },
		"token":              func(v *server.CurrentLinks) { v.Nodes[2].MachineName = "tskey-private" },
		"bad activity":       func(v *server.CurrentLinks) { v.Links[1].Activity = "invalid" },
		"bad path":           func(v *server.CurrentLinks) { v.Links[0].Path = protocol.PathTypeDERP },
		"missing time":       func(v *server.CurrentLinks) { v.Links[0].ObservedAt = nil },
		"expired selection":  func(v *server.CurrentLinks) { v.Links[0].PathUntil = &now },
		"unknown evidence":   func(v *server.CurrentLinks) { v.Links[0].Evidence = protocol.SourceUnknown },
		"unobserved path":    func(v *server.CurrentLinks) { v.Links[2].PathUntil = &until },
		"extended lifetime":  func(v *server.CurrentLinks) { end := until.Add(time.Second); v.FreshUntil = &end },
		"future lifetime": func(v *server.CurrentLinks) {
			start, end := now.Add(time.Minute), now.Add(2*time.Minute)
			v.SampledAt, v.FreshUntil = &start, &end
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := fixture()
			mutate(&bad)
			if s, err := formatLinks(bad, ns, true); !errors.Is(err, errLinks) || s != "" {
				t.Fatal("accepted a malformed or unsafe topology")
			}
		})
	}
}

func TestLiteLinksArguments(t *testing.T) {
	for _, arg := range []string{"", "--all", "--list=true", "anything", "../other"} {
		if err := run(t.Context(), []string{"lite-links", t.TempDir(), arg}); !errors.Is(err, errProfile) {
			t.Fatal("unsupported links argument")
		}
	}
}
