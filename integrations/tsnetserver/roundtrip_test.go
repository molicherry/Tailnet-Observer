package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

type inMemoryDialer struct {
	current atomic.Pointer[memnet.Listener]
}

func (d *inMemoryDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.current.Load().Dial(ctx, network, addr)
}

func TestLiveRoundTripOffline(t *testing.T) {
	const writer, reader = "fake-writer", "fake-reader"
	_, s := fixture()
	ns := s.Namespace
	node, err := lite.ParseStatus([]byte(`{
		"BackendState":"Running","Self":{"ID":"sender","TailscaleIPs":["100.64.0.2"]},
		"Peer":{"key":{"ID":"peer","Active":true,"CurAddr":"192.0.2.1:1234"}}
	}`), ns.TailnetID)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"success", "state lost", "restart failed", "wrong reader", "wrong node"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			d := new(inMemoryDialer)
			policy := sdk.DialPolicyConfig{
				ServerBaseURL: ns.ServerURL, ExpectedServerNodeID: ns.ServerNodeID, TransportMode: ns.Channel,
				AllowTailnetHTTP: true, TailnetDialer: d,
				VerifyTailnetPeer: func(context.Context, netip.Addr, string) error { return nil },
			}
			start := func(path string) func() {
				db, err := storage.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				h, err := server.NewPrivateHandler(db, server.PrivateConfig{
					Namespace: ns, AgentID: s.AgentID, ReaderNodeID: ns.LocalNodeID,
					AgentDigest: sha256.Sum256([]byte(writer)), ReaderDigest: sha256.Sum256([]byte(reader)),
					WhoIs: func(context.Context, string) (string, error) { return ns.LocalNodeID, nil },
				})
				if err != nil {
					t.Fatal(err)
				}
				listener := memnet.Listen("100.64.0.1:8080")
				d.current.Store(listener)
				run, stop := context.WithCancel(ctx)
				done := make(chan error, 1)
				go func() { done <- serve(run, listener, h) }()
				return func() {
					stop()
					if err := errors.Join(<-done, db.Close()); err != nil {
						t.Error(err)
					}
				}
			}
			path := filepath.Join(t.TempDir(), "data.sqlite")
			closeCurrent := start(path)
			defer func() { closeCurrent() }()
			restarted := false
			restart := func(context.Context) error {
				restarted = true
				if scenario == "restart failed" {
					return errors.New("private-host.invalid")
				}
				closeCurrent()
				if scenario == "state lost" {
					path = filepath.Join(t.TempDir(), "new.sqlite")
				}
				closeCurrent = start(path)
				return nil
			}
			snapshot, credential := node, reader
			if scenario == "wrong node" {
				snapshot.Binding.NodeID = "unexpected"
			}
			if scenario == "wrong reader" {
				credential = "bad-reader"
			}
			err := checkSnapshot(ctx, policy, ns, s.AgentID, writer, credential, restart, snapshot)
			if scenario == "success" {
				if err != nil || !restarted {
					t.Fatalf("round trip failed: %v", err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "private-host.invalid") || strings.Contains(err.Error(), credential) {
				t.Fatal("expected a sanitized error")
			}
			if restarted != (scenario == "state lost" || scenario == "restart failed") {
				t.Fatal("unexpected phase reached")
			}
		})
	}
}
