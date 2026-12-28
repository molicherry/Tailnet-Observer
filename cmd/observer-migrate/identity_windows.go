package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull/trialapi"
)

func windowsTransport(u winUnit) *http.Transport {
	if !u.running || !u.valid() {
		return trialapi.Transport(windowsfull.Installation{}, errLocal)
	}
	return trialapi.Transport(u.owner, errLocal)
}

func windowsIPs() ([]netip.Addr, error) {
	nic, err := net.InterfaceByName("Tailscale")
	if err != nil || nic.Flags&net.FlagUp == 0 {
		return nil, errIdentity
	}
	addrs, err := nic.Addrs()
	if err != nil {
		return nil, errIdentity
	}
	var ips []netip.Addr
	for _, addr := range addrs {
		if prefix, e := netip.ParsePrefix(addr.String()); e == nil {
			ips = append(ips, prefix.Addr())
		}
	}
	return ips, nil
}

var errStarting = fmt.Errorf("starting Windows client: %w", errPending)
var errWinOriginalTimeout = fmt.Errorf("original Windows client readiness check timed out: %w", errIdentity)
var errWinFullSilent = fmt.Errorf("no usable Full startup response: %w", errIdentity)
var errWinFullStarting = fmt.Errorf("Full startup deadline reached: %w", errIdentity)
var errWinStartupConflict = fmt.Errorf("unexpected Windows startup identity: %w", errIdentity)

const (
	winResponseWait = 12 * time.Second
	winStartupWait  = 60 * time.Second
)

// Starting can precede the first network map. Missing fields cannot prove
// identity, but a known conflict must never buy the service additional time.
func startupConflict(st localStatus, expected identity, now time.Time) bool {
	if s := st.Self; s != nil {
		if s.Expired || s.KeyExpiry != nil && !now.Before(*s.KeyExpiry) ||
			s.ID != "" && hash([]byte(s.ID)) != expected.Node ||
			s.InNetworkMap && deviceDigest(st) != expected.Device {
			return true
		}
	}
	if n := st.CurrentTailnet; n != nil && n.StableID != "" &&
		(hash([]byte(n.StableID)) != expected.Network || n.MagicDNSEnabled != expected.Policy.MagicDNS) {
		return true
	}
	if len(st.TailscaleIPs) > 0 {
		addresses, err := addressSet(st.TailscaleIPs)
		return err != nil || addresses != expected.Addresses
	}
	return false
}

func observeWindows(ctx context.Context, rt http.RoundTripper, trial bool, addresses func() ([]netip.Addr, error)) (identity, string, error) {
	return observeMeasuredWindows(ctx, rt, trial, addresses, "", "", nil)
}

func observeMeasuredWindows(ctx context.Context, rt http.RoundTripper, trial bool, addresses func() ([]netip.Addr, error), file, digest string, startup *identity) (identity, string, error) {
	var st localStatus
	if err := readLocal(ctx, rt, "status?peers=false", &st); err != nil {
		return identity{}, "", err
	}
	version := st.Version
	if trial {
		if version != kitrelease.WindowsCoreLong {
			return identity{}, "", errVersion
		}
	} else if kitrelease.WindowsRevisionMatch(file, digest, version) {
		// Preserve the numeric PE version in the existing journal. The
		// measured service bytes remain bound to baseline.Installation.
		version = file
	} else {
		if digest == kitrelease.WindowsStock1066Service || !nativeVersion(version) {
			return identity{}, "", errVersion
		}
		version, _, _ = strings.Cut(version, "-")
		if file != "" && version != file {
			return identity{}, "", errVersion
		}
	}
	if st.BackendState == "NeedsLogin" || st.BackendState == "NeedsMachineAuth" {
		return identity{}, "", errPending
	}
	// A known mismatch in the first ready response must not be hidden
	// by a later, unavailable preferences endpoint.
	if startup != nil && startupConflict(st, *startup, time.Now()) {
		return identity{}, "", errWinStartupConflict
	}
	if st.BackendState == "NoState" || st.BackendState == "Starting" {
		return identity{}, "", errStarting
	}
	var p preferences
	if err := readLocal(ctx, rt, "prefs", &p); err != nil {
		return identity{}, "", err
	}
	if p.RunSSH {
		return identity{}, "", errCustom
	}
	kernel, err := addresses()
	if err != nil {
		return identity{}, "", errIdentity
	}
	id, err := identify(st, p, kernel, time.Now())
	if err != nil {
		return identity{}, "", err
	}
	if trial {
		var f full.Frame
		// Ingestion accepts older Windows collectors. A live handoff must
		// match the exact Windows revision paired with this recovery kit.
		if readLocal(ctx, rt, "observer/full", &f) != nil || f.Revision != kitrelease.WindowsRevision ||
			!f.ValidOn(st.Self.ID, "windows") {
			return identity{}, "", errIdentity
		}
	}
	var last localStatus
	var prefs preferences
	if readLocal(ctx, rt, "status?peers=false", &last) != nil || last.Version != st.Version ||
		readLocal(ctx, rt, "prefs", &prefs) != nil || prefs.ForceDaemon != p.ForceDaemon {
		return identity{}, "", errIdentity
	}
	ips, err := addresses()
	if err != nil {
		return identity{}, "", errIdentity
	}
	check, err := identify(last, prefs, ips, time.Now())
	if err != nil || check != id || ctx.Err() != nil {
		return identity{}, "", errIdentity
	}
	id.Policy.Unattended = p.ForceDaemon
	id.Device = deviceDigest(st)
	if deviceDigest(last) != id.Device {
		return identity{}, "", errIdentity
	}
	id.Addresses, err = addressSet(st.TailscaleIPs)
	lastSet, e := addressSet(last.TailscaleIPs)
	if err != nil || e != nil || lastSet != id.Addresses {
		return identity{}, "", errIdentity
	}
	return id, version, nil
}

