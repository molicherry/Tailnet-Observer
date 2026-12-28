package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestCompareRelayOneSourceTwoAdjacentWindows(t *testing.T) {
	const peer = "peer.test"
	s := mustOpen(t, filepath.Join(t.TempDir(), "comparison.sqlite"))
	cut := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Hour)
	now := cut.Add(2 * time.Hour)
	seed := func(name string, factor uint64) (string, protocol.NamespaceBinding) {
		t.Helper()
		id, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte(name)), protocol.AgentModeFull)
		start := cut.Add(-time.Minute)
		if err := s.Register(t.Context(), id, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
			t.Fatal(err)
		}
		cur := full.Cursor{IncludeRelays: true}
		for i := 0; i < 5; i++ {
			b := frameBatch(start, i+1)
			b.Node.OS = "linux"
			b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = id, ns.InstanceID, ns.Key()
			paths := make(map[protocol.PathType]protocol.PathCounters)
			for _, path := range protocol.CorePaths() {
				paths[path] = protocol.PathCounters{}
			}
			n := uint64(i) * factor
			paths[protocol.PathTypeDERP] = protocol.PathCounters{TxBytes: 10 * n, RxBytes: 50 * n, TxPackets: n, RxPackets: n}
			paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: 100 * n, RxBytes: 150 * n, TxPackets: n, RxPackets: n}
			f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef",
				Peers: map[string]protocol.CorePeer{peer: {Generation: 1, Selected: protocol.PathTypeDERP, RelayName: "private/hub", Paths: paths}}}
			if err := cur.Attach(b, f); err != nil {
				t.Fatal(err)
			}
			saveFrame(t, s, b)
			if i == 2 {
				saveFrame(t, s, b)
			}
		}
		return id, ns
	}
	id, ns := seed("first", 1)
	// A second identity for the same physical node must not inflate the
	// original instance's counters.
	other, otherNS := seed("second", 20)
	r, err := s.CompareRelay(t.Context(), ns, id, peer, cut.Unix(), 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Before.Volume == nil || r.After.Volume == nil || r.Before.CoveredMS != 60000 || r.After.CoveredMS != 60000 ||
		r.Before.Volume.DERPTx != "20" || r.Before.Volume.Tx != "220" || r.Before.Volume.Rx != "400" ||
		r.After.Volume.DERPRx != "100" || r.After.Volume.DERPTx != "20" {
		t.Fatalf("bad scope or cut: %+v %+v", r.Before, r.After)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{id, ns.InstanceID, ns.TailnetID, "private/hub", "100.64.", "session", "mc-01234"} {
		if strings.Contains(string(raw), sensitive) {
			t.Fatal("unexpected internal identifier")
		}
	}
	for _, tc := range []struct {
		a, p string
		n    protocol.NamespaceBinding
	}{
		{other, peer, ns}, {id, peer, otherNS}, {id, "missing", ns}, {id, ns.LocalNodeID, ns}, {id, ns.ServerNodeID, ns}, {"agent", peer, testNS},
	} {
		if _, err := s.CompareRelay(t.Context(), tc.n, tc.a, tc.p, cut.Unix(), 1, now); !errors.Is(err, ErrLinkUnavailable) {
			t.Fatal("unsafe source or purpose", err)
		}
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := s.CompareRelay(ctx, ns, id, peer, cut.Unix(), 1, now); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestValidRelayRangeUsesOnlyCompleteRawWindows(t *testing.T) {
	end := time.Date(2026, 7, 22, 3, 0, 0, 0, time.UTC)
	if !ValidRelayRange(end.Add(-84*time.Hour).Unix(), 84, end) ||
		!ValidRelayRange(end.Add(-time.Hour).Unix(), 1, end) {
		t.Fatal("exact endpoint rejected")
	}
	for _, q := range []struct {
		cut   int64
		hours int
	}{
		{end.Unix(), 1}, {end.Add(-time.Hour).Unix(), 0}, {end.Add(-time.Hour).Unix(), 2},
		{end.Add(-84 * time.Hour).Unix(), 85}, {end.Add(-84*time.Hour - time.Minute).Unix(), 84},
		{end.Add(-time.Hour).Unix() - 1, 1}, {-60, 1}, {0, 1}, {9223372036854775800, 1},
	} {
		if ValidRelayRange(q.cut, q.hours, end) {
			t.Fatal(q)
		}
	}
	if ValidRelayRange(end.Add(-84*time.Hour).Unix(), 84, end.Add(time.Nanosecond)) {
		t.Fatal("partial raw interval")
	}
}
