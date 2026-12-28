package history

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func relayFrame(cut time.Time, i int, direct, relay uint64) Sample {
	at := cut.Add(time.Duration(i) * 30 * time.Second)
	c := &CounterFrame{Generation: 1}
	c.Paths[0] = protocol.PathCounters{TxBytes: direct, TxPackets: direct}
	c.Paths[3] = protocol.PathCounters{TxBytes: relay, RxBytes: relay / 2, TxPackets: relay, RxPackets: relay / 2}
	return Sample{At: at, Received: at, Observed: at, Session: "s", Boot: "b", Sequence: int64(i + 10),
		OffsetNS: int64(i+10) * int64(30*time.Second), Kind: DERP, CoreSource: "core", Counters: c}
}

func TestRelayWindowUsageRequiresMeasuredDeltas(t *testing.T) {
	cut := time.Now().UTC().Truncate(time.Hour)
	s := []Sample{relayFrame(cut, -1, 10, 20), relayFrame(cut, 0, 30, 20), relayFrame(cut, 1, 35, 50)}
	before, err := RelayWindow(t.Context(), s, nil, cut.Add(-time.Hour), cut, false, false)
	if err != nil || before.KnownMS != 30000 || before.DERPMS != 30000 || before.UnknownMS != 3570000 ||
		before.Volume == nil || *before.Volume != (RelayVolume{"20", "0", "0", "0"}) {
		t.Fatal("a selection must not manufacture traffic", before, err)
	}
	after, err := RelayWindow(t.Context(), s, nil, cut, cut.Add(time.Hour), false, false)
	if err != nil || after.CoveredMS != 30000 || after.Volume == nil || *after.Volume != (RelayVolume{"35", "15", "30", "15"}) {
		t.Fatal("wrong direction or boundary", after, err)
	}
	partial, err := RelayWindow(t.Context(), s, nil, cut.Add(time.Second), cut.Add(time.Hour+time.Second), false, false)
	if err != nil || partial.Volume != nil || partial.KnownMS != 0 || partial.CoveredMS != 0 {
		t.Fatal("split a partial interval", partial, err)
	}
	// A journal discontinuity affects the path timeline. Independent
	// cumulative counters can still prove bytes in the same generation.
	s[2].EventGap = true
	r, err := RelayWindow(t.Context(), s, nil, cut, cut.Add(time.Hour), true, true)
	if err != nil || r.KnownMS != 0 || r.EventGaps != 1 || r.Volume == nil || r.Volume.DERPTx != "30" || !r.Limited || !r.ProbesLimited {
		t.Fatal(r, err)
	}
}

