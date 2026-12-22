//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
	"tailscale.com/client/local"
)

// Exercise the actual private HTTP protocol and DPAPI-backed profile through
// approval, loss of connectivity, sampling, acknowledgement and revocation.
// Only the installed daemon, its core counters and the network are synthetic.
func TestDesktopApprovalThroughFirstSnapshot(t *testing.T) {
	lab := newCollectorTestServer(t)
	ctx := lab.ctx
	input, ok := windowsfull.ParseMonitorTarget("http://100.64.0.1:8080/", "")
	if !ok {
		t.Fatal("dashboard address")
	}
	src := liveNode{id: "second", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.4")}
	f, _ := fixture()
	f.self.Self.ID = "second"
	f.self.TailscaleIPs = []netip.Addr{src.ip}
	f.peer.Node.StableID = "srv"
	f.peer.Node.Addresses = []netip.Prefix{netip.PrefixFrom(input.IP, 32)}
	client := &pinnedFake{fakeClient: f, want: "100.64.0.1:8080"}
	dst, err := desktopDestination(ctx, client, src, input)
	if err != nil || dst.ns.ServerNodeID != "srv" || !dst.full {
		t.Fatal("unverified destination", err)
	}
	store := desktopProfiles(filepath.Join(testutil.TempDir(t), "private"))
	if checkLiteDir(store.base, true) != nil {
		t.Fatal("profile store")
	}
	choice, err := store.choice(ctx, desktopKey(dst, src), false)
	if err != nil || checkLiteDir(choice.root, true) != nil {
		t.Fatal("profile slot", err)
	}
	c, err := newWriter(dst, src)
	if err != nil || credentialKey(c) != choice.key {
		t.Fatal("writer identity", err)
	}
	base, err := livePolicy(new(local.Client), c.Namespace, src.ip, input.IP)
	if err != nil {
		t.Fatal(err)
	}
	pin := base.TailnetDialer.(*pinnedDialer)
	pin.self.client = client
	pin.open = func(ctx context.Context, from netip.Addr, to netip.AddrPort) (net.Conn, error) {
		if from != src.ip || to.String() != client.want {
			return nil, errIdentity
		}
		return lab.base.TailnetDialer.DialContext(ctx, "tcp", to.String())
	}
	policy := withProof(base, c)
	if policy.VerifyTailnetPeer(ctx, c.ServerIP, c.Namespace.ServerNodeID) != nil || lab.auth.Load() != 0 || saveWriter(ctx, choice.root, c) != nil {
		t.Fatal("failed anonymous proof or private save")
	}
	queue := filepath.Join(choice.root, "pending.sqlite")
	var events []string
	var approved bool
	var starts, samples, acks int
	notify := func(message string) {
		events = append(events, message)
		if _, e := os.Lstat(queue); !errors.Is(e, os.ErrNotExist) || starts != 0 || samples != 0 {
			t.Fatal("collector started before approval")
		}
		switch message {
		case "pending":
			if lab.auth.Load() != 1 || len(events) != 1 {
				t.Fatal("unexpected enrollment")
			}
			current, e := store.current(ctx)
			if e != nil || current != choice {
				t.Fatal("pending profile not selected")
			}
			saved, e := monitorProfile(ctx, current.root)
			if e != nil || saved != c {
				t.Fatal("pending credential changed")
			}
			lab.offline.Store(true)
		case "approval-retry":
			if lab.auth.Load() != 1 || len(events) != 2 {
				t.Fatal("token sent despite unavailable proof")
			}
			if e := lab.cfg.Collectors.Decide(ctx, c.AgentID, "approve", time.Now()); e != nil {
				t.Fatal(e)
			}
			lab.offline.Store(false)
		case "active":
			if lab.auth.Load() != 2 || len(events) != 3 {
				t.Fatal("unconfirmed activation")
			}
			approved = true
		default:
			t.Fatal("unexpected enrollment state")
		}
	}
	request := desktopApproval(func(poll context.Context) (string, error) {
		return requestCollector(poll, policy, c)
	}, notify, time.Millisecond)
	stream := func(live context.Context) error {
		starts++
		if !approved || starts != 1 {
			t.Fatal("missing or duplicated start")
		}
		run, stop := context.WithCancel(live)
		defer stop()
		cfg := lite.ContinuousConfig{
			QueuePath: queue, Namespace: c.Namespace, AgentID: c.AgentID, Policy: policy, Token: protocol.NewSecretString(c.Token),
			Collect: func(context.Context) (protocol.NodeSnapshot, error) {
				samples++
				return lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"second","OS":"windows","TailscaleIPs":["100.64.0.4"]},"Peer":{"a":{"ID":"sender","Active":true,"CurAddr":"192.0.2.1:1234"}}}`), src.tailnet)
			},
			ReadCore: func(context.Context) (full.Frame, error) {
				paths := make(map[protocol.PathType]protocol.PathCounters)
				for _, p := range protocol.CorePaths() {
					paths[p] = protocol.PathCounters{}
				}
				return full.Frame{Revision: ingest.WindowsFullRevision, Self: src.id, Source: "mc-" + strings.Repeat("d", 32),
					Peers: map[string]protocol.CorePeer{"sender": {Generation: 1, Selected: protocol.PathTypeUnknown, Paths: paths}}}, nil
			},
			Notify: func(m string) {
				if m == "Full snapshot acknowledged" {
					acks++
					stop()
				}
			},
		}
		defer cfg.Token.Clear()
		return lite.RunContinuous(run, cfg)
	}
	err = enrollAndStream(ctx, c.AgentID, request, func(ctx context.Context) error { return store.remember(ctx, choice) }, stream, notify, time.Millisecond)
	if !errors.Is(err, context.Canceled) || ctx.Err() != nil || starts != 1 || samples != 1 || acks != 1 || strings.Join(events, ",") != "pending,approval-retry,active" {
		t.Fatalf("failed desktop handoff: events %v, starts %d, samples %d, acknowledgements %d, error %v", events, starts, samples, acks, err)
	}
	sel, err := readerSource(ctx, lab.base, lab.reader, c.AgentID)
	if err != nil || !sel.full || sel.ns != c.Namespace {
		t.Fatal("missing Full source", err)
	}
	var out strings.Builder
	if err := selectedLinks(ctx, lab.base, lab.reader, sel, true, &out); err != nil || !strings.Contains(out.String(), "second -> sender  business") || strings.Contains(out.String(), c.Token) {
		t.Fatal("reader did not receive the new source's observation", err)
	}
	if err := lab.cfg.Collectors.Decide(ctx, c.AgentID, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := requestCollector(ctx, policy, c); !errors.Is(err, errDenied) {
		t.Fatal("revoked enrollment resumed")
	}
	if _, err := readerSource(ctx, lab.base, lab.reader, c.AgentID); !errors.Is(err, errRoster) {
		t.Fatal("revoked source still visible")
	}
}

// Closing the UI must not create successive requests. The private receiver
// owns both the original expiry and the final decision, even across restarts.
func TestDesktopPendingRestartAndExplicitRenewal(t *testing.T) {
	lab := newCollectorTestServer(t)
	ctx := lab.ctx
	src := liveNode{id: "second", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.4")}
	dst, err := parseJoin([]string{"100.64.0.1", "srv", "tn"})
	if err != nil {
		t.Fatal(err)
	}
	dst.full = true
	store := desktopProfiles(filepath.Join(testutil.TempDir(t), "private"))
	if checkLiteDir(store.base, true) != nil {
		t.Fatal("desktop profile store")
	}
	key := desktopKey(dst, src)
	apply := func(renew bool) (desktopChoice, liteCredential) {
		t.Helper()
		choice, e := store.choice(ctx, key, renew)
		if e != nil || checkLiteDir(choice.root, true) != nil {
			t.Fatal("new profile directory", e)
		}
		if exists, e := writerDirectory(choice.root); e != nil || exists {
			t.Fatal("nonempty application directory")
		}
		c, e := newWriter(dst, src)
		if e != nil {
			t.Fatal(e)
		}
		p := withProof(lab.base, c)
		if p.VerifyTailnetPeer(ctx, c.ServerIP, c.Namespace.ServerNodeID) != nil || saveWriter(ctx, choice.root, c) != nil {
			t.Fatal("anonymous proof or protected writer")
		}
		sealed, e := os.ReadFile(filepath.Join(choice.root, "collector.profile"))
		if e != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte(c.Token)) {
			t.Fatal("missing or unprotected writer profile")
		}
		wait, cancel := context.WithCancel(ctx)
		defer cancel()
		var events []string
		e = enrollAndStream(wait, c.AgentID, func(poll context.Context) (string, error) { return requestCollector(poll, p, c) },
			func(save context.Context) error { return store.remember(save, choice) },
			func(context.Context) error { t.Fatal("sampling before approval"); return nil },
			func(state string) { events = append(events, state); cancel() }, time.Millisecond)
		if !errors.Is(e, context.Canceled) || strings.Join(events, ",") != "pending" {
			t.Fatal("closing pending enrollment did not stop", e)
		}
		return choice, c
	}
	pending := func(c liteCredential) time.Time {
		t.Helper()
		grants, e := lab.cfg.Collectors.List(ctx, time.Now(), false)
		if e != nil || len(grants) != 1 || grants[0].AgentID != c.AgentID || grants[0].NodeID != src.id ||
			grants[0].State != "pending" || grants[0].ExpiresAt == nil ||
			grants[0].ExpiresAt.Sub(grants[0].RequestedAt) != storage.CollectorRequestTTL {
			t.Fatal("unexpected active or duplicate request", e)
		}
		return *grants[0].ExpiresAt
	}
	first, original := apply(false)
	until := pending(original)
	after, err := store.current(ctx)
	if err != nil || after != first {
		t.Fatal("previous application not selected", err)
	}
	saved, err := monitorProfile(ctx, after.root)
	if err != nil || saved != original {
		t.Fatal("cannot resume protected profile", err)
	}
	p := withProof(lab.base, saved)
	for range 2 {
		if state, e := requestCollector(ctx, p, saved); e != nil || state != "pending" || !pending(saved).Equal(until) {
			t.Fatal("pending request duplicated or extended", e)
		}
	}
	if err := lab.cfg.Collectors.Decide(ctx, saved.AgentID, "deny", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := requestCollector(ctx, p, saved); !errors.Is(err, errDenied) {
		t.Fatal("denied request revived")
	}
	if _, err := os.Lstat(filepath.Join(first.root, "pending.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected request acquired a queue")
	}
	replacement, next := apply(true)
	if replacement.root == first.root || next.Token == saved.Token || next.AgentID == saved.AgentID || next.Namespace.InstanceID == saved.Namespace.InstanceID {
		t.Fatal("replacement shared an identity with the rejected enrollment")
	}
	pending(next)
	if old, e := monitorProfile(ctx, first.root); e != nil || old != saved {
		t.Fatal("old profile changed", e)
	}
	if current, e := store.current(ctx); e != nil || current != replacement {
		t.Fatal("new request did not become current", e)
	}
	if err := lab.cfg.Collectors.Decide(ctx, next.AgentID, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	if state, e := requestCollector(ctx, withProof(lab.base, next), next); e != nil || state != "active" {
		t.Fatal("replacement not active", e)
	}
	if _, err := requestCollector(ctx, p, saved); !errors.Is(err, errDenied) {
		t.Fatal("replacement authorized the original token")
	}
}
