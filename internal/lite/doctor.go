package lite

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// LocalReport is deliberately independent of the machine identifiers in a
// snapshot. Nil counts signal that a trustworthy status was unavailable.
type LocalReport struct {
	State    string `json:"state"`
	Advice   string `json:"advice"`
	IPv4     bool   `json:"ipv4"`
	IPv6     bool   `json:"ipv6"`
	MagicDNS *bool  `json:"magic_dns"`
	Visible  *int   `json:"visible_peers"`
	Expired  *int   `json:"expired_keys"`
	Active   *int   `json:"active_links"`
	Observed *int   `json:"observed_paths"`
}

func Doctor(ctx context.Context) LocalReport {
	if ctx.Err() != nil {
		return LocalReport{State: "canceled", Advice: "Retry the local check."}
	}
	path, err := tailscalePath()
	if err != nil {
		return LocalReport{State: "cli_missing", Advice: "Install the official Tailscale CLI or check its local path."}
	}
	raw, err := readStatus(ctx, path)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return LocalReport{State: "timeout", Advice: "Check the local Tailscale service and retry."}
		}
		return LocalReport{State: "unreadable", Advice: "Check local service availability and permission to read status."}
	}
	return assessStatus(raw)
}

func assessStatus(raw []byte) LocalReport {
	var s status
	invalid := LocalReport{State: "invalid_status", Advice: "Check the installed client version and its local status."}
	if len(raw) > protocol.MaxUncompressedBatchBytes || json.Unmarshal(raw, &s) != nil || s.BackendState == "" {
		return invalid
	}
	if s.Self.Expired || s.BackendState == "NeedsLogin" {
		return LocalReport{State: "login_required", Advice: "Check node key expiry and authenticate with the official client."}
	}
	if s.BackendState != "Running" {
		return LocalReport{State: "not_running", Advice: "Check the local Tailscale service and selected profile."}
	}
	if !ingest.ValidID(s.Self.ID) {
		return LocalReport{State: "missing_identity", Advice: "Check that the current login has a stable node identity."}
	}
	ips := s.Self.TailscaleIPs
	if len(ips) == 0 {
		ips = s.TailscaleIPs
	}
	v4, v6 := tailnetIPs(ips)
	if v4 == "" && v6 == "" {
		return LocalReport{State: "no_tailnet_address", Advice: "Check the current profile and assigned Tailnet addresses."}
	}
	// This local label is never a binding or an authorization and cannot be
	// exported. Reuse the collector filters for duplicates and shared peers.
	n, err := ParseStatus(raw, "local-check")
	if err != nil {
		return invalid
	}
	visible, expired, active, observed := len(n.Peers), 0, 0, 0
	for _, p := range n.Peers {
		if p.Presence.KeyExpired {
			expired++
		}
		if p.Activity == protocol.ActivityActive {
			active++
		}
		if p.Observed {
			observed++
		}
	}
	return LocalReport{State: "ready", Advice: "Local status only. Check the paired profile with observer-lite doctor before relying on server connectivity.", IPv4: v4 != "", IPv6: v6 != "", MagicDNS: s.CurrentTailnet.MagicDNSEnabled, Visible: &visible, Expired: &expired, Active: &active, Observed: &observed}
}
