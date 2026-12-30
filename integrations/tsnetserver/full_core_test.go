//go:build linux || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

type coreTransport func(*http.Request) (*http.Response, error)

func (f coreTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReadFullCore(t *testing.T) {
	paths := map[protocol.PathType]protocol.PathCounters{}
	for _, k := range protocol.CorePaths() {
		paths[k] = protocol.PathCounters{}
	}
	frame := full.Frame{Revision: ingest.FullRevision, Self: "host", Source: "mc-" + strings.Repeat("c", 32),
		Peers: map[string]protocol.CorePeer{"peer": {Generation: 4, Selected: protocol.PathTypeUnknown, Paths: paths}}}
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	good := string(raw)
	payload := good
	status, calls := 200, 0
	lc := &local.Client{OmitAuth: true, Transport: coreTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != "http://local-tailscaled.sock/localapi/v0/observer/full" || r.Header.Get("Authorization") != "" ||
			r.Header.Get(full.PassiveHeader) != "1" || r.Header.Get(protocol.RelaysHeader) != "1" {
			t.Fatal("unexpected local operation")
		}
		return &http.Response{StatusCode: status, Request: r, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	if f, err := readFullCore(t.Context(), lc, "host"); err != nil || f.Source != frame.Source || len(f.Peers) != 1 {
		t.Fatal("expected local projection", err)
	}
	payload = strings.Replace(good, ingest.FullRevision, ingest.WindowsFullRevision, 1)
	if f, err := readFullCore(t.Context(), lc, "host"); (err == nil) != windowsFullBuild || (err == nil && f.Revision != ingest.WindowsFullRevision) {
		t.Fatal("platform-specific local projection", err)
	}
	current := frame
	current.Revision, current.LinuxProfile = ingest.LinuxFullRevision, ingest.LinuxFullVersion
	raw, err = json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	payload = string(raw)
	if f, err := readFullCore(t.Context(), lc, "host"); (err == nil) == windowsFullBuild || (err == nil && f.LinuxProfile != ingest.LinuxFullVersion) {
		t.Fatal("platform-specific Linux projection", err)
	}
	payload = strings.Replace(payload, ingest.LinuxFullVersion, "unexpected", 1)
	if _, err := readFullCore(t.Context(), lc, "host"); err != full.ErrCore {
		t.Fatal("unrecognized Linux projection")
	}
	payload = good
	if _, err := readFullCore(t.Context(), lc, "another"); !errors.Is(err, full.ErrCore) {
		t.Fatal("wrong identity")
	}
	for _, bad := range []string{
		good + "{}", `{"extra":true,` + good[1:], strings.Replace(good, `"rx_bytes":0`, `"rx_bytes":null`, 1),
		strings.Replace(good, `"tx_bytes":0,`, "", 1), strings.Replace(good, `"tx_bytes":0`, `"tx_bytes":-1`, 1),
		strings.Replace(good, "unknown", "mixed", 1), good + strings.Repeat(" ", protocol.MaxUncompressedBatchBytes),
	} {
		payload = bad
		if _, err := readFullCore(t.Context(), lc, "host"); err != full.ErrCore {
			t.Fatal("unexpected local response accepted")
		}
	}
	payload = good
	for _, code := range []int{404, 403, 500} {
		status = code
		if _, err := readFullCore(t.Context(), lc, "host"); err != full.ErrCore {
			t.Fatal("LocalAPI failure ignored")
		}
	}
	before := calls
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readFullCore(ctx, lc, "host"); err == nil || calls != before {
		t.Fatal("ignored cancellation")
	}
	if _, err := readLocalCore(t.Context(), lc, "other"); err == nil || calls != before {
		t.Fatal("arbitrary LocalAPI operation")
	}
}

func TestPassiveHistorySummary(t *testing.T) {
	p := history.LatestPassive(&protocol.PassiveInterval{Positions: 100, Missing: 1, Path: protocol.PathTypeDirectIPv6, RTTUS: []uint32{11000, 16000}}, 0)
	var out strings.Builder
	if p == nil || !validPassive(p, 1) || printPassive(&out, p) != nil {
		t.Fatal("missing valid history")
	}
	for _, want := range []string{"inbound tunnel loss estimate 1% (1/100)", "direct_ipv6", "P50 11 ms", "P99 16 ms", "jitter 5 ms", "Application loss unknown"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal("missing", want)
		}
	}
	p.Missing = 0
	if validPassive(p, 1) {
		t.Fatal("incorrect loss ratio")
	}
	p = history.LatestPassive(&protocol.PassiveInterval{Path: protocol.PathTypePeerRelay, RTTUS: []uint32{16000}}, 0)
	out.Reset()
	if !validPassive(p, 1) || printPassive(&out, p) != nil || !strings.Contains(out.String(), "loss estimate unknown") || !strings.Contains(out.String(), "jitter unknown") {
		t.Fatal("unknown loss or jitter became zero")
	}
	p.Paths[0].Path = protocol.PathTypeDERP
	if validPassive(p, 1) {
		t.Fatal("DERP heartbeat invented")
	}
}

func TestFullHistoryFilter(t *testing.T) {
	now := time.Now().UTC()
	r := server.LinkHistory{Report: history.Report{Start: now.Add(-time.Hour), End: now, Samples: 2, Traffic: &history.TrafficReport{Intervals: 1, CoveredMS: 30000}}}
	for _, p := range protocol.CorePaths() {
		r.Traffic.Paths = append(r.Traffic.Paths, history.PathTotal{Path: p})
	}
	if !validTraffic(r, true) || validTraffic(r, false) {
		t.Fatal("wrong scope")
	}
	r.Traffic.Events = []history.CoreChange{{At: now, Previous: protocol.PathTypeDERP, Current: protocol.PathTypeDirectIPv4, Event: protocol.EventPathDegraded}}
	if validTraffic(r, true) {
		t.Fatal("incorrect evidence class")
	}
	r.Traffic.Events[0].Event = protocol.EventPathRecovered
	if !validTraffic(r, true) {
		t.Fatal("recovery")
	}
	r.Traffic.Paths[0].Path = protocol.PathTypeMixed
	if validTraffic(r, true) {
		t.Fatal("invalid counter category")
	}
}
