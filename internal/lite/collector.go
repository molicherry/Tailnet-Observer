// Package lite collects a passive snapshot of an existing Tailscale instance.
package lite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Only decode fields used by the collector. CLI status can also contain auth
// URLs, keys, user profiles and public endpoints that must never be forwarded.
type status struct {
	BackendState   string
	MagicDNSSuffix string
	CurrentTailnet struct {
		MagicDNSSuffix  string
		MagicDNSEnabled *bool
	}
	TailscaleIPs []string
	Self         peer
	Peer         map[string]peer
}

type peer struct {
	ID, HostName, DNSName, OS string
	TailscaleIPs              []string
	ShareeNode, Expired       bool
	AltSharerUserID           int64
	Online                    *bool
	KeyExpiry                 time.Time
	Active                    *bool
	CurAddr, PeerRelay        string
}

// ValidTailnetID checks the local namespace label before reading any status.
func ValidTailnetID(id string) bool {
	return ingest.ValidID(id)
}

// Cap stdout while reading it, before allocating the JSON object graph.
type statusOutput struct {
	raw      []byte
	overflow bool
}

func (s *statusOutput) Write(p []byte) (int, error) {
	if len(p) > protocol.MaxUncompressedBatchBytes-len(s.raw) {
		s.overflow = true
		return 0, protocol.ErrPayloadTooLarge
	}
	s.raw = append(s.raw, p...)
	return len(p), nil
}

func tailscalePath() (string, error) {
	name := "tailscale"
	if runtime.GOOS == "windows" {
		name = "tailscale.exe"
		if dir := os.Getenv("ProgramFiles"); filepath.IsAbs(dir) {
			if path, err := exec.LookPath(filepath.Join(dir, "Tailscale", name)); err == nil {
				return path, nil
			}
		}
	}
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return "", errors.New("lite: Tailscale CLI unavailable")
	}
	return path, nil
}

// Collect runs exactly one read-only CLI operation. Neither arguments nor
// executable names come from telemetry, configuration, or the Observer Server.
func Collect(ctx context.Context, tailnetID string) (protocol.NodeSnapshot, error) {
	var empty protocol.NodeSnapshot
	if err := ctx.Err(); err != nil {
		return empty, fmt.Errorf("collect Tailscale status: %w", err)
	}
	if !ValidTailnetID(tailnetID) {
		return empty, protocol.ErrInvalidTailnetBinding
	}
	path, err := tailscalePath()
	if err != nil {
		return empty, err
	}
	raw, err := readStatus(ctx, path)
	if err != nil {
		return empty, err
	}
	return ParseStatus(raw, tailnetID)
}

func readStatus(ctx context.Context, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "status", "--json")
	cmd.WaitDelay = time.Second
	var out statusOutput
	cmd.Stdout = &out
	// Leave stderr disconnected. Authentication failures may include login URLs.
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("collect Tailscale status: %w", ctx.Err())
	}
	if out.overflow {
		return nil, protocol.ErrPayloadTooLarge
	}
	if err != nil {
		return nil, errors.New("lite: cannot read Tailscale status; check local service and permissions")
	}
	return out.raw, nil
}

// ParseStatus extracts only local observations. The configured tailnetID and
// these addresses do not prove identity or authorize transport (PRD §7.2).
func ParseStatus(raw []byte, tailnetID string) (protocol.NodeSnapshot, error) {
	var empty protocol.NodeSnapshot
	if len(raw) > protocol.MaxUncompressedBatchBytes {
		return empty, protocol.ErrPayloadTooLarge
	}
	var st status
	if err := json.Unmarshal(raw, &st); err != nil {
		return empty, errors.New("lite: invalid Tailscale status JSON")
	}
	if st.BackendState != "Running" || st.Self.Expired {
		return empty, errors.New("lite: Tailscale is not running with an active identity")
	}
	if !ValidTailnetID(tailnetID) || !ingest.ValidID(st.Self.ID) {
		return empty, protocol.ErrInvalidTailnetBinding
	}
	ips := st.Self.TailscaleIPs
	if len(ips) == 0 {
		ips = st.TailscaleIPs
	}
	v4, v6 := tailnetIPs(ips)
	if v4 == "" && v6 == "" {
		return empty, protocol.ErrInvalidTailnetBinding
	}
	node := protocol.NodeSnapshot{
		Binding: protocol.TailnetBinding{
			ControlURL: "https://controlplane.tailscale.com",
			TailnetID:  tailnetID, NodeID: st.Self.ID,
			TailnetIPv4: v4, TailnetIPv6: v6,
		},
		AgentMode:    protocol.AgentModeLite,
		ProbeMode:    protocol.ProbeModePassive,
		Capabilities: protocol.Capabilities{CanReadPathKind: true},
		Lifecycle:    protocol.LifecycleRunning,
		Reporting:    protocol.ReportingUnknown,
	}
	if ingest.ValidHost(st.Self.HostName) {
		node.Hostname = st.Self.HostName
	}
	if len(st.Self.OS) <= 32 && ingest.ValidID(st.Self.OS) {
		node.OS = st.Self.OS
	}
	now := time.Now().UTC()
	suffix := st.CurrentTailnet.MagicDNSSuffix
	if suffix == "" {
		suffix = st.MagicDNSSuffix
	}
	node.Presence = st.Self.presence(suffix, now)
	for _, p := range st.Peer {
		// Peer map keys are rotating public keys, never stable identifiers.
		if p.ShareeNode || p.AltSharerUserID != 0 || p.ID == st.Self.ID || !ingest.ValidID(p.ID) {
			continue
		}
		node.Peers = append(node.Peers, p.sample(suffix, now))
	}
	sort.Slice(node.Peers, func(i, j int) bool {
		return node.Peers[i].PeerNodeID < node.Peers[j].PeerNodeID
	})
	for i := 1; i < len(node.Peers); i++ {
		if node.Peers[i-1].PeerNodeID == node.Peers[i].PeerNodeID {
			return empty, errors.New("lite: ambiguous Tailscale peer identity")
		}
	}
	return node, nil
}

