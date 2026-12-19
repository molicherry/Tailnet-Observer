//go:build integration && linux && with_gvisor && !no_tailscale

package outbound

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

// The test-only external package supplies the real config parser and executor.
// No extra tsnet instance, explicit start, login, or warmup request is used.
func ExerciseProfileLab(t *testing.T, prepare func(map[string]any, bool) (C.Proxy, func(), error), shutdown func()) {
	t.Helper()
	ctx, ctl, plan := isolatedInboundLab(t)
	if !plan.profile {
		t.Fatal("expected profile workload")
	}
	defer shutdown()
	openService := func() *net.TCPListener {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal("profile service unavailable")
		}
		t.Cleanup(func() {
			if err := l.Close(); err != nil {
				t.Error("profile service cleanup")
			}
		})
		return l
	}
	service := openService()
	var previous C.Proxy
	var original *Tailscale
	var priorRules *tailscaleInboundRuntime
	var priorObserver *tailscaleObserverRuntime
	var id string
	var held []*net.TCPConn
	keep := plan.mode == "profile-held"
	limit := 1
	if keep {
		limit = 2 // keep the original pair open during the two fresh dials
	}
	for round := 0; round < plan.rounds; round++ {
		stepLab(t, "construct")
		retarget := plan.mode == "profile-target" && round == 1
		if retarget {
			// The original endpoint is still bound, so the OS cannot recycle
			// its port. Only the new service may receive the next request.
			service = openService()
		}
		rule := func(port string) map[string]any {
			return map[string]any{"listen": port, "target": service.Addr().String(), "max-connections": limit, "idle-timeout": 8}
		}
		mapping := map[string]any{
			"type": "tailscale", "name": "isolated", "hostname": "inbound", "state-dir": "fixture",
			"control-url": ctl, "inbounds": []any{rule(":18081"), rule(":18082")},
		}
		enabled := plan.enabled(round)
		if enabled {
			mapping["observer"] = map[string]any{"enabled": true, "mode": "passive", "server": "https://observer.invalid"}
		} else if plan.mode == "profile-repeat" || plan.mode == "profile-switch" && round != 3 {
			mapping["observer"] = map[string]any{"enabled": false}
		}
		if round == 1 && plan.mode == "profile" {
			if _, _, err := prepare(mapping, true); err == nil || !original.readyForHandoff() {
				t.Fatal("invalid candidate affected live service")
			}
		}
		proxy, commit, err := prepare(mapping, false)
		slot, direct := profileSlot(proxy)
		if err != nil || commit == nil || !direct || slot.active.Load() != nil ||
			slot.option.ControlURL != ctl || slot.option.Hostname != "inbound" || len(slot.option.Inbounds) != 2 {
			t.Fatal("profile not staged")
		}
		if previous != nil {
			old, ok := profileSlot(previous)
			if !ok || old.active.Load() != original || original.ctx.Err() != nil {
				t.Fatal("old profile unavailable before commit")
			}
		}
		stepLab(t, "start")
		commit()
		live := slot.active.Load()
		if live == nil || live.inbounds == nil || live.option.Observer != nil || live.option.Inbounds != nil {
			t.Fatal("missing transport or retained profile")
		}
		if original == nil {
			original = live
		} else {
			old, ok := profileSlot(previous)
			if !ok || old.active.Load() != nil || live != original || live.ctx.Err() != nil {
				t.Fatal("transport handoff failed")
			}
			if err := previous.Close(); err != nil || live.ctx.Err() != nil {
				t.Fatal("retired adapter closed its successor")
			}
			if _, err := previous.DialContext(ctx, nil); !errors.Is(err, errInactiveTailscale) {
				t.Fatal("retired profile can still dial")
			}
			if retarget {
				if priorRules == live.inbounds {
					t.Fatal("stale rules")
				}
				assertProfileReleased(t, priorRules)
				for _, c := range held {
					verifyHeldBackend(t, c)
				}
				held = nil
				stepLab(t, "rules-closed")
			} else if priorRules != live.inbounds {
				t.Fatal("unchanged listeners replaced")
			}
			if plan.mode == "profile-switch" || plan.mode == "profile-repeat" {
				if live.observer == priorObserver || priorObserver.isStarted() {
					t.Fatal("stale observer")
				}
			} else if live.observer != priorObserver {
				t.Fatal("unchanged observer replaced")
			}
			stepLab(t, "handoff")
		}
		previous, priorObserver, priorRules = proxy, live.observer, live.inbounds
		stepLab(t, "identity")
		if err := live.waitBackendInitialized(ctx); err != nil {
			t.Fatal("profile startup")
		}
		id = readyProfileIdentity(t, ctx, live, id)
		if live.observer.isStarted() != enabled || live.observer.isEnabled() != enabled ||
			live.observer.isDeduplicated() || (live.hooks.Load() == live.rawHooks) == enabled {
			t.Fatal("unexpected observer state")
		}
		if err := service.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			t.Fatal("profile service deadline")
		}
		stepLab(t, "ready")
		for i := 0; i < 2; i++ {
			c, err := service.AcceptTCP()
			if err != nil {
				t.Fatal("missing profile forward")
			}
			if plan.holding(round) || keep && round == 0 {
				held = append(held, c)
				echoLabService(t, c, round, i)
			} else {
				checkLabService(t, c, round, i)
			}
		}
		if keep && round == 1 {
			for i, c := range held {
				checkLabService(t, c, 2, i)
			}
			held = nil
		}
		stepLab(t, "drain")
		awaitLabReceipt(t, ctx, round)
		accepted := uint64(round + 1)
		if retarget {
			accepted = 1
		}
		transfers := accepted
		if keep && round == 1 {
			transfers++
		}
		assertProfileCounts(t, ctx, live.inbounds, accepted, transfers, int64(len(held)/2), limit)
	}
	stepLab(t, "close")
	if plan.mode == "profile-switch" || plan.mode == "profile-target" {
		p, remove, err := prepare(nil, false)
		if err != nil || p != nil {
			t.Fatal("profile removal")
		}
		remove()
	} else {
		shutdown()
	}
	last, _ := profileSlot(previous)
	if last.active.Load() != nil || original.ctx.Err() == nil || priorObserver.isStarted() ||
		globalObserverIdentities.count(priorObserver.IdentityKey()) != 0 {
		t.Fatal("active owner after shutdown")
	}
	assertProfileReleased(t, priorRules)
	if t.Failed() {
		t.Fatal("profile cleanup failed")
	}
	stepLab(t, "released")
	stepLab(t, "complete")
}

