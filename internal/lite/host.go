package lite

import (
	"context"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// HostSampler is single-owner and passive. It shares snapshot validation and
// Full cursor handling with installed writers, without a dialer or an outbox.
type HostSampler struct {
	s            *sampler
	agent, scope string
}

func (h *HostSampler) Capture(ctx context.Context, agent string, ns protocol.NamespaceBinding,
	collect func(context.Context) (protocol.NodeSnapshot, error), core func(context.Context) (full.Frame, error)) (*protocol.TelemetryBatch, error) {
	if !ingest.ValidCollectorID(agent) || ingest.EmbeddedCollector(agent) || ns.LocalNodeID != ns.ServerNodeID ||
		ingest.Target(ns) == nil || collect == nil || ingest.FullCollector(agent) != (core != nil) {
		return nil, protocol.ErrInvalidTailnetBinding
	}
	if h.s == nil || h.agent != agent || h.scope != ns.Key() {
		h.s, h.agent, h.scope = newSampler(), agent, ns.Key()
		h.s.core.IncludePassive = ingest.FullCollector(agent)
		h.s.core.IncludeRelays = ingest.FullCollector(agent)
	}
	b, _, err := h.s.capture(ctx, &outbox{agent: agent, ns: ns}, &ContinuousConfig{Collect: collect, ReadCore: core})
	if err != nil {
		return nil, err
	}
	if b == nil || b.Node.OS != "linux" {
		return nil, protocol.ErrInvalidTailnetBinding
	}
	b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheEmpty
	b.SentAt = time.Now().UTC()
	if !ingest.ValidBatchForChannel(b, ns.Channel) || b.Validate() != nil {
		return nil, protocol.ErrInvalidTailnetBinding
	}
	return b, nil
}
