package derpservice

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func newTestLink(t *testing.T, name, addr string) link {
	t.Helper()
	pk, sk, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { clear(sk) })
	return link{self: Pin{Name: name, Address: netip.MustParseAddr(addr), Node: d.Hash(name), Public: hex.EncodeToString(pk)}, private: sk}
}

func TestPinnedExchange(t *testing.T) {
	for _, mode := range []string{"ok", "different-server", "different-runner", "node-mismatch", "wrong-key", "manager-denial"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			server, client := newTestLink(t, "hq", "100.64.0.11"), newTestLink(t, "west", "100.64.0.12")
			register, expect := client.self, server.self
			in := d.Poll{Report: d.Report{Node: "west", State: "stopped", Version: d.Version, Revision: d.Hash("test")}}
			switch mode {
			case "different-server":
				expect.Node = d.Hash("changed")
			case "different-runner":
				register.Node = d.Hash("changed")
			case "node-mismatch":
				in.Report.Node = "east"
			case "wrong-key":
				register.Public = newTestLink(t, "moved", "100.64.0.13").self.Public
			}
			seen := atomic.Int32{}
			done := make(chan error, 1)
			go func() {
				err := server.exchange(ctx, a, register, func(_ context.Context, p d.Poll) (d.Task, error) {
					seen.Add(1)
					if p.Report.Node != "west" || !p.Report.Valid() || mode == "manager-denial" {
						return d.Task{}, derpipc.ErrDenied
					}
					return d.Task{}, nil
				})
				a.Close()
				done <- err
			}()
			got, err := client.fetch(ctx, b, expect, in)
			b.Close()
			serverErr := <-done
			switch mode {
			case "ok":
				if err != nil || serverErr != nil || seen.Load() != 1 || got.Plan != nil {
					t.Fatalf("poll failed %v %v", err, serverErr)
				}
			case "manager-denial":
				if err == nil || !errors.Is(serverErr, derpipc.ErrDenied) || seen.Load() != 1 {
					t.Fatal("approval failure not propagated")
				}
			default:
				if err == nil || serverErr == nil || seen.Load() != 0 {
					t.Fatal("forwarded unverified identity")
				}
			}
		})
	}
}

func TestBridgedTaskBoundToCurrentPoll(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	server, client := newTestLink(t, "hq", "100.64.0.11"), newTestLink(t, "west", "100.64.0.12")
	if pin, e := ParsePin(client.self.String()); e != nil || pin != client.self || !pin.matches(client.self.Address, "west") || pin.matches(server.self.Address, "west") || pin.matches(client.self.Address, "east") {
		t.Fatal("invalid pin matching")
	}
	for _, bad := range []string{"", "west@100.64.0.12", client.self.String() + "@extra", (Pin{"east", netip.MustParseAddr("192.0.2.1"), client.self.Node, client.self.Public}).String()} {
		if _, e := ParsePin(bad); e == nil {
			t.Fatal("bad pin")
		}
	}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	finish := make(chan error, 1)
	go func() {
		defer c2.Close()
		n, e := salt()
		if e != nil {
			finish <- e
			return
		}
		if e := derpipc.Write(c2, hello{n}); e != nil {
			finish <- e
			return
		}
		raw, e := derpipc.Read(c2)
		var req request
		if e != nil || derpipc.Decode(raw, &req) != nil {
			finish <- derpipc.ErrDenied
			return
		}
		req.Poll.Report.Node = "other"
		task := d.Task{}
		proof := ed25519.Sign(server.private, transcript("task", server.self, client.self, n, req.Salt, d.Hash([]any{req.Poll, task})))
		finish <- derpipc.Write(c2, reply{task, proof})
	}()
	_, err := client.fetch(ctx, c1, server.self, d.Poll{Report: d.Report{Node: "west"}})
	if e := <-finish; e != nil || !errors.Is(err, errNotMember) {
		t.Fatalf("accepted unrelated response %v %v", e, err)
	}
}
