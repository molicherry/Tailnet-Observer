package full

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPassiveDelta(t *testing.T) {
	a := Reading{Received: 490, Missing: 7, Pongs: 2, Path: protocol.PathTypeDirectIPv4, RTTUS: []uint32{999, 600}}
	b := Reading{Received: 589, Missing: 8, Pongs: 5, Path: protocol.PathTypeDirectIPv4, RTTUS: []uint32{999, 600, 5000, 9000, 6000}}
	d := PassiveDelta(a, b, 2)
	if d == nil || d.Positions != 100 || d.Missing != 1 || d.SinceNS != 2 || d.Limited || len(d.RTTUS) != 3 || d.RTTUS[0] != 5000 {
		t.Fatalf("unexpected interval %+v", d)
	}
	b.RTTUS[2] = 7000
	if d.RTTUS[0] != 5000 {
		t.Fatal("shared mutable timing data")
	}
	for _, bad := range []Reading{a, {}, {Received: 490, Missing: 6, Pongs: 3, Path: protocol.PathTypeUnknown},
		{Received: 489, Missing: 7, Pongs: 3, Path: protocol.PathTypeUnknown},
		{Received: 800, Missing: 7, Pongs: 1, Path: protocol.PathTypeUnknown},
		{Received: math.MaxUint64, Missing: 7, Pongs: 2, Path: protocol.PathTypeUnknown},
		{Received: 500, Missing: 7, Pongs: 3, Path: protocol.PathTypeDERP, RTTUS: []uint32{1}}} {
		if PassiveDelta(a, bad, 0) != nil {
			t.Fatal("invented passive observation")
		}
	}
	b.Path, b.RTTUS = protocol.PathTypePeerRelay, []uint32{80}
	if x := PassiveDelta(a, b, 0); x == nil || !x.Limited || x.Path != b.Path || len(x.RTTUS) != 1 {
		t.Fatal("did not isolate new path")
	}
}

func TestPassiveCursorRequiresNegotiationAndContinuousFrames(t *testing.T) {
	base := time.Now().UTC()
	for _, scenario := range []string{"ok", "old-server", "old-daemon", "restart", "retired", "other-session", "other-namespace", "gap", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			var cursor Cursor
			for i := 0; i < 2; i++ {
				b, f := captureInput(base.Add(time.Duration(i)*30*time.Second), uint64(i+1))
				f.Cursor, f.Events = 0, nil
				b.Node.LatestDiagnostic.MonotonicOffsetNS += int64(i) * int64(30*time.Second)
				r := Reading{Received: 10 + uint64(98*i), Missing: uint64(2 * i), Pongs: 2 + uint64(i), Path: protocol.PathTypeDirectIPv6, RTTUS: []uint32{10, 20}}
				f.Quality = map[string]Reading{"peer": r, "gone": r}
				if i == 1 {
					cursor.IncludePassive = scenario != "old-server"
					switch scenario {
					case "old-daemon":
						f.Quality = nil
					case "restart":
						f.Source = "mc-00000000000000000000000000000001"
					case "retired":
						p := f.Peers["peer"]
						p.Generation++
						f.Peers["peer"] = p
					case "other-session":
						b.IdempotencyKey.SessionID = "other"
					case "other-namespace":
						b.TargetNamespaceKey = "new-target"
					case "gap":
						b.Node.LatestDiagnostic.MonotonicOffsetNS += int64(30 * time.Second)
					case "expired":
						b.Node.Peers[0].Presence.KeyExpired = true
						b.Node.Peers[0].Activity = protocol.ActivityUnknown
					}
				}
				if err := cursor.Attach(b, f); err != nil {
					t.Fatal(err)
				}
				if _, ok := b.Node.Core.Peers["gone"]; ok {
					t.Fatal("retired peer in batch")
				}
				got := b.Node.Core.Peers["peer"].Passive
				if i == 0 || scenario != "ok" {
					if got != nil {
						t.Fatal("crossed scope or baseline")
					}
					continue
				}
				if got == nil || got.Missing != 2 || got.Positions != 100 || len(got.RTTUS) != 1 || got.RTTUS[0] != 20 || b.Node.ProbeMode != protocol.ProbeModePassive || len(b.Events) > 0 {
					t.Fatalf("passive=%+v", got)
				}
				raw, err := protocol.EncodeBatchJSON(b)
				if err != nil || bytes.Contains(raw, []byte("Pongs")) {
					t.Fatal("local history leaked or encoding failed", err)
				}
				decoded, err := protocol.DecodeBatchJSON(bytes.NewReader(raw))
				if err != nil || !ingest.ValidBatch(decoded) {
					t.Fatal("wire round trip", err)
				}
				got.SinceNS = b.Node.LatestDiagnostic.MonotonicOffsetNS
				if ingest.ValidBatch(b) {
					t.Fatal("future interval accepted")
				}
			}
		})
	}
}

func TestPassiveReadingRequiresCounters(t *testing.T) {
	var r Reading
	if json.Unmarshal([]byte(`{"Missing":3,"Pongs":0,"Path":"unknown"}`), &r) == nil {
		t.Fatal("absent counter became zero")
	}
}
