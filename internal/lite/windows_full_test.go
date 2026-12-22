package lite

import (
	"context"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestFullWindowsSampling(t *testing.T) {
	cfg, _ := coreFixture(t, true)
	defer cfg.Token.Clear()
	collect := cfg.Collect
	cfg.Collect = func(ctx context.Context) (protocol.NodeSnapshot, error) {
		n, err := collect(ctx)
		n.OS = "windows"
		return n, err
	}
	q := testOutbox(t, cfg)
	s := newSampler()
	if err := s.sample(t.Context(), q, &cfg); err != nil {
		t.Fatal(err)
	}
	_, b, err := q.first(t.Context(), time.Now())
	if err != nil || b == nil || !ingest.ValidBatch(b) || b.Node.Core == nil || b.Node.AgentMode != protocol.AgentModeFull || b.Node.OS != "windows" || b.Node.AgentVersion != ingest.WindowsFullVersion {
		t.Fatal("Windows sampling or queue profile", err)
	}
}