func readyProfileIdentity(t *testing.T, ctx context.Context, live *Tailscale, prior string) string {
	t.Helper()
	client, err := live.server.LocalClient()
	if err != nil {
		t.Fatal("profile local client")
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err := client.Status(ctx)
		if err == nil && st != nil && st.BackendState == "Running" && st.Self != nil && st.Self.ID != "" &&
			len(st.Peer) == 1 && live.readyForHandoff() {
			id := string(st.Self.ID)
			if prior != "" && prior != id {
				t.Fatal("profile identity changed")
			}
			return id
		}
		select {
		case <-ctx.Done():
			t.Fatal("profile not ready")
		case <-tick.C:
		}
	}
}

func assertProfileCounts(t *testing.T, ctx context.Context, rules *tailscaleInboundRuntime, accepted, transfers uint64, active int64, limit int) {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		stats := rules.Stats()
		if len(stats) != 2 {
			t.Fatal("unexpected rule count")
		}
		if stats[0].ActiveConns == active && stats[1].ActiveConns == active {
			for _, s := range stats {
				if s.MaxConns != limit || s.AcceptedConns != accepted || s.RejectedConns != 0 || s.DialErrors != 0 ||
					s.BytesIn != transfers*4096 || s.BytesOut != transfers*4096 {
					t.Fatal("profile counter mismatch")
				}
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("profile did not drain")
		case <-tick.C:
		}
	}
}

func assertProfileReleased(t *testing.T, r *tailscaleInboundRuntime) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed || len(r.activeConns) != 0 || len(r.listeners) != 0 {
		t.Fatal("listener or connection retained")
	}
	for _, rule := range r.rules {
		if rule.activeConns.Load() != 0 || len(rule.sem) != 0 {
			t.Fatal("active rule retained")
		}
	}
}
