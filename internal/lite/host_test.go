package lite

import (
	"context"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestHostCaptureUsesSameCoreAndIsolatesGrants(t *testing.T) {
	ctx := t.Context()
	cfg, f := coreFixture(t, true)
	defer cfg.Token.Clear()
	ns := cfg.Namespace
	ns.ServerNodeID = ns.LocalNodeID
	var h HostSampler
	if b, e := h.Capture(ctx, cfg.AgentID, ns, cfg.Collect, nil); e == nil || b != nil {
		t.Fatal("silent Full downgrade")
	}
	b, err := h.Capture(ctx, cfg.AgentID, ns, cfg.Collect, cfg.ReadCore)
	if err != nil || b.Node.AgentMode != protocol.AgentModeFull || b.Node.Core == nil || b.SentAt.IsZero() {
		t.Fatal("no Full frame", err)
	}
	again, err := h.Capture(ctx, cfg.AgentID, ns, cfg.Collect, cfg.ReadCore)
	if err != nil || again.IdempotencyKey.SessionID != b.IdempotencyKey.SessionID || again.IdempotencyKey.Sequence <= b.IdempotencyKey.Sequence {
		t.Fatal("cursor reset")
	}
	i := 0
	if b, e := h.Capture(ctx, cfg.AgentID, ns, cfg.Collect, func(context.Context) (full.Frame, error) {
		i++
		v := *f
		if i > 1 {
			v.Source = "mc-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}
		return v, nil
	}); e == nil || b != nil {
		t.Fatal("mixed daemon incarnations")
	}
	agent, other := ingest.CollectorIdentity(ns, ns.ServerNodeID, [32]byte{1})
	l, err := h.Capture(ctx, agent, other, cfg.Collect, nil)
	if err != nil || l.Node.AgentMode != protocol.AgentModeLite || l.Node.Core != nil || l.IdempotencyKey.SessionID == b.IdempotencyKey.SessionID {
		t.Fatal("stale Full data", err)
	}
	if _, err := h.Capture(ctx, agent, other, cfg.Collect, cfg.ReadCore); err == nil {
		t.Fatal("unexpected core access")
	}
	if _, err := h.Capture(ctx, agent, cfg.Namespace, cfg.Collect, nil); err == nil {
		t.Fatal("wrong node")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.Capture(cancelled, agent, other, cfg.Collect, nil); err == nil {
		t.Fatal("ignored cancel")
	}
}
