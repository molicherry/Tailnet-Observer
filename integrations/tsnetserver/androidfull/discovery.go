package androidfull

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/receivers"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// These values are for the in-process, private native UI. No stable ID,
// discovery request or reply is ever stored or submitted to monitoring.
type ReceiverChoice struct{ Key, Name, Address string }
type ReceiverView struct {
	State   string
	Choices []ReceiverChoice `json:",omitempty"`
}
type selection struct {
	choice ReceiverChoice
	target target
	pin    [32]byte
}
type receiverLookup struct {
	cancel    context.CancelFunc
	done      <-chan []selection
	expires   time.Time
	options   []selection
	requested bool
}

var localPreferenceName = regexp.MustCompile(`^(network|paths-v1)-[a-f0-9]{64}\.json$`)

// A prior registration, even if temporarily disabled, can only be changed
// by choosing an explicit destination. Fail closed on unreadable storage.
func emptyMonitorRoot(root string) bool {
	dir, err := os.Lstat(root)
	if err != nil || !dir.IsDir() {
		return false
	}
	f, err := os.Open(root)
	if err != nil {
		return false
	}
	actual, statErr := f.Stat()
	// The VPN and private path controls also exist without monitoring.
	// Only their exact local file names are harmless. A credential folder,
	// link, disabled enrollment or incomplete write blocks discovery.
	entries, readErr := f.ReadDir(33)
	if f.Close() != nil || statErr != nil || !os.SameFile(dir, actual) || readErr != nil && !errors.Is(readErr, io.EOF) || len(entries) > 32 {
		return false
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !localPreferenceName.MatchString(e.Name()) {
			return false
		}
	}
	return true
}

// Include every advertised address in duplicate detection, even when an
// offline or shared peer was filtered out of the telemetry projection.
func receiverPeers(s status, peers map[string]peerOptions, now time.Time) []receivers.Peer {
	if s.state != "ready" || s.Owner == 0 || len(peers) > 512 {
		return nil
	}
	eligible := map[string]bool{}
	for _, p := range s.node.Peers {
		eligible[p.PeerNodeID] = p.Presence.Online != nil && *p.Presence.Online && !p.Presence.KeyExpired
	}
	out := make([]receivers.Peer, 0, len(peers))
	for _, p := range peers {
		out = append(out, receivers.Peer{ID: p.ID, DNSName: p.DNSName, HostName: p.HostName, IPs: p.TailscaleIPs, Tags: p.Tags,
			Eligible: eligible[p.ID] && p.InNetworkMap && p.Online && !p.Expired && !p.ShareeNode && p.AltSharerUserID == 0 && (p.KeyExpiry.IsZero() || now.Before(p.KeyExpiry))})
	}
	return out
}

func (s status) candidates() []receivers.Option {
	choices := receivers.Options(s.Network, s.Self, s.receivers)
	var out []receivers.Option
	for _, option := range choices {
		if !option.Hint || len(out) >= receivers.Limit {
			break
		}
		if t, err := targetFor(s, option.IP.String()); err == nil && receivers.Pin(s.Network, s.Self, t.Node, option.IP) == option.Pin {
			out = append(out, option)
		}
	}
	return out
}

// The HTTP transport can detach a pending dial from its request. Bound every
// such call to the picker as well, and drain calls before releasing the engine.
type lookupSource struct {
	source
	lifetime context.Context
	mu       sync.Mutex
	closed   bool
	active   sync.WaitGroup
}

func (s *lookupSource) enter(ctx context.Context) (context.Context, func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.lifetime.Err() != nil || ctx.Err() != nil {
		return nil, nil, false
	}
	s.active.Add(1)
	child, cancel := context.WithCancel(s.lifetime)
	stop := context.AfterFunc(ctx, cancel)
	return child, func() { stop(); cancel(); s.active.Done() }, true
}
func (s *lookupSource) dial(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
	child, leave, ok := s.enter(ctx)
	if !ok {
		return nil, context.Canceled
	}
	defer leave()
	return s.source.dial(child, dst)
}
func (s *lookupSource) verify(ctx context.Context, t target) error {
	child, leave, ok := s.enter(ctx)
	if !ok {
		return context.Canceled
	}
	defer leave()
	return s.source.verify(child, t)
}
func (s *lookupSource) drain() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.active.Wait()
}

