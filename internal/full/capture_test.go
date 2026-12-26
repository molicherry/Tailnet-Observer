package full

import (
	"crypto/sha256"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func captureInput(at time.Time, seq uint64) (*protocol.TelemetryBatch, Frame) {
	ns := protocol.NamespaceBinding{ServerNodeID: "server", TailnetID: "network", ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	id, ns := ingest.WriterIdentity(ns, "host", sha256.Sum256([]byte("writer")), true)
	c := protocol.Capabilities{CanReadPathKind: true}
	d := &protocol.DiagnosticSnapshot{NodeID: "host", CapturedAt: at, BootID: "boot", SnapshotID: "capture", MonotonicOffsetNS: int64(2 * time.Minute),
		Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown, Capabilities: c, TransportMode: ns.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty}
	b := &protocol.TelemetryBatch{SchemaVersion: protocol.CurrentSchemaVersion, TargetNamespaceKey: ns.Key(), BatchID: "capture", BootID: "boot", IdempotencyKey: protocol.IdempotencyKey{AgentID: id, InstanceID: ns.InstanceID, SessionID: "session", Sequence: seq},
		Node: protocol.NodeSnapshot{Binding: protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", NodeID: "host", TailnetID: "network", TailnetIPv4: "100.64.0.5"}, OS: "linux",
			AgentMode: protocol.AgentModeLite, Lifecycle: d.Lifecycle, Reporting: d.Reporting, Capabilities: c, LatestDiagnostic: d, ProbeMode: protocol.ProbeModePassive,
			Peers: []protocol.PeerLinkSample{{PeerNodeID: "peer", Activity: protocol.ActivityActive}, {PeerNodeID: "idle", Activity: protocol.ActivityIdle}, {PeerNodeID: "absent", Activity: protocol.ActivityActive}}}}
	p := protocol.CorePeer{Generation: 7, Selected: protocol.PathTypeDERP, Paths: make(map[protocol.PathType]protocol.PathCounters)}
	for _, k := range protocol.CorePaths() {
		p.Paths[k] = protocol.PathCounters{TxBytes: math.MaxUint64}
	}
	return b, Frame{Self: "host", Revision: ingest.FullRevision, Source: "mc-" + strings.Repeat("f", 32), Peers: map[string]protocol.CorePeer{"peer": p, "idle": p, "gone": p},
		Cursor: 1, Events: []Change{{Initial: true, Peer: "peer", At: at.Add(-time.Second), AgeNS: int64(time.Second), Sequence: 1, Previous: protocol.PathTypeUnknown, Current: protocol.PathTypeDERP}}}
}

func TestAndroidFullHasItsOwnProfile(t *testing.T) {
	for revision, profile := range map[string]string{
		ingest.FullRevision:        ingest.AndroidLegacyVersion,
		ingest.WindowsFullRevision: ingest.AndroidFullVersion,
	} {
		b, f := captureInput(time.Now().UTC(), 1)
		f.Revision, b.Node.OS = revision, "android"
		if err := new(Cursor).Attach(b, f); err != nil || !ingest.ValidBatch(b) ||
			b.Node.AgentMode != protocol.AgentModeFull || b.Node.AgentVersion != profile ||
			b.Node.UpstreamCommit != revision || b.Node.Underlay != nil {
			t.Fatalf("invalid Android Full profile %s: %v", profile, err)
		}
		for _, other := range []string{ingest.FullVersion, ingest.WindowsFullVersion, ingest.EmbeddedVersion, ingest.AndroidLegacyVersion, ingest.AndroidFullVersion} {
			b.Node.AgentVersion = other
			if other != profile && ingest.ValidBatch(b) {
				t.Fatal("accepted another profile", other)
			}
		}
		b.Node.AgentVersion = profile
		for _, other := range []string{ingest.FullRevision, ingest.WindowsFullRevision, ingest.EmbeddedRevision, ""} {
			b.Node.UpstreamCommit = other
			if other != revision && ingest.ValidBatch(b) {
				t.Fatal("accepted an incompatible core", other)
			}
		}
	}
	if ingest.FullRevisionFor("android", ingest.EmbeddedRevision) || ingest.FullRevisionFor("android", "") {
		t.Fatal("accepted a foreign Android core")
	}
}

func TestFullPlatformDoesNotChangeWithinASession(t *testing.T) {
	for _, pair := range [][2]string{{"android", "linux"}, {"linux", "android"}, {"windows", "android"}, {"android", "windows"}} {
		var cursor Cursor
		b, f := captureInput(time.Now().UTC(), 1)
		b.Node.OS = pair[0]
		if err := cursor.Attach(b, f); err != nil {
			t.Fatal(pair, err)
		}
		b, f = captureInput(time.Now().UTC(), 2)
		b.Node.OS = pair[1]
		if cursor.Attach(b, f) != ErrCore || b.Node.Core != nil || cursor.platform != pair[0] {
			t.Fatal("platform switch in one process", pair)
		}
	}
}

func TestRelayCaptureRequiresPrivateNegotiationAndActivePeer(t *testing.T) {
	now := time.Now().UTC()
	for _, enabled := range []bool{false, true} {
		c := Cursor{IncludeRelays: enabled}
		b, f := captureInput(now, 1)
		if err := c.Attach(b, f); err != nil {
			t.Fatal(err)
		}
		b, f = captureInput(now, 2)
		p := f.Peers["peer"]
		p.RelayName = "lab/1a"
		f.Peers["peer"], f.Peers["idle"] = p, p
		f.Cursor = 2
		f.Events = []Change{{Peer: "peer", Sequence: 2, At: now, Previous: protocol.PathTypePeerRelay, PreviousRelay: "hop", Current: protocol.PathTypeDERP, CurrentRelay: "lab/1b"}}
		if err := c.Attach(b, f); err != nil || !ingest.ValidBatch(b) || len(b.Events) != 1 {
			t.Fatal("unexpected capture error", err)
		}
		e := b.Events[0].Path
		if (b.Node.Core.Peers["peer"].RelayName == "lab/1a") != enabled || b.Node.Core.Peers["idle"].RelayName != "" ||
			(e.CurrentRelay == "lab/1b") != enabled || (e.PreviousRelay == "hop") != enabled {
			t.Fatal("legacy, idle or historical selection received another path's label")
		}
		if !enabled {
			raw, err := json.Marshal(b)
			if err != nil || strings.Contains(string(raw), "relay_name") || strings.Contains(string(raw), "previous_relay") || strings.Contains(string(raw), "current_relay") {
				t.Fatal("legacy envelope gained relay fields")
			}
		}
	}
}

func TestCursorFilteringAndNewCoreBaseline(t *testing.T) {
	now := time.Now().UTC()
	b, f := captureInput(now, 1)
	var c Cursor
	if err := c.Attach(b, f); err != nil || len(b.Events) != 0 || b.Node.Core.EventGap || len(b.Node.Core.Peers) != 2 || !b.Node.Peers[0].Observed ||
		b.Node.Peers[1].Observed || b.Node.Peers[1].PathType != protocol.PathTypeUnknown || b.Node.Peers[2].Observed {
		t.Fatal("first capture", err)
	}
	b, f = captureInput(now, 2)
	f.Cursor = 4
	f.Dropped = 1
	f.Events = append(f.Events,
		Change{Peer: "gone", At: now, Sequence: 2, Previous: protocol.PathTypeUnknown, Current: protocol.PathTypeDirectIPv4},
		Change{Peer: "peer", At: now, Sequence: 3, AgeNS: int64(20 * time.Second), Previous: protocol.PathTypeUnknown, Current: protocol.PathTypeDirectIPv4},
		Change{Peer: "peer", At: now, Sequence: 4, Previous: protocol.PathTypeUnknown, Current: protocol.PathTypeDERP})
	// A later re-selection after losing the path is not a first negotiation.
	if err := c.Attach(b, f); err != nil || !b.Node.Core.EventGap || len(b.Events) != 1 || b.Events[0].Event != protocol.EventPathChanged ||
		b.Events[0].Sequence != 2 || b.Events[0].ReasonCode != "unknown" || !ingest.ValidBatch(b) {
		t.Fatal("invalid chronology or cursor", err)
	}
	b, f = captureInput(now, 3)
	if c.Attach(b, f) != ErrCore {
		t.Fatal("journal rewind")
	}
	f.Source = "mc-" + strings.Repeat("b", 32)
	if err := c.Attach(b, f); err != nil || !b.Node.Core.EventGap || len(b.Events) != 0 {
		t.Fatal("no new baseline", err)
	}
	b, f = captureInput(now, 4)
	f.Source = c.source
	f.Cursor += ingest.MaxCoreChanges + 1
	if err := c.Attach(b, f); err != nil || !b.Node.Core.EventGap {
		t.Fatal("bounded journal overwrite", err)
	}
}

func TestEmbeddedProjectionClock(t *testing.T) {
	captured := time.Now()
	const lag = 50 * time.Millisecond
	fixture := func() (*protocol.TelemetryBatch, Frame, Cursor) {
		b, f := captureInput(captured.UTC(), 2)
		ns := protocol.NamespaceBinding{ServerNodeID: "server", TailnetID: "network", ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
		id, ns := ingest.IdentityForMode(ns, f.Self, sha256.Sum256([]byte("projected")), protocol.AgentModeEmbedded)
		b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = id, ns.InstanceID, ns.Key()
		b.Node.OS = "android"
		f.Revision, f.Dials = ingest.EmbeddedRevision, &DialCounts{}
		f.AgeMeasuredAt = captured.Add(-lag)
		f.Events[0].AgeNS = int64(time.Second - lag)
		return b, f, Cursor{source: f.Source}
	}
	t.Run("valid", func(t *testing.T) {
		b, f, c := fixture()
		raw, err := json.Marshal(f)
		if err != nil || strings.Contains(string(raw), "AgeMeasuredAt") {
			t.Fatal("local reference crossed the daemon boundary", err)
		}
		if err := c.AttachAt(b, f, captured); err != nil || len(b.Events) != 1 || b.Node.Core.EventGap ||
			b.Events[0].MonotonicOffsetNS != b.Node.LatestDiagnostic.MonotonicOffsetNS-int64(time.Second) ||
			!b.Events[0].ObservedAt.Equal(f.Events[0].At) || !ingest.ValidBatch(b) {
			t.Fatal("wrong projection instant", err)
		}
	})
	for name, offset := range map[string]time.Duration{
		"future": time.Nanosecond,
		"stale":  -ingest.MaxCoreEventAge,
	} {
		t.Run(name, func(t *testing.T) {
			b, f, c := fixture()
			f.AgeMeasuredAt = captured.Add(offset)
			if c.AttachAt(b, f, captured) != ErrCore || b.Node.Core != nil || c.last != 0 {
				t.Fatal("invalid projection instant advanced the cursor")
			}
		})
	}
	t.Run("unmatched-capture", func(t *testing.T) {
		b, f, c := fixture()
		if c.Attach(b, f) != ErrCore || c.AttachAt(b, f, captured.Add(time.Nanosecond)) != ErrCore || c.last != 0 || b.Node.Core != nil {
			t.Fatal("missing or different batch instant accepted")
		}
	})
	for name, age := range map[string]int64{
		"wall-clock-jump":    int64(2*time.Second - lag + time.Nanosecond),
		"expires-in-transit": int64(ingest.MaxCoreEventAge - lag),
		"overflow":           math.MaxInt64,
	} {
		t.Run(name, func(t *testing.T) {
			b, f, c := fixture()
			f.Events[0].AgeNS = age
			if name == "expires-in-transit" {
				f.Events[0].At = captured.UTC().Add(-ingest.MaxCoreEventAge + time.Nanosecond)
			}
			if err := c.AttachAt(b, f, captured); err != nil || len(b.Events) != 0 || !b.Node.Core.EventGap || c.last != 1 {
				t.Fatal("invalid age was not isolated", err)
			}
		})
	}
}

func TestCursorDetectsFilteredJournalEntries(t *testing.T) {
	now := time.Now().UTC()
	for _, test := range []struct {
		name string
		rows []uint64
		gap  bool
	}{
		{"complete", []uint64{1, 2, 3, 4}, false},
		{"old row already gone", []uint64{2, 3, 4}, false},
		{"head", []uint64{3, 4}, true},
		{"middle", []uint64{2, 4}, true},
		{"tail", []uint64{1, 2, 3}, true},
		{"empty", nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			b, f := captureInput(now, 2)
			c := Cursor{source: f.Source, last: 1}
			e := f.Events[0]
			f.Cursor, f.Events = 4, nil
			want := 0
			for _, seq := range test.rows {
				e.Sequence = seq
				f.Events = append(f.Events, e)
				if seq > 1 {
					want++
				}
			}
			if err := c.Attach(b, f); err != nil || b.Node.Core.EventGap != test.gap || len(b.Events) != want {
				t.Fatalf("incorrect filtered interval, err=%v", err)
			}
			next, _ := captureInput(now, b.IdempotencyKey.Sequence+1)
			if err := c.Attach(next, f); err != nil || next.Node.Core.EventGap || len(next.Events) != 0 {
				t.Fatal("previous interval leaked into next heartbeat", err)
			}
		})
	}
}

func TestFrameValidation(t *testing.T) {
	for name, mutate := range map[string]func(*Frame){
		"self":     func(f *Frame) { f.Self = "wrong" },
		"source":   func(f *Frame) { f.Source = "device" },
		"revision": func(f *Frame) { f.Revision = "later" },
		"nil":      func(f *Frame) { f.Peers = nil },
		"loop":     func(f *Frame) { f.Peers["host"] = f.Peers["peer"] },
		"counter":  func(f *Frame) { delete(f.Peers["peer"].Paths, protocol.PathTypeDERP) },
		"cursor":   func(f *Frame) { f.Cursor = 0 },
		"age":      func(f *Frame) { f.Events[0].AgeNS = -1 },
		"anchor":   func(f *Frame) { f.AgeMeasuredAt = time.Now() },
		"order":    func(f *Frame) { f.Events = append(f.Events, f.Events[0]) },
		"reason":   func(f *Frame) { f.Events[0].Current = protocol.PathTypeMixed },
		"unknown":  func(f *Frame) { f.Events[0].Peer = "removed" },
		"capacity": func(f *Frame) { f.Events = make([]Change, ingest.MaxCoreChanges+1) },
	} {
		t.Run(name, func(t *testing.T) {
			b, f := captureInput(time.Now().UTC(), 1)
			mutate(&f)
			var c Cursor
			if f.Valid("host") || c.Attach(b, f) != ErrCore || c.source != "" {
				t.Fatal("invalid frame accepted")
			}
		})
	}
}

func TestFullProfileRejectsAdditionalData(t *testing.T) {
	now := time.Now().UTC()
	for name, mutate := range map[string]func(*protocol.TelemetryBatch){
		"non-linux":      func(b *protocol.TelemetryBatch) { b.Node.OS = "windows" },
		"wrong instance": func(b *protocol.TelemetryBatch) { b.IdempotencyKey.InstanceID = "lite" },
		"outside map":    func(b *protocol.TelemetryBatch) { b.Node.Core.Peers["removed"] = b.Node.Core.Peers["peer"] },
		"unapproved":     func(b *protocol.TelemetryBatch) { b.IdempotencyKey.AgentID = "writer" },
		"metadata":       func(b *protocol.TelemetryBatch) { b.Events[0].Message = "extra" },
		"source":         func(b *protocol.TelemetryBatch) { b.Events[0].CounterSourceID = "other" },
		"reason":         func(b *protocol.TelemetryBatch) { b.Events[0].ReasonCode = "guessed" },
		"sequence":       func(b *protocol.TelemetryBatch) { b.Events[0].Sequence++ },
		"path":           func(b *protocol.TelemetryBatch) { b.Node.Peers[0].PathType = protocol.PathTypePeerRelay },
		"timestamp":      func(b *protocol.TelemetryBatch) { b.Events[0].ObservedAt = now.Add(time.Second) },
		"monotonic":      func(b *protocol.TelemetryBatch) { b.Events[0].MonotonicOffsetNS = 0 },
		"extra":          func(b *protocol.TelemetryBatch) { b.Node.CoreRef = b.Node.Core.SourceID },
	} {
		t.Run(name, func(t *testing.T) {
			b, f := captureInput(now, 2)
			c := Cursor{source: f.Source}
			if err := c.Attach(b, f); err != nil || len(b.Events) != 1 {
				t.Fatal(err)
			}
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			var result protocol.TelemetryBatch
			if json.Unmarshal(raw, &result) != nil || !ingest.ValidBatch(&result) || result.Node.Core.Peers["peer"].Paths[protocol.PathTypeDERP].TxBytes != math.MaxUint64 {
				t.Fatal("round trip")
			}
			mutate(&result)
			if ingest.ValidBatch(&result) {
				t.Fatal("invalid full batch accepted")
			}
		})
	}
}
