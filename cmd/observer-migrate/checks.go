package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const fullVersion = "1.106.4-observer-full"

// cmd/tailscaled/tailscaled.service from the pinned v1.106.4 source.
// A modified unit may select a different state backend when restarted.
func stockUnit(data []byte) bool {
	return hash(data) == "b975caad21103ab3086998b56e0003181e7473819921226bb22d243a4df7e7f6"
}

func decodeJournal(raw []byte) (transaction, error) {
	var t transaction
	if len(raw) > 8192 || json.Unmarshal(raw, &t) != nil || t.Schema != schema || !t.valid() {
		return transaction{}, errInvalid
	}
	// Require the exact canonical encoding. Unknown, duplicate, missing
	// or conflicting fields must never authorize any service transition.
	canonical, err := json.Marshal(t)
	if err != nil || !bytes.Equal(raw, canonical) {
		return transaction{}, errInvalid
	}
	return t, nil
}

var (
	release    = regexp.MustCompile(`^1\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})(-t[0-9a-f]{7,40}(-g[0-9a-f]{7,40})?)?$`)
	errVersion = errors.New("unsupported version, refusing an unknown build or a downgrade")
	errFormat  = errors.New("expected a registered, unsealed local file store, cannot migrate this format")
	errCustom  = errors.New("custom daemon settings, network roles or a nonstandard client require a separate migration plan")
)

// The same-device Windows trial narrows this range further. Never silently
// offer a downgrade, an unstable track or a vendor build.
func nativeVersion(v string) bool {
	return nativeVersionFor(runtime.GOOS, v)
}

func nativeVersionFor(platform, v string) bool {
	m := release.FindStringSubmatch(v)
	if m == nil {
		return false
	}
	minor, e1 := strconv.Atoi(m[1])
	patch, e2 := strconv.Atoi(m[2])
	// The Linux pin is unchanged. Admit the separately tested Windows
	// release without also accepting intermediate, unreviewed versions.
	return e1 == nil && e2 == nil && minor%2 == 0 &&
		(minor < 106 || minor == 106 && (patch <= 4 || platform == "windows" && patch == 6))
}

// The pinned upstream file store uses an outer map of opaque JSON strings.
// Inspect only the container. Never decode a profile or unseal any value.
type opaque bool

func (o *opaque) UnmarshalJSON(b []byte) error {
	if len(b) < 2 || b[0] != '"' {
		return errFormat
	}
	*o = len(b) > 2
	return nil
}

func fileStore(data []byte) bool {
	var keys map[string]opaque
	if json.Unmarshal(data, &keys) != nil {
		return false
	}
	machine := bool(keys["_machinekey"])
	_, key := keys["key"]
	_, nonce := keys["nonce"]
	_, sealed := keys["data"]
	return machine && !key && !nonce && !sealed
}

type localStatus struct {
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

type preferences struct {
	ControlURL, ExitNodeID, AutoExitNode, ExitNodeIP, OperatorUser string
	WantRunning, LoggedOut, CorpDNS, RouteAll, RunSSH, ShieldsUp   bool
	ForceDaemon                                                    bool
	RunWebClient, RemoteConfig, NoSNAT, ExitNodeAllowLANAccess     bool
	NetfilterMode                                                  int
	AdvertiseTags, AdvertiseRoutes, AdvertiseServices, DriveShares []opaqueEntry
	AppConnector                                                   struct{ Advertise bool }
	RelayServerPort                                                *uint16
}

// Unsupported values are counted, never retained.
type opaqueEntry struct{}

func (*opaqueEntry) UnmarshalJSON([]byte) error { return nil }

func identify(st localStatus, p preferences, kernel []netip.Addr, now time.Time) (identity, error) {
	if st.BackendState != "Running" || !st.TUN || !p.WantRunning || p.LoggedOut ||
		st.Self == nil || !st.Self.InNetworkMap || st.Self.Expired ||
		st.Self.KeyExpiry != nil && !now.Before(*st.Self.KeyExpiry) ||
		st.CurrentTailnet == nil || !ingest.ValidID(st.Self.ID) || !ingest.ValidID(st.CurrentTailnet.StableID) ||
		(p.ControlURL != "" && p.ControlURL != "https://controlplane.tailscale.com" && p.ControlURL != "https://login.tailscale.com") {
		return identity{}, errIdentity
	}
	if p.ExitNodeID != "" || p.ExitNodeIP != "" || p.AutoExitNode != "" ||
		p.OperatorUser != "" || p.RunWebClient || p.RemoteConfig || p.ExitNodeAllowLANAccess ||
		p.NetfilterMode != 2 || p.NoSNAT || p.AppConnector.Advertise || p.RelayServerPort != nil ||
		len(p.AdvertiseTags)+len(p.AdvertiseRoutes)+len(p.AdvertiseServices)+len(p.DriveShares) != 0 {
		return identity{}, errCustom
	}
	if len(st.TailscaleIPs) == 0 {
		return identity{}, errIdentity
	}
	for _, ip := range st.TailscaleIPs {
		if !protocol.IsTailnetIP(ip) || !slices.Contains(kernel, ip) {
			return identity{}, errIdentity
		}
	}
	return identity{
		Node: hash([]byte(st.Self.ID)), Network: hash([]byte(st.CurrentTailnet.StableID)),
		Policy: policy{DNS: p.CorpDNS, Routes: p.RouteAll, SSH: p.RunSSH, Shields: p.ShieldsUp, MagicDNS: st.CurrentTailnet.MagicDNSEnabled},
	}, nil
}

// Require the standard package arguments, not just a process called
// tailscaled. Never return raw arguments or the defaults file to the caller.
func defaultPort(data []byte) (string, error) {
	port := ""
	flags := false
	for line := range bytes.Lines(data) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		switch {
		case bytes.HasPrefix(line, []byte("PORT=")) && port == "":
			port = string(line[len("PORT="):])
			if len(port) >= 2 && port[0] == '"' && port[len(port)-1] == '"' {
				port = port[1 : len(port)-1]
			}
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || strconv.FormatUint(n, 10) != port {
				return "", errCustom
			}
		case bytes.Equal(line, []byte(`FLAGS=""`)) && !flags:
			flags = true
		default:
			return "", errCustom
		}
	}
	if !flags || port == "" {
		return "", errCustom
	}
	return port, nil
}

func expectedArgs(full bool, port string) []byte {
	args := []string{oldBinary, "--state=" + oldState, "--socket=" + socketPath, "--port=" + port}
	if full {
		args = []string{fullBinary, "--tun=tailscale0", "--statedir=" + newDir, "--socket=" + socketPath, "--port=0"}
	}
	return []byte(strings.Join(args, "\x00") + "\x00")
}
