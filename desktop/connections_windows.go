package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/statuspath"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn/ipnstate"
)

// Only a verified, local Full installation can supply this view. It is a
// transient presentation of recent communication, not an address book. The
// short label is display-only. No command accepts it as an identifier.
type ConnectionView struct {
	paths           Paths
	Measuring       string          `json:"measuring,omitempty"`
	SecondMeasuring string          `json:"secondMeasuring,omitempty"`
	Rows            []ConnectionRow `json:"rows"`
	Measured        bool            `json:"measured"`
	Seconds         float64         `json:"seconds,omitempty"`
	More            int             `json:"more,omitempty"`
	Unlisted        *LinkSubtotal   `json:"unlisted,omitempty"`
}

// Bind a preview only to its own peer in this inspection. Short names are
// display labels, never join keys. An eligible peer outside the recent list
// still has a named preview, but no other row inherits its results.
func (v *ConnectionView) markMeasurement(s controlState, current *linkBaseline, id string, index int) string {
	if id == "" || id == string(s.node) {
		return ""
	}
	var name string
	for _, p := range s.peers {
		if string(p.id) == id {
			if name != "" || !safeShortName(p.label) {
				return ""
			}
			name = p.label
		}
	}
	if name == "" || current == nil || !sameOwner(s, current.owner) || current.slots[id] == "" {
		return name
	}
	for i := range v.Rows {
		r := &v.Rows[i]
		if r.Slot == current.slots[id] && r.Online && r.Name == name {
			r.Measurement = index
			break
		}
	}
	return name
}

type ConnectionRow struct {
	IPv6        *IPv6Evidence         `json:"ipv6,omitempty"`
	Slot        string                `json:"slot"`
	Measurement int                   `json:"measurement,omitempty"` // 1 or 2 in this snapshot only
	Name        string                `json:"name"`
	Online      bool                  `json:"online"`
	Active      bool                  `json:"active"`
	Exit        bool                  `json:"exit,omitempty"`
	Path        protocol.PathType     `json:"path"`
	RelayName   string                `json:"relayName,omitempty"`
	Handshake   *time.Time            `json:"handshake,omitempty"`
	LastSend    *time.Time            `json:"lastSend,omitempty"`
	Bytes       *LinkBytes            `json:"bytes,omitempty"`
	Delta       *LinkBytes            `json:"delta,omitempty"`
	Transfers   []TransportBytes      `json:"transfers,omitempty"`
	Packets     *LinkPackets          `json:"packets,omitempty"`
	Passive     *history.PassiveStats `json:"passive,omitempty"`
	Changes     []LinkChange          `json:"changes,omitempty"`
	Timeline    []LinkMinute          `json:"timeline,omitempty"`
	Presence    []LinkPresence        `json:"presence,omitempty"`
}

type LinkChange struct {
	FromRelay string            `json:"fromRelay,omitempty"`
	ToRelay   string            `json:"toRelay,omitempty"`
	At        time.Time         `json:"at"`
	From      protocol.PathType `json:"from"`
	To        protocol.PathType `json:"to"`
	Direct    string            `json:"direct,omitempty"`
}
type LinkPackets struct {
	Sent     uint64 `json:"sent"`
	Received uint64 `json:"received"`
}
type LinkBytes struct {
	Sent     uint64 `json:"sent"`
	Received uint64 `json:"received"`
}

// The UI can sum the displayed rows. Beyond the display limit, pass only
// comparable deltas and their coverage, never another list of peer identities.
type LinkSubtotal struct {
	Peers   int          `json:"peers"`
	Bytes   *LinkBytes   `json:"bytes,omitempty"`
	Packets *LinkPackets `json:"packets,omitempty"`
}

