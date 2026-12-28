//go:build windows || linux

package main

import (
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

const echoWait = 1800 * time.Millisecond

var errInnerSize = errors.New("IPv4 packet too big")

func sendPinnedEcho(ctx context.Context, p echoPair) (time.Duration, error) {
	return sendSizeEcho(ctx, p, linkcheck.Small, false)
}

func allowedSize(size int, df bool) bool {
	return size == linkcheck.Small || size == linkcheck.Large && df
}

type echoPair struct{ src, dst netip.Addr }

// Focus is a locally chosen stable ID. The server cannot supply an address,
// packet, command, interval, or list of targets through a receipt.
func echoAddresses(st *ipnstate.Status, c liteCredential, proof, focus string, now time.Time) (echoPair, error) {
	if !ingest.ValidID(focus) || focus == c.Namespace.LocalNodeID || focus == c.Namespace.ServerNodeID {
		return echoPair{}, errIdentity
	}
	n, err := boundIdentity(st, c.LocalIP.Is6(), proof)
	if err != nil || !c.matches(n) {
		return echoPair{}, errIdentity
	}
	var pair echoPair
	for _, ip := range st.TailscaleIPs {
		if ip.Is4() && validFieldIP(ip) {
			if pair.src.IsValid() {
				return echoPair{}, errIdentity
			}
			pair.src = ip
		}
	}
	for _, p := range st.Peer {
		if p == nil || string(p.ID) != focus {
			continue
		}
		if !p.Online || !p.InNetworkMap || p.Expired || p.KeyExpiry != nil && !now.Before(*p.KeyExpiry) || pair.dst.IsValid() {
			return echoPair{}, errIdentity
		}
		for _, ip := range p.TailscaleIPs {
			if ip.Is4() && validFieldIP(ip) {
				if pair.dst.IsValid() {
					return echoPair{}, errIdentity
				}
				pair.dst = ip
			}
		}
	}
	if !pair.src.IsValid() || !pair.dst.IsValid() || pair.src == pair.dst || pair.dst == c.ServerIP {
		return echoPair{}, errIdentity
	}
	return pair, nil
}

func verifyEchoPair(ctx context.Context, lc *local.Client, c liteCredential, proof, focus string) (echoPair, error) {
	return verifyEchoTarget(ctx, lc, c, proof, focus, nil)
}

func verifyEchoTarget(ctx context.Context, lc *local.Client, c liteCredential, proof, focus string, accept func(*ipnstate.Status) bool) (echoPair, error) {
	n, err := boundInstalledNode(ctx, lc, c.LocalIP.Is6(), proof)
	if err != nil || !c.matches(n) {
		return echoPair{}, errIdentity
	}
	st, err := lc.Status(ctx)
	if err != nil || accept != nil && !accept(st) {
		return echoPair{}, errIdentity
	}
	pair, err := echoAddresses(st, c, proof, focus, time.Now())
	if err != nil {
		return echoPair{}, err
	}
	v := verifier{client: lc, serverIP: pair.src, ns: protocol.NamespaceBinding{TailnetID: n.tailnet, ServerNodeID: n.id, Channel: protocol.TransportModeSchemeATailnetHTTP}}
	id, err := v.whoIsFor(ctx, netip.AddrPortFrom(pair.dst, 1).String(), proof != "")
	if err != nil || id != focus || ctx.Err() != nil {
		return echoPair{}, errIdentity
	}
	return pair, nil
}

type echoTarget struct {
	peer    string
	second  string
	permit  func(context.Context) bool
	samples chan<- lite.EchoSample
}

func (t echoTarget) valid(c liteCredential, match bool, fallback string, desktop bool) bool {
	if t.peer == "" {
		return t.second == "" && t.samples == nil && t.permit == nil
	}
	if !ingest.FullCollector(c.AgentID) || match || fallback != "" {
		return false
	}
	if t.second != "" && (!desktop || t.samples == nil || t.permit != nil) {
		return false
	}
	return lite.ValidDiagnosticTargets(c.Namespace.LocalNodeID, c.Namespace.ServerNodeID, t.targets(), time.Minute)
}

func (t echoTarget) targets() []string {
	if t.second == "" {
		return []string{t.peer}
	}
	return []string{t.peer, t.second}
}

func (t echoTarget) allowed(ctx context.Context) bool {
	return ctx.Err() == nil && t.peer != "" && (t.permit == nil || t.permit(ctx))
}

func echoDiagnostics(root string, lc *local.Client, c liteCredential, proof string, target echoTarget) *lite.EmbeddedDiagnostics {
	// No credentials are needed by the echo worker.
	c.Token = ""
	return &lite.EmbeddedDiagnostics{FullEcho: true, PairedEcho: target.second != "", EchoSamples: target.samples, Focus: target.targets(), Ledger: filepath.Join(root, "echo.sqlite"), DERPAfter: time.Minute,
		Ping: func(ctx context.Context, focus string) (protocol.PathType, time.Duration, error) {
			const path = protocol.PathTypeUnknown
			if focus == "" || (focus != target.peer && focus != target.second) || !target.allowed(ctx) {
				return path, 0, errIdentity
			}
			pair, err := verifyEchoPair(ctx, lc, c, proof, focus)
			deadline, ok := ctx.Deadline()
			if err != nil || !ok || time.Until(deadline) < echoWait+300*time.Millisecond || !target.allowed(ctx) {
				return path, 0, errIdentity
			}
			d, err := sendPinnedEcho(ctx, pair)
			if err != nil && !errors.Is(err, lite.ErrEchoTimeout) {
				return path, 0, err
			}
			// Discard a late, unmatched or no longer authorized response. Even a
			// kernel timeout requires positive route and identity checks afterwards.
			after, checkErr := verifyEchoPair(ctx, lc, c, proof, focus)
			if checkErr != nil || after != pair || !target.allowed(ctx) {
				return path, 0, errIdentity
			}
			return path, d, err
		}}
}
