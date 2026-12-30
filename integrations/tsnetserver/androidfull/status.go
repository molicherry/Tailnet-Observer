package androidfull

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/receivers"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/net/tsaddr"
)

var errUnavailable = errors.New("Android Full unavailable")
var loginURL = regexp.MustCompile("^https://login[.]tailscale[.]com/a/[A-Za-z0-9_-]{8,128}$")

type requestLocal func(*http.Request) (*http.Response, error)
type identity struct {
	Network, Self string
	Owner         uint64
}
type status struct {
	state, login string
	keyLogin     bool
	identity
	node      protocol.NodeSnapshot
	options   map[string]peerOptions
	receivers []receivers.Peer
}

func readStatus(ctx context.Context, request requestLocal) (status, error) {
	data, err := full.ReadLocalCore(ctx, request, "status")
	if err != nil {
		return status{}, errUnavailable
	}
	defer clear(data)
	return parseStatus(data)
}
func parseStatus(data []byte) (status, error) {
	var raw struct {
		BackendState, AuthURL string
		HaveNodeKey           bool
		CurrentTailnet        struct{ StableID string }
		Peer                  map[string]peerOptions
		Self                  struct {
			ID     string
			UserID uint64
		}
	}
	if len(data) > protocol.MaxUncompressedBatchBytes || json.Unmarshal(data, &raw) != nil {
		return status{}, errUnavailable
	}
	switch raw.BackendState {
	case "NeedsLogin":
		s := status{state: "login", keyLogin: !raw.HaveNodeKey && raw.Self.ID == "" &&
			(raw.AuthURL == "" || loginURL.MatchString(raw.AuthURL))}
		if loginURL.MatchString(raw.AuthURL) {
			s.login = raw.AuthURL
		}
		return s, nil
	case "NeedsMachineAuth":
		return status{state: "approval"}, nil
	case "Starting", "NoState":
		return status{state: "starting"}, nil
	case "Running":
	default:
		return status{}, errUnavailable
	}
	node, err := lite.ParseStatus(data, raw.CurrentTailnet.StableID)
	if err != nil || node.OS != "android" || !ingest.ValidSnapshot(node) || node.Presence.KeyExpired ||
		node.Binding.NodeID != raw.Self.ID || len(node.Peers) > ingest.MaxCorePeers {
		return status{}, errUnavailable
	}
	s := status{state: "ready", identity: identity{raw.CurrentTailnet.StableID, raw.Self.ID, raw.Self.UserID}, node: node, options: make(map[string]peerOptions)}
	for _, peer := range raw.Peer {
		if peer.ID == "" || !peer.InNetworkMap || peer.Expired {
			continue
		}
		if _, exists := s.options[peer.ID]; exists {
			return status{}, errUnavailable
		}
		s.options[peer.ID] = peer
	}
	s.receivers = receiverPeers(s, raw.Peer, time.Now())
	return s, nil
}

// The platform only receives canonical addresses from the verified network
// map. Optional networks and DNS require explicit local consent and a
// matching configuration from the current engine.
type Plan struct {
	ID                     uint64
	Local, Routes          []string
	Networks, DNS, Domains []string
	Exit                   bool
	// Exclude the resolver host routes and exit-node defaults.
	subnets int
}

func privateAddress(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.String() == s && !a.Is4In6() && protocol.IsTailnetIP(a) &&
		a != tsaddr.TailscaleServiceIP() && a != tsaddr.TailscaleServiceIPv6() && !tsaddr.Tailscale4To6Range().Contains(a)
}
func routing(n protocol.NodeSnapshot) (Plan, error) {
	p := Plan{Local: []string{}, Routes: []string{}}
	seen := make(map[string]bool)
	families := make(map[bool]bool)
	for _, ip := range []string{n.Binding.TailnetIPv4, n.Binding.TailnetIPv6} {
		if ip == "" {
			continue
		}
		if !privateAddress(ip) || seen[ip] {
			return Plan{}, errUnavailable
		}
		p.Local = append(p.Local, ip)
		seen[ip] = true
		families[strings.Contains(ip, ":")] = true
	}
	if len(p.Local) == 0 || n.Presence.KeyExpired || len(n.Peers) > ingest.MaxCorePeers {
		return Plan{}, errUnavailable
	}
	for _, peer := range n.Peers {
		if peer.Presence.KeyExpired {
			continue
		}
		for _, ip := range peer.PeerTailnetIPs {
			if !privateAddress(ip) || seen[ip] {
				return Plan{}, errUnavailable
			}
			seen[ip] = true
			if families[strings.Contains(ip, ":")] {
				p.Routes = append(p.Routes, ip)
			}
		}
	}
	slices.Sort(p.Routes)
	return p, nil
}
func (p Plan) same(other Plan) bool {
	return p.Exit == other.Exit && slices.Equal(p.Local, other.Local) && slices.Equal(p.Routes, other.Routes) &&
		slices.Equal(p.Networks, other.Networks) && slices.Equal(p.DNS, other.DNS) && slices.Equal(p.Domains, other.Domains)
}