func unlistedTraffic(rows []observedLink) *LinkSubtotal {
	var total LinkSubtotal
	var bytes LinkBytes
	var packets LinkPackets
	complete := true
	for _, peer := range rows {
		r := peer.row
		if r.Delta == nil {
			continue
		}
		// At most MaxCorePeers (512) safe integer pairs fit into uint64.
		total.Peers++
		bytes.Sent += r.Delta.Sent
		bytes.Received += r.Delta.Received
		if r.Packets == nil {
			complete = false
			continue
		}
		packets.Sent += r.Packets.Sent
		packets.Received += r.Packets.Received
	}
	if total.Peers > 0 && bytes.Sent <= maxLinkValue && bytes.Received <= maxLinkValue {
		total.Bytes = &bytes
	}
	if total.Peers > 0 && complete && packets.Sent <= maxLinkValue && packets.Received <= maxLinkValue {
		total.Packets = &packets
	}
	return &total
}

type TransportBytes struct {
	Path  protocol.PathType `json:"path"`
	Bytes LinkBytes         `json:"bytes"`
}

type observedLink struct {
	id  string
	row ConnectionRow
}

// Both local views must make the same selection. Empty means that we have
// no active signal, unknown means that activity has no evidenced path.
func (peer observedLink) activePath(verified map[string]protocol.CorePeer) protocol.PathType {
	if !peer.row.Active {
		return ""
	}
	if path := verified[peer.id].Selected; path.IsCorePath() {
		return path
	}
	if peer.row.Path.IsCorePath() {
		return peer.row.Path
	}
	return protocol.PathTypeUnknown
}

type linkSample struct {
	at          time.Time
	network     Network
	links       []observedLink
	frame       full.Frame
	feed        bool
	environment *full.CachedNetwork
}
type linkBaseline struct {
	quality map[string]full.Reading
	slots   map[string]string
	owner   controlState
	at      time.Time
	source  string
	peers   map[string]protocol.CorePeer
}

func safeShortName(s string) bool {
	return deviceLabel.MatchString(s) && !strings.Contains(strings.ToLower(s), "tskey-") && protocol.RedactSecrets(s) == s
}

func safeDisplayName(p *ipnstate.PeerStatus) string {
	name, _, _ := strings.Cut(p.DNSName, ".")
	if name == "" {
		name = p.HostName
	}
	if !safeShortName(name) {
		return ""
	}
	return strings.ToLower(name)
}

func moment(t, now time.Time) *time.Time {
	if t.IsZero() || t.After(now) || t.Year() < 1970 {
		return nil
	}
	v := t.UTC()
	return &v
}

func statusLinks(st *ipnstate.Status, n Network, at time.Time) *linkSample {
	if n.State != "Running" || n.Peers == nil || n.Paths == nil || st == nil || st.Self == nil || len(st.Peer) != *n.Peers {
		return nil
	}
	s := &linkSample{at: at, network: n}
	for _, p := range st.Peer {
		if p == nil || expired(p, at) || p.ShareeNode || p.AltSharerUserID != 0 {
			continue
		}
		r := ConnectionRow{Name: safeDisplayName(p), Online: p.Online, Active: p.Active, Exit: p.ExitNode,
			Path: protocol.PathTypeUnknown, Handshake: moment(p.LastHandshake, at), LastSend: moment(p.LastWrite, at)}
		if r.Active {
			r.Path = statuspath.Selected(p.CurAddr, p.PeerRelay)
		}
		s.links = append(s.links, observedLink{string(p.ID), r})
	}
	slices.SortFunc(s.links, func(a, b observedLink) int { return strings.Compare(a.id, b.id) })
	return s
}

