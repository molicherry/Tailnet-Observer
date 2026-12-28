//go:build (linux && !android) || windows

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
)

func watchLocalGrant(parent context.Context, permit func(context.Context) bool) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(75 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !permit(ctx) {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

type packetRequest struct {
	witness [32]byte
	node    string
	ip      netip.Addr
	dns     bool
}

func (q packetRequest) allowed(ns protocol.NamespaceBinding) bool {
	return ingest.ValidID(q.node) && q.node != ns.LocalNodeID && q.node != ns.ServerNodeID && q.ip.Is4() && validFieldIP(q.ip) && tsaddr.IsTailscaleIPv4(q.ip) && q.ip != tsaddr.TailscaleServiceIP()
}

// Bind a public-key change as well as a reassigned IP. The caller uses
// this verifier sequentially. On Linux the first worker check captures
// the key. The Windows parent also pins it before native confirmation.
func (q *packetRequest) matches(st *ipnstate.Status) bool {
	if st == nil || !st.HaveNodeKey || !st.TUN || st.Self == nil || st.Self.ID == "" || string(st.Self.ID) == q.node || slices.Contains(st.TailscaleIPs, q.ip) {
		return false
	}
	var found [32]byte
	for pub, p := range st.Peer {
		if p == nil {
			continue
		}
		same := string(p.ID) == q.node
		if !same && !slices.Contains(p.TailscaleIPs, q.ip) {
			continue
		}
		if !same || found != [32]byte{} || pub.IsZero() || p.PublicKey != pub || !p.Online || !p.InNetworkMap || p.Expired || p.ShareeNode || p.AltSharerUserID != 0 ||
			!slices.Contains(p.TailscaleIPs, q.ip) || p.KeyExpiry != nil && !time.Now().Before(*p.KeyExpiry) {
			return false
		}
		found = sha256.Sum256([]byte(pub.String()))
	}
	if found == [32]byte{} || q.witness != [32]byte{} && found != q.witness {
		return false
	}
	q.witness = found
	return true
}

func packetEcho(ctx context.Context, pair echoPair, size int) linkcheck.Echo {
	if deadline, ok := ctx.Deadline(); !ok || ctx.Err() != nil || time.Until(deadline) < echoWait+100*time.Millisecond {
		return linkcheck.Echo{}
	}
	elapsed, e := sendSizeEcho(ctx, pair, size, true)
	switch {
	case e == nil && elapsed.Microseconds() > 0:
		return linkcheck.Echo{Bytes: size, Outcome: linkcheck.Reply, RTTUS: elapsed.Microseconds()}
	case errors.Is(e, errInnerSize):
		return linkcheck.Echo{Bytes: size, Outcome: linkcheck.PacketTooBig}
	case errors.Is(e, lite.ErrEchoTimeout):
		return linkcheck.Echo{Bytes: size, Outcome: linkcheck.Timeout}
	default:
		return linkcheck.Echo{}
	}
}

// Return only the exact peer FQDN assigned by the verified official
// control plane. No custom host, split hostname, URL, suffix search or
// address in a report is ever used as a DNS query.
func boundMagicName(st *ipnstate.Status, q packetRequest, ns protocol.NamespaceBinding) (string, []netip.Addr) {
	if !q.dns || !q.allowed(ns) || st == nil || st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled ||
		string(st.CurrentTailnet.StableID) != ns.TailnetID || st.Self == nil || string(st.Self.ID) != ns.LocalNodeID {
		return "", nil
	}
	suffix := strings.TrimSuffix(strings.ToLower(st.CurrentTailnet.MagicDNSSuffix), ".")
	prefix, ok := strings.CutSuffix(suffix, ".ts.net")
	if !ok || !protocol.ValidMachineName(prefix) {
		return "", nil
	}
	var result string
	var expected []netip.Addr
	for _, p := range st.Peer {
		if p == nil || string(p.ID) != q.node {
			continue
		}
		actual := strings.ToLower(p.DNSName)
		label, ok := strings.CutSuffix(actual, "."+suffix+".")
		if result != "" || !ok || !protocol.ValidMachineName(label) || !p.InNetworkMap || !p.Online || p.Expired ||
			!slices.Contains(p.TailscaleIPs, q.ip) || len(p.TailscaleIPs) > 2 || len(p.TailscaleIPs) == 2 && p.TailscaleIPs[0].Is4() == p.TailscaleIPs[1].Is4() {
			return "", nil
		}
		for _, ip := range p.TailscaleIPs {
			if !validFieldIP(ip) || ip.Is4() && ip != q.ip {
				return "", nil
			}
		}
		result, expected = actual, p.TailscaleIPs
	}
	return result, expected
}

type dnsLookup func(context.Context, string, string) ([]netip.Addr, error)

func checkSystemDNS(ctx context.Context, read func() (string, []netip.Addr), lookup dnsLookup) linkcheck.DNS {
	name, ips := read()
	if name == "" || ctx.Err() != nil {
		return linkcheck.DNS{Status: linkcheck.Skipped}
	}
	answer, e := lookup(ctx, "ip", name)
	if e != nil || ctx.Err() != nil {
		return linkcheck.DNS{Status: linkcheck.NoAnswer}
	}
	after, addresses := read()
	if after != name || !slices.Equal(ips, addresses) || ctx.Err() != nil {
		return linkcheck.DNS{Status: linkcheck.Skipped}
	}
	return linkcheck.Compare(ips, answer)
}

func runPacketCheck(ctx context.Context, root string, lc *local.Client, c liteCredential, q packetRequest, permit func(context.Context) bool) linkcheck.Report {
	denied := linkcheck.Refused(linkcheck.Unavailable)
	c.Token = ""
	ns := c.Namespace
	if !ingest.FullCollector(c.AgentID) || !q.allowed(ns) || lc == nil || root == "" || permit == nil || !permit(ctx) || ctx.Err() != nil {
		return denied
	}
	preflight, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pair, e := verifyEchoTarget(preflight, lc, c, "", q.node, q.matches)
	if e != nil || pair.dst != q.ip || !permit(preflight) {
		return denied
	}
	verify := func(call context.Context) (linkcheck.Selection, bool) {
		if !permit(call) {
			return linkcheck.Selection{}, false
		}
		current, e := verifyEchoTarget(call, lc, c, "", q.node, q.matches)
		if e != nil || current != pair {
			return linkcheck.Selection{}, false
		}
		f, e := readFullCore(call, lc, ns.LocalNodeID)
		p, ok := f.Peers[q.node]
		if e != nil || !ok || p.Generation == 0 || !permit(call) {
			return linkcheck.Selection{}, false
		}
		return linkcheck.Selection{Source: f.Source, Generation: p.Generation, Path: p.Selected, Cursor: f.Cursor}, true
	}
	if _, ok := verify(preflight); !ok {
		return denied
	}
	task := linkcheck.Task{Permit: permit, Verify: verify,
		Send: func(call context.Context, size int) linkcheck.Echo {
			if !permit(call) {
				return linkcheck.Echo{}
			}
			return packetEcho(call, pair, size)
		}}
	if q.dns {
		task.Lookup = func(call context.Context) linkcheck.DNS {
			return checkSystemDNS(call, func() (string, []netip.Addr) {
				prefs, e := lc.GetPrefs(call)
				if e != nil || prefs == nil || !prefs.CorpDNS {
					return "", nil
				}
				st, e := lc.Status(call)
				if e != nil || !q.matches(st) || !permit(call) {
					return "", nil
				}
				current, e := echoAddresses(st, c, "", q.node, time.Now())
				if e != nil || current != pair {
					return "", nil
				}
				return boundMagicName(st, q, ns)
			}, net.DefaultResolver.LookupNetIP)
		}
	}
	expires, e := lite.ReserveLocalSurvey(ctx, filepath.Join(root, "echo.sqlite"), ns, []string{q.node})
	if errors.Is(e, lite.ErrProbeBudget) {
		return linkcheck.Refused(linkcheck.Budget)
	}
	if e != nil {
		return denied
	}
	return linkcheck.Run(ctx, expires, task)
}