func TestRelayWindowRejectsBrokenPairsAndOverflow(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Hour)
	run := func(a, b Sample) RelayPeriod {
		p, err := RelayWindow(t.Context(), []Sample{a, b}, nil, at, at.Add(time.Hour), false, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, mutate := range []func(*Sample){
		func(b *Sample) { b.CoreSource = "new" },
		func(b *Sample) { b.Counters.Generation++ },
		func(b *Sample) { b.Session = "new" },
		func(b *Sample) { b.Counters.Paths[3].TxBytes = 0 },
		func(b *Sample) { b.Sequence++ },
		func(b *Sample) { b.GapBefore = true },
		func(b *Sample) { b.At = b.At.Add(20 * time.Second) },
	} {
		a, b := relayFrame(at, 0, 80, 90), relayFrame(at, 1, 180, 190)
		mutate(&b)
		r := run(a, b)
		if r.Volume != nil || r.CoveredMS != 0 || r.Breaks != 1 {
			t.Fatal("invented increments", r)
		}
	}
	r := run(relayFrame(at, 0, 0, 0), relayFrame(at, 1, math.MaxUint64, math.MaxUint64))
	if r.Volume == nil || r.Volume.Tx != "36893488147419103230" || r.Volume.DERPTx != "18446744073709551615" {
		t.Fatal("lost precision", r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RelayWindow(ctx, nil, nil, at, at.Add(time.Hour), false, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// R05 cannot be inferred from the selected path, the device's preferred
// region, an ICMP reply or a heartbeat near a successful Disco probe.
func TestRelayWindowDoesNotInferProbeRegionOrPath(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	frames := []Sample{relayFrame(at, 0, 0, 0), relayFrame(at, 1, 0, 20)}
	frames[1].Counters.Passive = &protocol.PassiveInterval{
		SinceNS: frames[0].OffsetNS, Path: protocol.PathTypeDirectIPv4, RTTUS: []uint32{12000, 16000},
	}
	ms := 150.0
	e := protocol.Event{
		ObservedAt: at.Add(15 * time.Second), Event: protocol.EventProbeCompleted,
		Source: protocol.SourceProbed, Severity: protocol.SeverityInfo, Confidence: protocol.ConfidenceHigh,
		ReasonCode: ingest.ProbeReasonFocus, RTTMs: &ms,
		Attributes: map[string]string{
			"method": "icmp", "outcome": ingest.ProbeReceived, "path": string(protocol.PathTypeUnknown),
			"attempt": "1", "hourly_session": "1",
		},
	}
	icmp, ok := ingest.ProbeResult(e)
	if !ok {
		t.Fatal("unattributed ICMP should be accepted")
	}
	e.Attributes["path"] = string(protocol.PathTypeDERP)
	if _, ok := ingest.ProbeResult(e); ok {
		t.Fatal("ICMP cannot prove a DERP path")
	}
	e.Attributes["method"] = "disco"
	disco, ok := ingest.ProbeResult(e)
	if !ok {
		t.Fatal("path-only Disco reply should be accepted")
	}
	for _, key := range []string{"home_derp", "derp_region_id", "relay_name"} {
		e.Attributes[key] = "1"
		if _, ok := ingest.ProbeResult(e); ok {
			t.Fatalf("accepted an unsupported %s hint as probe evidence", key)
		}
		delete(e.Attributes, key)
	}
	r, err := RelayWindow(t.Context(), frames, []ingest.ProbeFields{icmp, disco}, at, at.Add(time.Hour), false, false)
	if err != nil || r.DERPMS != 30000 || len(r.Probes) != 2 || r.Probes[0].DERP != nil ||
		r.Probes[1].DERP == nil || *r.Probes[1].DERP != (RelayRTT{Samples: 1, P50: ms, P95: ms}) {
		t.Fatal("only one reply proves DERP traversal", r, err)
	}
}

func TestRelayWindowSeparateProbeMethodsAndPaths(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Hour)
	probe := func(method, outcome string, ms float64, path protocol.PathType) ingest.ProbeFields {
		p := ingest.ProbeFields{Method: method, At: at, Outcome: outcome, Path: path}
		if ms != 0 {
			p.RTTMs = &ms
		}
		return p
	}
	before := probe("disco", ingest.ProbeReceived, 999, protocol.PathTypeDERP)
	before.At = at.Add(-time.Nanosecond)
	atEnd := before
	atEnd.At = at.Add(time.Hour)
	probes := []ingest.ProbeFields{before, atEnd,
		probe("disco", ingest.ProbeReceived, 60, protocol.PathTypeDERP),
		probe("icmp", ingest.ProbeReceived, 200, protocol.PathTypeUnknown),
		probe("disco", ingest.ProbeReceived, 99, protocol.PathTypeDirectIPv4),
		probe("disco", ingest.ProbeReceived, 40, protocol.PathTypeDERP),
		probe("disco", ingest.ProbeTimeout, 0, protocol.PathTypeUnknown),
		probe("icmp", ingest.ProbeUnavailable, 0, protocol.PathTypeUnknown),
	}
	r, err := RelayWindow(t.Context(), nil, probes, at, at.Add(time.Hour), false, false)
	if err != nil || r.Volume != nil || len(r.Probes) != 2 {
		t.Fatal(r, err)
	}
	icmp, disco := r.Probes[0], r.Probes[1]
	if icmp.Method != "icmp" || icmp.Sent != 1 || icmp.Received != 1 || icmp.Excluded != 1 || icmp.DERP != nil || icmp.All.P95 != 200 {
		t.Fatal(icmp)
	}
	if disco.Method != "disco" || disco.Sent != 4 || disco.Received != 3 || disco.All.P95 != 99 || disco.DERP.P50 != 40 || disco.DERP.P95 != 60 || disco.DERP.Samples != 2 {
		t.Fatal(disco)
	}
}
