package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPrivatePassiveSnapshot(t *testing.T) {
	st, peer := fixture()
	initial, err := summarize(st, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	paths := map[protocol.PathType]protocol.PathCounters{}
	for _, k := range protocol.CorePaths() {
		paths[k] = protocol.PathCounters{}
	}
	id := string(peer.ID)
	f := full.Frame{Revision: ingest.FullRevision, Self: string(st.Self.ID), Source: "mc-" + strings.Repeat("a", 32),
		Peers:   map[string]protocol.CorePeer{id: {Generation: 1, Selected: protocol.PathTypeDirectIPv6, Paths: paths}},
		Quality: map[string]full.Reading{id: {Received: 99, Missing: 1, Path: protocol.PathTypeDirectIPv6, Pongs: 2, RTTUS: []uint32{23000, 26000}}}}
	lc := localClient(nil)
	state, _ := fixture()
	net := &full.CachedNetwork{At: time.Now().UTC(), UDP4: "reply", Regions4: 2, UDP6: "no-reply", Mapping: "varies", UPnP: "unseen", PMP: "detected", PCP: "unknown"}
	hits := 0
	lc.Transport = localOnly{fakeTransport(func(req *http.Request) (*http.Response, error) {
		hits++
		var body any
		switch req.Method + " " + req.URL.RequestURI() {
		case "GET /localapi/v0/status":
			body = state
		case "GET /localapi/v0/observer/full":
			if req.Header.Get(full.PassiveHeader) != "1" || req.Header.Get(protocol.RelaysHeader) != "1" || req.Header.Get(full.NetworkHeader) != full.NetworkFormat {
				t.Fatal("missing local opt-in")
			}
			body = struct {
				full.Frame
				Network *full.CachedNetwork `json:",omitempty"`
			}{f, net}
		default:
			t.Fatal("unexpected network operation")
		}
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		return &http.Response{StatusCode: 200, Request: req, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}
	read := func() *localReading {
		t.Helper()
		v, _, err := snapshotWithLinks(t.Context(), lc, initial, st, nil)
		if err != nil || len(v.Devices) != 1 {
			t.Fatal("snapshot", err)
		}
		if net == nil || !net.ValidAt(time.Now()) {
			if v.Environment != "" {
				t.Fatal("invented network details")
			}
		} else {
			for _, expected := range []string{"IPv4 收到回应（2 个区域）", "IPv6 本次未见回应", "随目标变化", "UPnP 本次未发现", "NAT-PMP 发现", "PCP 未知"} {
				if !strings.Contains(v.Environment, expected) {
					t.Fatalf("missing %s", expected)
				}
			}
		}
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		for _, private := range []string{"private-placeholder", "self-demo", "test-domain", f.Source, id} {
			if bytes.Contains(raw, []byte(private)) {
				t.Fatal("exposed source identity")
			}
		}
		return v.Devices[0].Passive
	}
	first := read()
	if first == nil || first.Received != 99 || first.Missing != 1 || len(first.Slot) != 32 || hits != 2 {
		t.Fatal("missing evidence")
	}
	if a := read(); a == nil || a.Slot != first.Slot {
		t.Fatal("unstable slot")
	}
	p := f.Peers[id]
	p.Generation++
	f.Peers[id] = p
	if a := read(); a == nil || a.Slot == first.Slot {
		t.Fatal("old generation reused")
	}
	net.At = time.Now().UTC().Add(-15 * time.Minute)
	if read() == nil {
		t.Fatal("stale network result affected passive evidence")
	}
	net = nil
	if read() == nil {
		t.Fatal("legacy core lost traffic data")
	}
	f.Quality = nil
	if read() != nil {
		t.Fatal("legacy daemon invented quality")
	}
	for _, other := range state.Peer {
		other.Active, other.Online = true, true
	}
	p.Selected, p.RelayName = protocol.PathTypeDERP, "lab/2a"
	f.Peers[id] = p
	if v, _, e := snapshotWithLinks(t.Context(), lc, initial, st, nil); e != nil || len(v.Devices) != 1 || v.Devices[0].Route != "DERP 中继 · lab/2a" {
		t.Fatal("current path must be independent of a heartbeat sample")
	}
	net = &full.CachedNetwork{At: time.Now().UTC(), UDP4: "unknown", UDP6: "unknown", Mapping: "unknown", UPnP: "unknown", PMP: "unknown", PCP: "unknown"}
	state.Self.ID = "another"
	if _, _, err := snapshotWithLinks(t.Context(), lc, initial, st, nil); err == nil {
		t.Fatal("profile changed during the local read")
	}
}