// The same pipe, profile, node and SID must still be active after the
// optional counter read. A missing counter provider leaves status-only
// evidence usable. A failed identity check invalidates the complete view.
func (lc localCore) completeLinks(ctx context.Context, s *controlState) bool {
	read, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	feed := false
	frame, environment, err := full.ReadLocalOverview(read, func(r *http.Request) (*http.Response, error) {
		resp, err := lc.DoLocalRequest(r)
		if err == nil && resp != nil {
			v := resp.Header.Values("X-Observer-Background")
			feed = len(v) == 1 && v[0] == "1"
		}
		return resp, err
	}, string(s.node), "windows")
	ok := err == nil
	if ok && len(s.pathPeers) > 0 && !s.prefs.shields {
		if paths, err := lc.readPaths(read, string(s.node)); err == nil {
			s.transport = &paths
		}
	}
	cancel()
	current, err := lc.current(ctx)
	if err != nil || ctx.Err() != nil || current.ID != s.profile || current.NodeID != s.node ||
		current.LocalUserID != s.user || !official(current.ControlURL) {
		return false
	}
	if ok {
		s.links.frame = frame
		s.links.feed = feed
		s.links.environment = environment
		s.links.at = time.Now()
	}
	return true
}

// Do not round large integers through JavaScript, infer rates from totals,
// or bridge a counter rollback on a single transport with another's gain.
const maxLinkValue = 1<<53 - 1

func traffic(current, prior protocol.CorePeer) (total, delta *LinkBytes, paths []TransportBytes) {
	if !ingest.ValidCounter(current) {
		return nil, nil, nil
	}
	total = &LinkBytes{}
	if current.Generation == prior.Generation && ingest.ValidCounter(prior) {
		delta = &LinkBytes{}
	}
	for _, path := range protocol.CorePaths() {
		a, b := current.Paths[path], prior.Paths[path]
		if a.TxBytes > maxLinkValue-total.Sent || a.RxBytes > maxLinkValue-total.Received {
			return nil, nil, nil
		}
		total.Sent += a.TxBytes
		total.Received += a.RxBytes
		if a.TxBytes < b.TxBytes || a.RxBytes < b.RxBytes || a.TxPackets < b.TxPackets || a.RxPackets < b.RxPackets {
			delta = nil
		}
		if delta != nil {
			part := LinkBytes{a.TxBytes - b.TxBytes, a.RxBytes - b.RxBytes}
			delta.Sent += part.Sent
			delta.Received += part.Received
			if part != (LinkBytes{}) {
				paths = append(paths, TransportBytes{path, part})
			}
		}
	}
	if delta == nil {
		paths = nil
	}
	return total, delta, paths
}

// Call only when traffic has already established a continuous generation.
// No packet counter is a measurement of application delivery or loss.
func intervalPackets(now, prev protocol.CorePeer) *LinkPackets {
	var out LinkPackets
	for _, path := range protocol.CorePaths() {
		a, b := now.Paths[path], prev.Paths[path]
		tx, rx := a.TxPackets-b.TxPackets, a.RxPackets-b.RxPackets
		if tx > maxLinkValue-out.Sent || rx > maxLinkValue-out.Received {
			return nil
		}
		out.Sent += tx
		out.Received += rx
	}
	return &out
}

func adjustPath(p *Paths, t protocol.PathType, n int) {
	switch t {
	case protocol.PathTypeDirectIPv4:
		p.Direct4 += n
	case protocol.PathTypeDirectIPv6:
		p.Direct6 += n
	case protocol.PathTypePeerRelay:
		p.PeerRelay += n
	case protocol.PathTypeDERP:
		p.DERP += n
	default:
		p.Unknown += n
	}
}

func moving(row ConnectionRow) bool {
	return row.Delta != nil && (*row.Delta != (LinkBytes{}) || row.Packets != nil && *row.Packets != (LinkPackets{}))
}
func lastActivity(r ConnectionRow) time.Time {
	var at time.Time
	for _, t := range []*time.Time{r.LastSend, r.Handshake} {
		if t != nil && t.After(at) {
			at = *t
		}
	}
	return at
}