func verifyCandidate(ctx context.Context, src source, t target) error {
	ip, e := netip.ParseAddr(t.Address)
	if e != nil || !ip.Is4() || !protocol.IsTailnetIP(ip) || ctx.Err() != nil {
		return errUnavailable
	}
	ns := protocol.NamespaceBinding{
		ServerNodeID: t.Node, LocalNodeID: t.Origin.Self, TailnetID: t.Origin.Network,
		InstanceID: "full-discovery-v1", ServerURL: "http://" + t.Address + ":8080", Channel: protocol.TransportModeSchemeATailnetHTTP,
	}
	// Invoke only the anonymous challenge. No random registration token,
	// writer, queue, profile or OS networking fallback is created here.
	lifetime, cancel := context.WithCancel(ctx)
	lookup := &lookupSource{source: src, lifetime: lifetime}
	defer lookup.drain()
	defer cancel()
	return (bound{lookup, t}).policy(ns).VerifyTailnetPeer(lifetime, ip, t.Node)
}

func lookupCandidates(ctx context.Context, items []selection, check func(context.Context, target) error) []selection {
	if len(items) > receivers.Limit || ctx.Err() != nil {
		return nil
	}
	var ok [receivers.Limit]bool
	var group sync.WaitGroup
	for i, item := range items {
		group.Go(func() {
			probe, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			ok[i] = check(probe, item.target) == nil && probe.Err() == nil
		})
	}
	group.Wait()
	if ctx.Err() != nil {
		return nil
	}
	var out []selection
	for i, item := range items {
		if ok[i] {
			out = append(out, item)
		}
	}
	return out
}

func (c *Client) cancelDiscovery() {
	if c.discovery.cancel != nil {
		c.discovery.cancel()
	}
	c.discovery = receiverLookup{}
}

func (c *Client) canSearch(s status) bool {
	return c.online && c.session == s.identity && s.state == "ready" && c.handle != "" && c.attached != 0 && c.attached == c.plan.ID &&
		c.monitor == nil && c.checked && emptyMonitorRoot(c.root)
}

func (c *Client) findReceivers(s status, now time.Time) error {
	if !c.canSearch(s) || now.Before(c.nextLookup) {
		return errUnavailable
	}
	c.cancelDiscovery()
	nonce := rand.Text()
	var items []selection
	for _, o := range s.candidates() {
		t, err := targetFor(s, o.IP.String())
		if err != nil {
			continue
		}
		items = append(items, selection{ReceiverChoice{c.ref("receiver", nonce+t.key()), o.Name, t.Address}, t, o.Pin})
	}
	result := make(chan []selection, 1)
	ctx, cancel := context.WithTimeout(c.ctx, 4*time.Second)
	c.discovery = receiverLookup{cancel: cancel, done: result, expires: now.Add(time.Minute), requested: true}
	c.nextLookup = now.Add(10 * time.Second)
	src := c.engine
	c.lookupWorkers.Go(func() {
		defer cancel()
		result <- lookupCandidates(ctx, items, func(ctx context.Context, t target) error { return verifyCandidate(ctx, src, t) })
	})
	return nil
}

func (c *Client) receiverView(s status, now time.Time) *ReceiverView {
	if !c.canSearch(s) {
		c.cancelDiscovery()
		return nil
	}
	lookup := &c.discovery
	if !lookup.requested {
		return &ReceiverView{State: "ready"}
	}
	if !now.Before(lookup.expires) {
		c.cancelDiscovery()
		return &ReceiverView{State: "expired"}
	}
	if lookup.done != nil {
		select {
		case lookup.options = <-lookup.done:
			lookup.done = nil
		default:
			return &ReceiverView{State: "checking"}
		}
	}
	choices := s.candidates()
	v := &ReceiverView{State: "empty"}
	for _, item := range lookup.options {
		if !slices.ContainsFunc(choices, func(o receivers.Option) bool { return o.Pin == item.pin && o.Name == item.choice.Name }) {
			c.cancelDiscovery()
			return &ReceiverView{State: "expired"}
		}
		v.Choices = append(v.Choices, item.choice)
	}
	if len(v.Choices) > 0 {
		v.State = "choose"
	}
	return v
}
func (c *Client) useReceiver(s status, key string, now time.Time) error {
	view := c.receiverView(s, now)
	if view == nil || view.State != "choose" || key == "" {
		return errUnavailable
	}
	for _, item := range c.discovery.options {
		if key != item.choice.Key {
			continue
		}
		t, err := targetFor(s, item.choice.Address)
		if err != nil || t != item.target || !c.canSearch(s) {
			return errUnavailable
		}
		c.cancelDiscovery()
		c.monitor = beginMonitor(c.ctx, c.root, bound{c.engine, t}, true, nil)
		return nil
	}
	return errUnavailable
}
