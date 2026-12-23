package storage

import (
	"crypto/sha256"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// T77/T78: an instant can be within a millisecond of a request boundary.
// Keep the requested precision for evidence. Only bucket durations use ms.
func TestCoreHistoryUsesReportedWindow(t *testing.T) {
	const peer = "peer.test"
	ctx := t.Context()
	boundary := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	start := boundary.Add(-30*time.Second + 500*time.Microsecond)
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) {
			s := mustOpen(t, filepath.Join(t.TempDir(), "history.sqlite"))
			id, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte("window fixture")), mode)
			if err := s.Register(ctx, id, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
				t.Fatal(err)
			}
			var cursor full.Cursor
			for i := 1; i <= 2; i++ {
				b := frameBatch(start, i)
				b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = id, ns.InstanceID, ns.Key()
				b.Node.OS = "linux"
				paths := map[protocol.PathType]protocol.PathCounters{}
				for _, k := range protocol.CorePaths() {
					paths[k] = protocol.PathCounters{}
				}
				paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: uint64(i * 100), TxPackets: uint64(i)}
				f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef",
					Peers: map[string]protocol.CorePeer{peer: {Generation: 1, Selected: protocol.PathTypeDirectIPv4, Paths: paths}}}
				if mode == protocol.AgentModeEmbedded {
					b.Node.OS = "android"
					f.Revision, f.Dials = ingest.EmbeddedRevision, &full.DialCounts{}
				}
				if i == 2 {
					f.Cursor = 1
					f.Events = []full.Change{{Peer: peer, Sequence: 1, At: b.Node.LatestDiagnostic.CapturedAt,
						Previous: protocol.PathTypeDERP, Current: protocol.PathTypeDirectIPv4}}
				}
				if err := cursor.Attach(b, f); err != nil {
					t.Fatal(err)
				}
				if i == 2 && mode == protocol.AgentModeEmbedded {
					if len(b.Events) != 1 {
						t.Fatalf("missing fixture selection, got %d events", len(b.Events))
					}
					b.Node.ProbeMode = protocol.ProbeModeAdaptive
					b.Node.Capabilities.CanRunActiveRTTProbe = true
					b.Node.LatestDiagnostic.Capabilities = b.Node.Capabilities
					p := b.Events[0]
					p.Sequence++
					p.Event, p.Path, p.Source = protocol.EventProbeCompleted, nil, protocol.SourceProbed
					p.Severity, p.ReasonCode = protocol.SeverityInfo, ingest.ProbeReasonFocus
					p.Attributes = map[string]string{"method": "disco", "attempt": "1", "hourly_session": "1",
						"outcome": ingest.ProbeTimeout, "path": string(protocol.PathTypeUnknown)}
					b.Events = append(b.Events, p)
					b.IdempotencyKey.Sequence = p.Sequence
				}
				saveFrame(t, s, b)
			}
			t.Run("future-within-millisecond", func(t *testing.T) {
				end := boundary.Add(750 * time.Microsecond)
				_, err := s.HistoryRange(t.Context(), ns, id, peer, end.Add(-time.Hour), end, end.Add(-time.Microsecond))
				if !errors.Is(err, ErrLinkUnavailable) {
					t.Fatal("future query accepted within a millisecond", err)
				}
			})
			last := start.Add(30 * time.Second)
			t.Run("private-events", func(t *testing.T) {
				wanted := 1
				if mode == protocol.AgentModeEmbedded {
					wanted++
				}
				for _, tc := range []struct {
					end   time.Time
					count int
				}{
					{last, 0}, {last.Add(time.Nanosecond), wanted}, {last.Add(time.Hour), wanted}, {last.Add(time.Hour + time.Nanosecond), 0},
				} {
					group, err := s.ActivityForVisiblePeers(t.Context(), ns, id, []string{peer}, last, tc.end)
					if err != nil || group == nil || group.Limited || len(group.Items) != tc.count {
						t.Fatalf("incorrect event coverage for %v: %+v %v", tc, group, err)
					}
					for i, v := range group.Items {
						if v.Target != peer || !v.At.Equal(last) || v.Severity != protocol.SeverityInfo {
							t.Fatal("wrong event evidence")
						}
						if i == tc.count-1 {
							if v.Event != protocol.EventPathRecovered || v.Previous != protocol.PathTypeDERP || v.Current != protocol.PathTypeDirectIPv4 || v.Outcome != "" {
								t.Fatal("lost path")
							}
						} else if v.Event != protocol.EventProbeCompleted || v.Method != "disco" || v.Outcome != ingest.ProbeTimeout || v.Current != "" || v.Previous != "" {
							t.Fatal("lost independent probe")
						}
					}
				}
			})
			t.Run("snapshot-quality", func(t *testing.T) {
				q, err := s.RecentQuality(t.Context(), ns, id, last, last.Add(time.Second))
				if err != nil {
					t.Fatal(err)
				}
				current := q[peer]
				if len(q) != 1 || current.Traffic == nil || current.Traffic.TxBytes != 100 || current.Traffic.TxPackets != 1 || current.Traffic.RxBytes != 0 || current.Traffic.CoveredMS != 30000 {
					t.Fatalf("missing exact interval %+v", current)
				}
				if mode == protocol.AgentModeEmbedded {
					if current.Probes == nil || current.Probes.Sent != 1 || current.Probes.LossPercent == nil || *current.Probes.LossPercent != 100 {
						t.Fatalf("missing probe %+v", current)
					}
				} else if current.Probes != nil {
					t.Fatal("invented measurements")
				}
				other := ns
				other.InstanceID = "other"
				q, err = s.RecentQuality(t.Context(), other, id, last, last.Add(time.Second))
				if err != nil || len(q) != 0 {
					t.Fatal("namespace leaked", err)
				}
				q, err = s.RecentQuality(t.Context(), ns, id, last.Add(time.Millisecond), last.Add(time.Hour+time.Second))
				if err != nil || len(q) != 0 {
					t.Fatal("mismatched interval or expired diagnostics", err)
				}
			})
			for _, tc := range []struct {
				name                            string
				end                             time.Time
				samples, pairs, changes, probes int
			}{
				{"not-yet", boundary.Add(-327 * time.Millisecond), 1, 0, 0, 0},
				{"before-last", last.Add(-time.Nanosecond), 1, 0, 0, 0},
				{"at-last", last, 2, 1, 1, 0},
				{"after-last", last.Add(time.Nanosecond), 2, 1, 1, 1},
				{"same-millisecond", boundary.Add(750 * time.Microsecond), 2, 1, 1, 1},
				{"next-millisecond", boundary.Add(time.Millisecond), 2, 1, 1, 1},
				{"at-first", start.Add(time.Hour), 2, 1, 1, 1},
				{"after-first", start.Add(time.Hour + time.Nanosecond), 1, 0, 1, 1},
				{"left-edge", start.Add(time.Hour + 250*time.Microsecond), 1, 0, 1, 1},
				{"event-at-start", last.Add(time.Hour), 1, 0, 1, 1},
				{"event-before-start", last.Add(time.Hour + time.Nanosecond), 0, 0, 0, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					r, err := s.HistoryRange(t.Context(), ns, id, peer, tc.end.Add(-time.Hour), tc.end, tc.end)
					if err != nil || r.Traffic == nil || r.Limited || r.ProbesLimited || r.Excluded != 0 {
						t.Fatal("missing history or incomplete result", err)
					}
					wantProbes := 0
					if mode == protocol.AgentModeEmbedded {
						wantProbes = tc.probes
					}
					if !r.Start.Equal(tc.end.Add(-time.Hour)) || !r.End.Equal(tc.end) || r.Samples != tc.samples ||
						r.Traffic.Intervals != tc.pairs || len(r.Traffic.Events) != tc.changes || len(r.Probes) != wantProbes {
						t.Fatalf("samples=%d intervals=%d changes=%d probes=%d", r.Samples, r.Traffic.Intervals, len(r.Traffic.Events), len(r.Probes))
					}
					if tc.pairs == 0 && len(r.Traffic.Paths) != 0 {
						t.Fatal("partial counter interval included")
					}
					if tc.pairs == 1 && (len(r.Traffic.Paths) != 4 || r.Traffic.Paths[0].TxBytes != 100) {
						t.Fatal("missing or duplicate counter delta")
					}
				})
			}
		})
	}
}
