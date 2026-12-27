package derpservice

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestSingleNodeLinkStartup(t *testing.T) {
	for _, tc := range []string{"ready", "delayed", "manual", "timeout", "cancel", "same device", "same address", "wrong site", "no scope"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				hub := newTestLink(t, "manager", "100.64.0.11").self
				me := linkIdentity{"west", netip.MustParseAddr("100.64.0.12"), d.Hash("west"), d.Hash("test")}
				switch tc {
				case "same device":
					me.Node = hub.Node
				case "same address":
					me.Address = hub.Address
				case "wrong site":
					me.Name = "bad"
				case "no scope":
					me.Scope = ""
				}
				calls := 0
				done := make(chan error, 1)
				l := localLink{name: "west", hub: hub, dial: func(c context.Context) (net.Conn, error) {
					calls++
					if tc == "cancel" {
						cancel()
					}
					if tc == "delayed" && calls < 3 || tc == "timeout" || tc == "cancel" || tc == "manual" {
						return nil, derpipc.ErrDenied
					}
					client, server := net.Pipe()
					go func() {
						defer server.Close()
						var hello localRequest
						if readFrame(server, &hello) != nil || hello.Poll || hello.Manager != d.Hash(hub.String()) || hello.Name != "west" {
							done <- errNotMember
							return
						}
						done <- derpipc.Write(server, me)
					}()
					return client, nil
				}}
				start := time.Now()
				got, e := l.identify(ctx, tc != "manual")
				if tc == "manual" || tc == "timeout" || tc == "cancel" {
					if e == nil || got.valid() {
						t.Fatal("accepted missing socket")
					}
					if tc == "timeout" {
						if !errors.Is(e, context.DeadlineExceeded) || time.Since(start) != 50*time.Second || calls > 51 {
							t.Fatal("startup was not bounded")
						}
					} else if calls != 1 || time.Since(start) > 0 {
						t.Fatal("retry after cancellation or manual error")
					}
					return
				}
				want := 1
				if tc == "delayed" {
					want = 3
				}
				if calls != want || <-done != nil {
					t.Fatal("unexpected reconnect or invalid discovery")
				}
				if tc == "ready" || tc == "delayed" {
					if e != nil || got != me {
						t.Fatal("startup lost identity")
					}
				} else if e == nil || got.valid() {
					t.Fatal("accepted invalid identity")
				}
			})
		})
	}
}

func TestSingleNodeReportBinding(t *testing.T) {
	me := linkIdentity{"west", netip.MustParseAddr("100.64.0.12"), d.Hash("node"), d.Hash("scope")}
	r := d.Poll{Report: d.Report{Node: me.Name, Version: d.Version, Revision: d.Hash("revision"), State: "stopped", Endpoint: netip.AddrPortFrom(me.Address, DefaultPort).String()}}
	if !me.allows(r) {
		t.Fatal("valid status rejected")
	}
	r.Last = &d.Result{ID: strings.Repeat("a", 32), Digest: d.Hash("binding")}
	for _, phase := range []string{"awaiting_commit", "failed", "rolled_back", "completed"} {
		r.Last.Phase = phase
		if !me.allows(r) {
			t.Fatal("valid result rejected")
		}
	}
	for _, change := range []func(*d.Poll){
		func(p *d.Poll) { p.Report.Node = "east" },
		func(p *d.Poll) { p.Report.Endpoint = "100.64.0.11:33433" },
		func(p *d.Poll) { p.Report.Endpoint = "100.64.0.12:33434" },
		func(p *d.Poll) { p.Last.ID = "id" },
		func(p *d.Poll) { p.Last.Digest = "digest" },
		func(p *d.Poll) { p.Last.Phase = "approved" },
	} {
		copy := r
		last := *r.Last
		copy.Last = &last
		change(&copy)
		l := localLink{dial: func(context.Context) (net.Conn, error) {
			t.Fatal("opened a socket for invalid report")
			return nil, errNotMember
		}}
		if _, err := l.pull(me, link{})(t.Context(), copy); err == nil {
			t.Fatal("invalid report accepted")
		}
	}
}
