package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

var errPinnedRoute = errors.New("cannot confirm the local Tailscale interface and route")

func isConnectTimeout(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial" && op.Timeout()
}

type pinnedDialer struct {
	requireServerProof bool
	self               verifier
	target             netip.AddrPort
	wantID             string
	open               func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error)
}

func livePolicy(lc *local.Client, ns protocol.NamespaceBinding, src, dst netip.Addr) (sdk.DialPolicyConfig, error) {
	target, err := fieldTarget(ns, dst)
	if err != nil || lc == nil || !validFieldIP(src) || src.BitLen() != dst.BitLen() ||
		src == dst || ns.LocalNodeID == ns.ServerNodeID {
		return sdk.DialPolicyConfig{}, sdk.ErrInvalidDialPolicy
	}
	// The installed daemon represents the Lite sender. The verifier's
	// self identity is the sender here, never the destination server.
	self := protocol.NamespaceBinding{
		ServerNodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, Channel: ns.Channel,
	}
	d := &pinnedDialer{
		self:   verifier{client: lc, ns: self, serverIP: src},
		target: target, wantID: ns.ServerNodeID, open: openPinned,
	}
	return sdk.DialPolicyConfig{
		TransportMode:        ns.Channel,
		ServerBaseURL:        ns.ServerURL,
		ExpectedServerNodeID: ns.ServerNodeID,
		ServerTailnetIP:      dst.String(),
		AllowTailnetHTTP:     ns.Channel == protocol.TransportModeSchemeATailnetHTTP,
		Timeout:              20 * time.Second,
		TailnetDialer:        d,
		VerifyTailnetPeer:    d.verify,
	}, nil
}

func (d *pinnedDialer) verify(ctx context.Context, ip netip.Addr, want string) error {
	if ip != d.target.Addr() || want != d.wantID {
		return sdk.ErrPeerVerificationFailed
	}
	id, err := d.self.whoIsFor(ctx, d.target.String(), d.requireServerProof)
	if err != nil || id != want {
		return sdk.ErrPeerVerificationFailed
	}
	return nil
}

func (d *pinnedDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if (network != "tcp" && network != fieldNetwork(d.target.Addr())) || addr != d.target.String() {
		return nil, sdk.ErrUntrustedTransport
	}
	if err := d.verify(ctx, d.target.Addr(), d.wantID); err != nil {
		return nil, err
	}
	conn, err := d.open(ctx, d.self.serverIP, d.target)
	if err != nil {
		return nil, err
	}
	// No bytes are handed to HTTP until the connection and both nodes
	// have been rechecked after the TCP handshake.
	if err := d.verify(ctx, d.target.Addr(), d.wantID); err != nil {
		if conn.Close() != nil {
			return nil, errors.Join(err, errors.New("failed to close rejected connection"))
		}
		return nil, err
	}
	return conn, nil
}
