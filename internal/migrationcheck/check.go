// Package migrationcheck validates the read-only LocalAPI view used by the
// migration operator and the Windows diagnostics window. No raw observation
// is a log or an authorization to change services.
package migrationcheck

import (
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var release = regexp.MustCompile(`^1\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})(-t[0-9a-f]{7,40}(-g[0-9a-f]{7,40})?)?$`)

// NativeVersionFor accepts precisely the runtime stamps supported by the
// recovery operator. A matching PE resource alone cannot prove compatibility.
func NativeVersionFor(platform, v string) bool {
	m := release.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	minor, e1 := strconv.Atoi(m[1])
	patch, e2 := strconv.Atoi(m[2])
	// Keep the Linux pin independent of the tested Windows patch releases.
	return e1 == nil && e2 == nil && minor%2 == 0 &&
		(minor < 106 || minor == 106 && (patch <= 4 || platform == "windows" && patch <= 6))
}

type Status struct {
	Version, BackendState string
	TUN                   bool
	TailscaleIPs          []netip.Addr
	Self                  *struct {
		ID                    string
		HostName, DNSName     string
		UserID                uint64
		Tags                  []string
		InNetworkMap, Expired bool
		KeyExpiry             *time.Time
	}
	CurrentTailnet *struct {
		StableID        string
		MagicDNSEnabled bool
	}
}

type Preferences struct {
	ControlURL, ExitNodeID, AutoExitNode, ExitNodeIP, OperatorUser string
	WantRunning, LoggedOut, CorpDNS, RouteAll, RunSSH, ShieldsUp   bool
	ForceDaemon                                                    bool
	RunWebClient, RemoteConfig, NoSNAT, ExitNodeAllowLANAccess     bool
	NetfilterMode                                                  int
	AdvertiseTags, AdvertiseRoutes, AdvertiseServices, DriveShares []OpaqueEntry
	AppConnector                                                   struct{ Advertise bool }
	RelayServerPort                                                *uint16
}

// Unsupported values are counted, never retained.
type OpaqueEntry struct{}

func (*OpaqueEntry) UnmarshalJSON([]byte) error { return nil }

// Issues carries only finite categories. A missing input must be handled
// by the caller, never passed off as a successful check.
type Issues uint32

const (
	Backend Issues = 1 << iota
	Tunnel
	Login
	Map
	Expired
	Node
	Network
	Control
	Exit
	Operator
	Web
	Remote
	ExitLAN
	Filter
	AppConnector
	Relay
	Tags
	Routes
	Services
	Shares
	NoAddress
	InvalidAddress
	MissingIPv4
	MissingIPv6
)

const (
	SessionIssues = Backend | Tunnel | Login | Map | Expired | Node | Network | Control
	RoleIssues    = Exit | Operator | Web | Remote | ExitLAN | Filter | AppConnector | Relay | Tags | Routes | Services | Shares
	AddressIssues = NoAddress | InvalidAddress | MissingIPv4 | MissingIPv6
)

// Session and role checks remain independent of address availability.
// The Linux and Windows operators additionally enforce their own SSH rules.
func CheckStatus(st Status, now time.Time) (issues Issues) {
	if st.BackendState != "Running" {
		issues |= Backend
	}
	if !st.TUN {
		issues |= Tunnel
	}
	if st.Self == nil || !st.Self.InNetworkMap {
		issues |= Map
	}
	if st.Self != nil && (st.Self.Expired || st.Self.KeyExpiry != nil && !now.Before(*st.Self.KeyExpiry)) {
		issues |= Expired
	}
	if st.Self == nil || !ingest.ValidID(st.Self.ID) {
		issues |= Node
	}
	if st.CurrentTailnet == nil || !ingest.ValidID(st.CurrentTailnet.StableID) {
		issues |= Network
	}
	return issues
}

func CheckPreferences(p Preferences) (issues Issues) {
	if !p.WantRunning || p.LoggedOut {
		issues |= Login
	}
	if p.ControlURL != "" && p.ControlURL != "https://controlplane.tailscale.com" && p.ControlURL != "https://login.tailscale.com" {
		issues |= Control
	}
	if p.ExitNodeID != "" || p.ExitNodeIP != "" || p.AutoExitNode != "" {
		issues |= Exit
	}
	if p.OperatorUser != "" {
		issues |= Operator
	}
	if p.RunWebClient {
		issues |= Web
	}
	if p.RemoteConfig {
		issues |= Remote
	}
	if p.ExitNodeAllowLANAccess {
		issues |= ExitLAN
	}
	if p.NetfilterMode != 2 || p.NoSNAT {
		issues |= Filter
	}
	if p.AppConnector.Advertise {
		issues |= AppConnector
	}
	if p.RelayServerPort != nil {
		issues |= Relay
	}
	if len(p.AdvertiseTags) != 0 {
		issues |= Tags
	}
	if len(p.AdvertiseRoutes) != 0 {
		issues |= Routes
	}
	if len(p.AdvertiseServices) != 0 {
		issues |= Services
	}
	if len(p.DriveShares) != 0 {
		issues |= Shares
	}
	return issues
}

func CheckAddresses(assigned, kernel []netip.Addr) (issues Issues) {
	if len(assigned) == 0 {
		return NoAddress
	}
	for _, ip := range assigned {
		switch {
		case !protocol.IsTailnetIP(ip):
			issues |= InvalidAddress
		case slices.Contains(kernel, ip):
		case ip.Is4():
			issues |= MissingIPv4
		default:
			issues |= MissingIPv6
		}
	}
	return issues
}
