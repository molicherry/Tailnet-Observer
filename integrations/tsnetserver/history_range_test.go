package main

import (
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"testing"
	"time"
)

func TestReaderTimeRange(t *testing.T) {
	ns := protocol.NamespaceBinding{LocalNodeID: "self", ServerNodeID: "monitor"}
	for _, args := range [][]string{{"lite-history", "dir", "--week"}, {"lite-history", "dir", "--range", "2025-01-01T00:00:00Z", "2025-01-08T00:00:00Z"}} {
		rest, filter, err := parseHistoryFilter(args)
		suffix, width := filter.parameters()
		if err != nil || len(rest) != 2 || suffix == "" || width != history.Week {
			t.Fatal("bad filter", err)
		}
		end := time.Date(2025, 1, 8, 0, 0, 0, 0, time.UTC)
		v, err := history.BuildWindow(t.Context(), nil, end.Add(-width), end, false, false)
		if err != nil {
			t.Fatal(err)
		}
		r := server.LinkHistory{Source: "self", Target: "peer", Report: v}
		if !validHistoryRange(r, ns, "peer", filter) || expectedHistory(r, ns, "peer") {
			t.Fatal("duration mismatch accepted")
		}
		r.Hours = r.Hours[:24]
		if validHistoryRange(r, ns, "peer", filter) {
			t.Fatal("truncated hours")
		}
	}
	for _, v := range []string{"invalid", "2025-01-01T00:00:01Z", "2025-01-02T00:00:00Z", "2023-01-02T00:00:00Z"} {
		if _, _, err := parseHistoryFilter([]string{"lite-history", "dir", "--range", v, "2025-01-02T00:00:00Z"}); err == nil {
			t.Fatal("invalid interval accepted")
		}
	}
}