func (h nativeWindows) observe(ctx context.Context, u winUnit, options winObservation) (identity, string, error) {
	if !u.running || !u.valid() {
		return identity{}, "", errNative
	}
	var file, digest string
	if options.preserve && !u.full {
		// Do not infer compatibility from LocalAPI alone. original pins
		// the signed image for the entire command, including rollback.
		var err error
		file, digest, err = h.original(ctx)
		if err != nil {
			return identity{}, "", errVersion
		}
	}
	rt := windowsTransport(u)
	defer rt.CloseIdleConnections()
	return pollWindowsIdentity(ctx, u, options, func(ctx context.Context) (identity, string, error) {
		return observeMeasuredWindows(ctx, rt, u.full, windowsIPs, file, digest, options.startup)
	}, h.unit)
}

// Only an expired local readiness wait on the original is distinguishable
// from identity drift. Missing login approval, an interrupted caller and a
// changed service are never evidence that the original merely needs time.
func pollWindowsIdentity(parent context.Context, u winUnit, options winObservation,
	probe func(context.Context) (identity, string, error), unit func(context.Context) (winUnit, error),
) (identity, string, error) {
	first := time.Now()
	normal, hard := first.Add(winResponseWait), first.Add(winStartupWait)
	cold := options.preserve && options.startup != nil
	limit := normal
	retry := time.NewTicker(300 * time.Millisecond)
	defer retry.Stop()
	loginRequired := false
	// A retry tick and a deadline can become ready together.
	// Check the monotonic deadline even if the ticker wins the select.
	check := func() error {
		now := time.Now()
		if until, ok := parent.Deadline(); parent.Err() != nil || ok && !now.Before(until) {
			return errIdentity
		}
		if !now.Before(limit) {
			if !u.full && !loginRequired {
				return errWinOriginalTimeout
			}
			if u.full && cold && !loginRequired {
				if limit.Equal(hard) {
					return errWinFullStarting
				}
				return errWinFullSilent
			}
			return errIdentity
		}
		return nil
	}
	waitForRetry := func() error {
		ctx, cancel := context.WithDeadline(parent, limit)
		defer cancel()
		select {
		case <-ctx.Done():
		case <-retry.C:
		}
		if e := check(); e != nil {
			return e
		}
		if current, e := unit(ctx); e != nil || current != u {
			return errNative
		}
		return nil
	}
	for {
		if e := check(); e != nil {
			return identity{}, "", e
		}
		ctx, cancel := context.WithDeadline(parent, limit)
		id, v, err := probe(ctx)
		cancel()
		reply := time.Now()
		if errors.Is(err, errPending) && !errors.Is(err, errStarting) {
			loginRequired = true
		}
		// After restoring the original, allow its verified child a bounded
		// start-up interval. A trial's login remains an explicit pending state.
		starting := options.preserve && errors.Is(err, errStarting)
		if err == nil || !errors.Is(err, errLocal) && !starting && (u.full || !errors.Is(err, errPending)) {
			if e := check(); err == nil && e != nil {
				if e == errWinOriginalTimeout {
					// A late success is not evidence of a stalled original.
					e = errIdentity
				}
				return identity{}, "", e
			}
			return id, v, err
		}
		// Never extend a deadline on a late response, a blocked pipe or
		// an explicit login request. Each verified startup reply allows
		// another 12s of silence, capped at 60s from the first probe.
		if e := check(); e != nil {
			return identity{}, "", e
		}
		if loginRequired {
			limit = normal
		} else if cold && err == errStarting {
			limit = reply.Add(winResponseWait)
			if limit.After(hard) {
				limit = hard
			}
		}
		if e := waitForRetry(); e != nil {
			return identity{}, "", e
		}
	}
}
