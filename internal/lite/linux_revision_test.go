package lite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

func TestLinuxOldAndNewQueuesRetainExactProvenance(t *testing.T) {
	for _, counters := range []bool{true, false} {
		cfg, frame := coreFixture(t, counters)
		defer cfg.Token.Clear()
		ctx := t.Context()
		t.Run("before", func(t *testing.T) {
			if e := newSampler().sample(ctx, testOutbox(t, cfg), &cfg); e != nil {
				t.Fatal(e)
			}
		})
		frame.Revision, frame.LinuxProfile = ingest.LinuxFullRevision, ingest.LinuxFullVersion
		frame.Source = "mc-" + strings.Repeat("b", 32)
		q := testOutbox(t, cfg)
		if e := newSampler().sample(ctx, q, &cfg); e != nil {
			t.Fatal(e)
		}
		for i, want := range []string{ingest.FullVersion, ingest.LinuxFullVersion} {
			id, b, e := q.first(ctx, time.Now())
			if e != nil || b == nil || !ingest.ValidBatch(b) {
				t.Fatalf("record %d unavailable after upgrade: %v", i, e)
			}
			if counters && b.Node.AgentVersion != want || !counters && (b.Node.CoreRef == "" || b.Node.Core != nil) {
				t.Fatal("relabelled old sample or lost matching source")
			}
			if e := q.acknowledge(ctx, id); e != nil {
				t.Fatal(e)
			}
		}
		if _, b, e := q.first(ctx, time.Now()); e != nil || b != nil {
			t.Fatal("batch replayed twice")
		}
	}
}

func TestLinuxNeverJoinsSamplesAcrossProfiles(t *testing.T) {
	cfg, frame := coreFixture(t, true)
	defer cfg.Token.Clear()
	ctx := t.Context()
	q := testOutbox(t, cfg)
	calls := 0
	cfg.ReadCore = func(context.Context) (full.Frame, error) {
		calls++
		v := *frame
		v.Revision = ingest.LinuxFullRevision
		if calls > 1 {
			v.LinuxProfile = ingest.LinuxFullVersion
		}
		return v, nil
	}
	if e := newSampler().sample(ctx, q, &cfg); e != nil {
		t.Fatal(e)
	}
	if _, b, e := q.first(ctx, time.Now()); e != nil || b != nil || calls != 2 {
		t.Fatal("mixed frames survived")
	}
}