func tailnetIPs(raw []string) (v4, v6 string) {
	for _, value := range raw {
		addr, err := protocol.ParseTailnetIP(value)
		if err != nil {
			continue
		}
		if addr.Is4() && v4 == "" {
			v4 = addr.String()
		} else if addr.Is6() && v6 == "" {
			v6 = addr.String()
		}
	}
	return v4, v6
}

// Use the same Tailnet-relative name as the CLI. Do not forward a domain,
// strip an unrelated suffix, or resolve names on the network.
func (p peer) presence(suffix string, now time.Time) protocol.NodePresence {
	v := protocol.NodePresence{Online: p.Online, KeyExpired: p.Expired}
	label, domain, qualified := strings.Cut(strings.TrimSuffix(p.DNSName, "."), ".")
	if (!qualified || domain != "" && strings.EqualFold(domain, strings.TrimSuffix(suffix, "."))) && ingest.ValidHost(label) {
		v.MachineName = label
	} else if ingest.ValidHost(p.HostName) {
		v.MachineName = p.HostName
	}
	if t := p.KeyExpiry.UTC(); t.Year() > 1 && t.Year() <= 9999 {
		v.KeyExpiry = t
		v.KeyExpired = v.KeyExpired || !t.After(now)
	}
	return v
}

func (p peer) sample(suffix string, now time.Time) protocol.PeerLinkSample {
	s := protocol.PeerLinkSample{
		PeerNodeID: p.ID, PathType: protocol.PathTypeUnknown,
		Presence: p.presence(suffix, now),
		Activity: protocol.ActivityUnknown, Source: protocol.SourceUnknown,
		Confidence: protocol.ConfidenceUnknown,
	}
	v4, v6 := tailnetIPs(p.TailscaleIPs)
	if v4 != "" {
		s.PeerTailnetIPs = append(s.PeerTailnetIPs, v4)
	}
	if v6 != "" {
		s.PeerTailnetIPs = append(s.PeerTailnetIPs, v6)
	}
	if p.Active == nil || s.Presence.KeyExpired {
		return s
	}
	if !*p.Active {
		s.Activity = protocol.ActivityIdle
		return s
	}
	s.Activity = protocol.ActivityActive
	// Polling shows a selected path only. Relay alone can be a home DERP,
	// and cumulative peer counters cannot be attributed to this path.
	s.PathType = p.selectedPath()
	if s.PathType != protocol.PathTypeUnknown {
		s.Observed = true
		s.Source = protocol.SourceObserved
		s.Confidence = protocol.ConfidenceMedium
		s.LastSeenAt = now
	}
	return s
}

func (p peer) selectedPath() protocol.PathType {
	endpoint := p.CurAddr
	if p.PeerRelay != "" {
		addr, vni, ok := strings.Cut(p.PeerRelay, ":vni:")
		if _, err := strconv.ParseUint(vni, 10, 24); !ok || err != nil || endpoint != "" {
			return protocol.PathTypeUnknown
		}
		endpoint = addr
	}
	ap, err := netip.ParseAddrPort(endpoint)
	if err != nil || ap.Port() == 0 || !ap.Addr().IsGlobalUnicast() || protocol.IsFakeIP(ap.Addr()) {
		return protocol.PathTypeUnknown
	}
	if p.PeerRelay != "" {
		return protocol.PathTypePeerRelay
	}
	if ap.Addr().Unmap().Is4() {
		return protocol.PathTypeDirectIPv4
	}
	return protocol.PathTypeDirectIPv6
}