type Peer struct {
	id               string
	Key              string
	ProbeEligible    bool
	PathKey          string `json:",omitempty"`
	Timeline         []Minute
	Trend            []Point
	Name             string
	Addresses        []string
	Online           *bool
	Expired, Active  bool
	Path             protocol.PathType
	Relay            string
	Totals, Interval *protocol.PathCounters
	Seconds          int
	Quality          *history.PassiveStats
	Recent           []Change
}
type Change struct {
	Direct               string
	At                   int64
	From, To             protocol.PathType
	Relay, PreviousRelay string
	Initial              bool
}

type measurements struct {
	traces map[string]*trace
	key    identity
	at     time.Time
	frame  full.Frame
	// Values are retained only until the next real sample interval, and
	// never across an identity change, generation reset or long gap.
	last map[string]Peer
}

func sum(p protocol.CorePeer) *protocol.PathCounters {
	var t protocol.PathCounters
	for _, c := range p.Paths {
		if c.TxBytes > math.MaxInt64-t.TxBytes || c.RxBytes > math.MaxInt64-t.RxBytes ||
			c.TxPackets > math.MaxInt64-t.TxPackets || c.RxPackets > math.MaxInt64-t.RxPackets {
			return nil
		}
		t.TxBytes += c.TxBytes
		t.RxBytes += c.RxBytes
		t.TxPackets += c.TxPackets
		t.RxPackets += c.RxPackets
	}
	return &t
}
func delta(a, b protocol.CorePeer) *protocol.PathCounters {
	if a.Generation == 0 || a.Generation != b.Generation {
		return nil
	}
	for path, old := range a.Paths {
		v, ok := b.Paths[path]
		if !ok || v.TxBytes < old.TxBytes || v.RxBytes < old.RxBytes || v.TxPackets < old.TxPackets || v.RxPackets < old.RxPackets {
			return nil
		}
	}
	x, y := sum(a), sum(b)
	if x == nil || y == nil {
		return nil
	}
	return &protocol.PathCounters{TxBytes: y.TxBytes - x.TxBytes, RxBytes: y.RxBytes - x.RxBytes, TxPackets: y.TxPackets - x.TxPackets, RxPackets: y.RxPackets - x.RxPackets}
}
func (m *measurements) project(s status, f full.Frame, now time.Time) []Peer {
	dt := now.Sub(m.at)
	if m.key != s.identity || m.frame.Source != f.Source || m.frame.Cursor > f.Cursor || dt < 0 || dt >= time.Minute {
		var prior map[string]*trace
		if m.key == s.identity && m.frame.Source == f.Source && dt >= 0 && m.frame.Cursor <= f.Cursor && dt < timelineWindow {
			prior = m.traces
		}
		*m = measurements{key: s.identity, at: now, frame: f, last: make(map[string]Peer), traces: prior}
		dt = 0
	}
	tick := dt >= 15*time.Second
	rows := make([]Peer, 0, len(s.node.Peers))
	next := make(map[string]Peer)
	traces := make(map[string]*trace)
	for _, p := range s.node.Peers {
		id := p.PeerNodeID
		r := Peer{Name: p.Presence.MachineName, Addresses: p.PeerTailnetIPs, Online: p.Presence.Online, Expired: p.Presence.KeyExpired,
			Active: p.Activity == protocol.ActivityActive, Path: protocol.PathTypeUnknown}
		if r.Name == "" {
			r.Name = "未命名设备"
		}
		if c, ok := f.Peers[id]; ok && !r.Expired {
			if r.Active && c.Selected.IsCorePath() {
				r.Path = c.Selected
				r.Relay = c.RelayName
			}
			r.Totals = sum(c)
			old, seen := m.frame.Peers[id]
			if seen && old.Generation == c.Generation {
				if tick {
					r.Interval = delta(old, c)
					if r.Interval != nil {
						r.Seconds = int(dt.Round(time.Second) / time.Second)
						a, aok := m.frame.Quality[id]
						b, bok := f.Quality[id]
						if aok && bok {
							r.Quality = history.LatestPassive(full.PassiveDelta(a, b, 0), 0)
						}
					}
				} else if prev, ok := m.last[id]; ok {
					r.Interval, r.Seconds, r.Quality = prev.Interval, prev.Seconds, prev.Quality
				}
			}
		} else if !r.Expired && p.Observed && r.Active {
			// Polling can establish direct/peer relay only, never the home DERP.
			r.Path = p.PathType
		}
		r.id = id
		h := m.traces[id]
		if h == nil {
			h = new(trace)
		}
		h.update(id, &r, f, now, tick)
		traces[id] = h
		next[id] = r
		rows = append(rows, r)
	}
	if tick {
		m.at, m.frame = now, f
	}
	m.last = next
	m.traces = traces
	rank := func(r Peer) int {
		switch {
		case r.Expired:
			return 4
		case r.Active:
			return 0
		case r.Online == nil:
			return 2
		case *r.Online:
			return 1
		default:
			return 3
		}
	}
	slices.SortStableFunc(rows, func(a, b Peer) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return rows
}
