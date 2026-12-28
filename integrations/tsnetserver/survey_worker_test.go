//go:build (linux && !android) || windows

package main

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/derp/derpserver"
	"tailscale.com/types/key"
)

func workerSurveyFixture() (liteCredential, relayprobe.Plan, [][32]byte, surveyAccess) {
	c := liteCredential{AgentID: "fc-" + strings.Repeat("a", 32), Namespace: protocol.NamespaceBinding{
		LocalNodeID: "self", TailnetID: "network", ServerNodeID: "server", InstanceID: "instance",
	}, LocalIP: netip.MustParseAddr("100.64.80.2"), ServerIP: netip.MustParseAddr("100.64.80.3")}
	p := relayprobe.Plan{Self: "self", Network: "network", Sites: []relayprobe.Candidate{
		{Node: "north", IPv4: netip.MustParseAddr("100.64.80.5")},
		{Node: "south", IPv4: netip.MustParseAddr("100.64.80.6")},
	}}
	w := [][32]byte{{1}, {2}}
	a := surveyAccess{permit: func(ctx context.Context) bool { return ctx.Err() == nil }, resolve: func(ctx context.Context, q *packetRequest) (echoPair, error) {
		for i, site := range p.Sites {
			if q.node == site.Node && q.ip == site.IPv4 {
				q.witness = [32]byte{byte(i + 1)}
				return echoPair{src: c.LocalIP, dst: q.ip}, ctx.Err()
			}
		}
		return echoPair{}, errIdentity
	}}
	return c, p, w, a
}

func TestSurveyWorkerUsesBothVerifiedChannelsAndSharedBudget(t *testing.T) {
	for _, entry := range []string{"windows", "linux"} {
		t.Run(entry, func(t *testing.T) {
			c, p, w, a := workerSurveyFixture()
			if entry == "linux" {
				w = nil
			}
			base := t.TempDir()
			ctx, cancel := context.WithCancel(t.Context())
			var group sync.WaitGroup
			var opens [2]atomic.Int32
			servers := [2]*derpserver.Server{}
			for i := range servers {
				servers[i] = derpserver.New(key.NewNode(), func(string, ...any) {})
			}
			t.Cleanup(func() {
				cancel()
				for _, s := range servers {
					if e := s.Close(); e != nil {
						t.Error(e)
					}
				}
				group.Wait()
			})
			a.open = func(call context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
				for i, site := range p.Sites {
					if call.Err() != nil || src != c.LocalIP || dst != netip.AddrPortFrom(site.IPv4, 33433) {
						continue
					}
					opens[i].Add(1)
					left, right := net.Pipe()
					group.Go(func() {
						servers[i].Accept(ctx, right, bufio.NewReadWriter(bufio.NewReader(right), bufio.NewWriter(right)), "127.0.0.1:11000")
					})
					return left, nil
				}
				t.Error("unapproved endpoint")
				return nil, errIdentity
			}
			r := runRelaySurvey(ctx, base, c, p, w, a)
			if !r.Valid(2) || r.Status != relaysurvey.Complete {
				t.Fatal(r)
			}
			if second := runRelaySurvey(ctx, base, c, p, w, a); second.Status != relaysurvey.Budget || !second.Valid(2) {
				t.Fatal("repeated traffic", second)
			}
			for i, site := range p.Sites {
				if r.Sites[i].Verified() != 3 || opens[i].Load() != 2 {
					t.Fatal("wrong number of sessions")
				}
				if _, e := lite.ReserveLocalSurvey(ctx, filepath.Join(base, "echo.sqlite"), c.Namespace, []string{site.Node}); !errors.Is(e, lite.ErrProbeBudget) {
					t.Fatal("no shared reservation", e)
				}
			}
		})
	}
}

func TestSurveyWorkerRefusesBeforeReservation(t *testing.T) {
	for _, kind := range []string{"packet", "receiver", "server address", "network", "wrong self", "retained token", "key", "no key", "offline", "veto", "ip"} {
		t.Run(kind, func(t *testing.T) {
			c, p, w, a := workerSurveyFixture()
			a.open = func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
				t.Error("unexpected connection")
				return nil, errIdentity
			}
			switch kind {
			case "packet":
				p.Check = true
				p.Sites = p.Sites[:1]
				w = w[:1]
			case "receiver":
				p.Sites[1].Node = c.Namespace.ServerNodeID
			case "server address":
				p.Sites[1].IPv4 = c.ServerIP
			case "network":
				p.Network = "changed"
			case "wrong self":
				p.Self = "reassigned"
			case "retained token":
				c.Token = "fixture"
			case "key":
				w[1][0]++
			case "no key":
				w[1] = [32]byte{}
			case "offline":
				a.resolve = func(context.Context, *packetRequest) (echoPair, error) { return echoPair{}, errIdentity }
			case "veto":
				a.permit = func(context.Context) bool { return false }
			case "ip":
				p.Sites[1].IPv4 = netip.MustParseAddr("100.100.100.100")
			}
			dir := t.TempDir()
			r := runRelaySurvey(t.Context(), dir, c, p, w, a)
			if r.Status != relaysurvey.Unavailable {
				t.Fatal(r)
			}
			if _, e := os.Stat(filepath.Join(dir, "echo.sqlite")); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("created ledger")
			}
		})
	}
}

func TestSurveyWorkerRevokedBeforeHandshake(t *testing.T) {
	c, p, w, a := workerSurveyFixture()
	p.Sites = p.Sites[:1]
	w = w[:1]
	resolve := a.resolve
	changed := false
	a.resolve = func(ctx context.Context, q *packetRequest) (echoPair, error) {
		pair, e := resolve(ctx, q)
		if changed {
			q.witness[0]++
		}
		return pair, e
	}
	var other net.Conn
	a.open = func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
		changed = true
		left, right := net.Pipe()
		other = right
		return left, nil
	}
	r := runRelaySurvey(t.Context(), t.TempDir(), c, p, w, a)
	if other == nil || !r.Valid(1) || r.Status != "partial" || r.Sites[0].Attempts != 0 || r.Sites[0].Outcome != relaysurvey.Unverified {
		t.Fatal(r)
	}
	if n, e := other.Read(make([]byte, 1)); e == nil || n != 0 {
		t.Fatal("sent after identity change")
	}
	if e := other.Close(); e != nil {
		t.Fatal(e)
	}
}
