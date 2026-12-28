//go:build (linux && !android) || windows

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"tailscale.com/client/local"
)

type surveyAccess struct {
	permit  relayprobe.Permit
	resolve func(context.Context, *packetRequest) (echoPair, error)
	open    func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error)
}

func installedSurvey(lc *local.Client, c liteCredential, permit, selected relayprobe.Permit) surveyAccess {
	return surveyAccess{permit: permit, open: openPrivateTCP, resolve: func(call context.Context, q *packetRequest) (echoPair, error) {
		if !permit(call) || !selected(call) {
			return echoPair{}, errIdentity
		}
		// Both local entry points require a stable network ID. An old
		// daemon omitting it cannot be authorized by an agent's saved ID.
		return verifyEchoTarget(call, lc, c, "", q.node, q.matches)
	}}
}

// LocalAPI and the installed profile, not a saved address or a relay
// name, bind the current pair. Windows additionally has a key witness
// from the native prompt. Linux captures it during this preflight.
func runRelaySurvey(ctx context.Context, base string, c liteCredential, p relayprobe.Plan, witnesses [][32]byte, access surveyAccess) relaysurvey.Report {
	denied := relaysurvey.Refused(relaysurvey.Unavailable)
	if !p.Valid() || base == "" || !ingest.FullCollector(c.AgentID) || c.Token != "" || p.Self != c.Namespace.LocalNodeID || p.Network != c.Namespace.TailnetID ||
		access.permit == nil || access.resolve == nil || access.open == nil || witnesses != nil && len(witnesses) != len(p.Sites) {
		return denied
	}
	type identity struct {
		request packetRequest
		pair    echoPair
	}
	pinned := make(map[relayprobe.Candidate]identity, len(p.Sites))
	peers := make([]string, len(p.Sites))
	preflight, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	for i, site := range p.Sites {
		q := packetRequest{node: site.Node, ip: site.IPv4}
		if witnesses != nil {
			q.witness = witnesses[i]
			if q.witness == [32]byte{} {
				return denied
			}
		}
		if !q.allowed(c.Namespace) || site.IPv4 == c.ServerIP || !access.permit(preflight) {
			return denied
		}
		pair, err := access.resolve(preflight, &q)
		if err != nil || pair.dst != site.IPv4 || !relayprobe.CandidateIP(pair.src) || pair.src == pair.dst || q.witness == [32]byte{} ||
			witnesses != nil && q.witness != witnesses[i] || preflight.Err() != nil || !access.permit(preflight) {
			return denied
		}
		pinned[site] = identity{q, pair}
		peers[i] = site.Node
	}
	stop()
	verify := func(call context.Context, site relayprobe.Candidate) bool {
		id, ok := pinned[site]
		if !ok || call.Err() != nil || !access.permit(call) {
			return false
		}
		q := id.request
		pair, err := access.resolve(call, &q)
		return err == nil && q == id.request && pair == id.pair && call.Err() == nil && access.permit(call)
	}
	dial := func(call context.Context, site relayprobe.Candidate) (net.Conn, error) {
		id, ok := pinned[site]
		if !ok || call.Err() != nil || !access.permit(call) {
			return nil, errIdentity
		}
		conn, err := access.open(call, id.pair.src, netip.AddrPortFrom(id.pair.dst, relayprobe.Port))
		if err != nil {
			return nil, err
		}
		if !verify(call, site) {
			return nil, errors.Join(errIdentity, conn.Close())
		}
		return conn, nil
	}
	if ctx.Err() != nil || !access.permit(ctx) {
		return relaysurvey.Refused(relaysurvey.Canceled)
	}
	expiry, e := lite.ReserveLocalSurvey(ctx, filepath.Join(base, "echo.sqlite"), c.Namespace, peers)
	if errors.Is(e, lite.ErrProbeBudget) {
		return relaysurvey.Refused(relaysurvey.Budget)
	}
	if e != nil {
		return denied
	}
	return relayprobe.Run(ctx, p, expiry, access.permit, verify, dial)
}