// Background reads never allocate row handles or move a live foreground
// baseline. One independently verified tray sample can replace an expired
// baseline, subject to the same source, generation and elapsed-time checks.
func (h *linkHistory) collect(s controlState, prev *linkBaseline, publish bool) (*ConnectionView, *linkBaseline) {
	o := s.links
	if o == nil || s.node == "" || s.profile == "" || s.state != "Running" || o.network.Paths == nil {
		*h = linkHistory{}
		return nil, nil
	}
	v := &ConnectionView{Rows: []ConnectionRow{}, paths: *o.network.Paths}
	next := &linkBaseline{owner: controlState{node: s.node, profile: s.profile, user: s.user, service: s.service}, at: o.at, slots: make(map[string]string)}
	var slots map[string]string
	if prev != nil && sameOwner(s, prev.owner) && !o.at.Before(prev.at) && o.at.Sub(prev.at) <= linkFresh {
		slots = prev.slots
	}
	if prev == nil || o.at.Sub(prev.at) > linkFresh {
		prev = h.tray
	}
	rows := make([]observedLink, 0, len(o.links))
	var prior map[string]protocol.CorePeer
	if o.frame.ValidOn(string(s.node), "windows") {
		v.Measured = true
		next.source, next.peers = o.frame.Source, o.frame.Peers
		next.quality = o.frame.Quality
		if prev != nil && sameOwner(s, prev.owner) && prev.source == next.source {
			if elapsed := next.at.Sub(prev.at); elapsed >= time.Second && elapsed <= linkFresh {
				v.Seconds = elapsed.Seconds()
				prior = prev.peers
			}
		}
	}
	for _, peer := range o.links {
		r := peer.row
		if p, ok := o.frame.Peers[peer.id]; ok && v.Measured {
			r.Bytes, r.Delta, r.Transfers = traffic(p, prior[peer.id])
			if r.Delta != nil {
				r.Packets = intervalPackets(p, prior[peer.id])
				if v.Seconds < 60 {
					// The desktop and uploader maintain independent cursors.
					// No monitoring grant or network requests are needed here.
					evidence := full.PassiveDelta(prev.quality[peer.id], next.quality[peer.id], 0)
					r.Passive = history.LatestPassive(evidence, 0)
				}
			}
			if selected := peer.activePath(next.peers); selected != "" && selected != r.Path {
				adjustPath(&v.paths, r.Path, -1)
				r.Path = selected
				adjustPath(&v.paths, r.Path, 1)
			}
			if r.Active && p.Selected == r.Path && r.Path.ValidRelayName(p.RelayName) {
				r.RelayName = p.RelayName
			}
		}
		if !r.Active && !moving(r) && o.at.Sub(lastActivity(r)) > linkWindow {
			continue
		}
		rows = append(rows, observedLink{id: peer.id, row: r})
	}
	slices.SortStableFunc(rows, func(left, right observedLink) int {
		a, b := left.row, right.row
		rank := func(r ConnectionRow) int {
			if moving(r) {
				return 0
			}
			if r.Active {
				return 1
			}
			return 2
		}
		if i := cmp.Compare(rank(a), rank(b)); i != 0 {
			return i
		}
		return strings.Compare(a.Name, b.Name)
	})
	const limit = 128
	if len(rows) > limit {
		v.More = len(rows) - limit
		if prior != nil {
			v.Unlisted = unlistedTraffic(rows[limit:])
		}
		rows = rows[:limit]
	}
	h.observe(next, s, rows)
	h.tray = nil
	if !publish {
		if v.Measured {
			h.tray = next
		}
		return nil, nil
	}
	for _, peer := range rows {
		r := peer.row
		h.peers[peer.id].render(h.at, &r)
		// Window-only Vue key. Independent of names and identity, too
		// short to be a control revision and never accepted as an action.
		r.Slot = slots[peer.id]
		if r.Slot == "" {
			r.Slot = rand.Text()[:16]
		}
		next.slots[peer.id] = r.Slot
		v.Rows = append(v.Rows, r)
	}
	return v, next
}
