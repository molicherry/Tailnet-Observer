package main

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/sessionecho"
	"strings"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
	"testing"
)

func TestEchoSessionRevocation(t *testing.T) {
	c := testWriter(t)
	c.AgentID = "fc-" + strings.Repeat("b", 32)
	boot := strings.Repeat("a", 36)
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{{}: {ID: "peer"}}}
	record := sessionecho.Bind(boot, c.Namespace, c.AgentID, "peer")
	if resolveSession(st, c, boot, record) != "peer" || resolveSession(nil, c, boot, record) != "" ||
		resolveSession(st, c, "", record) != "" || resolveSession(st, c, boot, "") != "" {
		t.Fatal("wrong local target")
	}
	c.Namespace.ServerNodeID = "other"
	if resolveSession(st, c, boot, record) != "" {
		t.Fatal("writer binding lost")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	saved := record
	var readErr error
	tg := echoTarget{peer: "peer", permit: sessionPermit(record, func(ctx context.Context) (string, error) { return saved, readErr })}
	if !tg.allowed(ctx) {
		t.Fatal("expected allowed")
	}
	for _, saved = range []string{"", record + "x", strings.Repeat("a", 128)} {
		if tg.allowed(ctx) {
			t.Fatal("probe after revoke")
		}
	}
	saved = record
	readErr = errors.New("unavailable")
	if tg.allowed(ctx) {
		t.Fatal("read failure allowed")
	}
	readErr = nil
	cancel()
	if tg.allowed(ctx) {
		t.Fatal("canceled selection")
	}
}

func TestLinuxEchoChecksAndLocalSocket(t *testing.T) {
	lc := installedCollector(true)
	if lc.Socket != "/run/tailscale/tailscaled.sock" || !lc.UseSocketOnly || installedCollector(false).Socket != "" {
		t.Fatal("socket scope")
	}
	for _, args := range [][]string{nil, {"full-check", "/elsewhere", "--session-echo", "peer"}, {"full-run", "/var/lib/observer-agent-full", "--session-echo", "peer"}, {"full-check", "/var/lib/observer-agent-full", "--session-echo"}, {"full-run", "/var/lib/observer-agent-full", "invalid"}} {
		if systemEcho(t.Context(), args) == nil {
			t.Fatal("unsafe service usage")
		}
	}
}
