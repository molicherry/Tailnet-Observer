package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestHostGrantExclusiveAcrossConnections(t *testing.T) {
	ctx, ns, now := t.Context(), collectorNS(), time.Now()
	db := filepath.Join(t.TempDir(), "access.sqlite")
	access := collectorDB(t, db)
	other := collectorDB(t, db)
	for _, mode := range []protocol.AgentMode{protocol.AgentModeLite, protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		if _, err := access.RequestMode(ctx, ns, ns.ServerNodeID, [32]byte{1}, now, mode); !errors.Is(err, ErrInvalid) {
			t.Fatal("remote self-registration")
		}
	}
	if err := access.EnableHost(ctx, ns, protocol.AgentModeEmbedded, now); !errors.Is(err, ErrInvalid) {
		t.Fatal("embedded self-registration")
	}
	const n = 10
	result := make(chan error, n)
	for i := range n {
		go func() {
			if i%2 == 0 {
				result <- other.EnableHost(ctx, ns, protocol.AgentModeFull, now)
			} else {
				result <- access.EnableHost(ctx, ns, protocol.AgentModeLite, now)
			}
		}()
	}
	var wins int
	for range n {
		if err := <-result; err == nil {
			wins++
		} else if !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
	}
	w, err := access.Host(ctx, ns)
	if wins != 1 || err != nil || w.Agent == "" || w.Namespace.LocalNodeID != ns.ServerNodeID {
		t.Fatal("expected a single active grant")
	}
	wrong := ns
	wrong.ServerURL = "http://100.64.0.9:8080"
	if _, err := other.Host(ctx, wrong); !errors.Is(err, ErrConflict) {
		t.Fatal("other target reused grant")
	}
	if err := other.WithHostWriter(ctx, w, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := access.Decide(ctx, w.Agent, "revoke", now); err != nil {
		t.Fatal(err)
	}
	if err := other.EnableHost(ctx, ns, protocol.AgentModeFull, now); err != nil {
		t.Fatal(err)
	}
	next, err := access.Host(ctx, ns)
	if err != nil || next.Agent == "" || next.Agent == w.Agent || next.Namespace.InstanceID == w.Namespace.InstanceID {
		t.Fatal("old grant resurrected")
	}
	if err := access.WithHostWriter(ctx, w, func() error { t.Fatal("stale commit"); return nil }); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal(err)
	}
}
