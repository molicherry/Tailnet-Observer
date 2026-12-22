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

func observeWindows(ctx context.Context, rt http.RoundTripper, trial bool, addresses func() ([]netip.Addr, error)) (identity, string, error) {
	return observeMeasuredWindows(ctx, rt, trial, addresses, "", "")
}

func observeMeasuredWindows(ctx context.Context, rt http.RoundTripper, trial bool, addresses func() ([]netip.Addr, error), file, digest string) (identity, string, error) {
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
	switch st.BackendState {
	case "NoState", "Starting":
		return identity{}, "", errStarting
	case "NeedsLogin", "NeedsMachineAuth":
		return identity{}, "", errPending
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

func (h nativeWindows) observe(ctx context.Context, u winUnit, preserve bool) (identity, string, error) {
	if !u.running || !u.valid() {
		return identity{}, "", errNative
	}
	var file, digest string
	if preserve && !u.full {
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
	return pollWindowsIdentity(ctx, u, preserve, func(ctx context.Context) (identity, string, error) {
		return observeMeasuredWindows(ctx, rt, u.full, windowsIPs, file, digest)
	}, h.unit)
}

// Only an expired local readiness wait on the original is distinguishable
// from identity drift. Missing login approval, an interrupted caller and a
// changed service are never evidence that the original merely needs time.
func pollWindowsIdentity(parent context.Context, u winUnit, preserve bool,
	probe func(context.Context) (identity, string, error), unit func(context.Context) (winUnit, error),
) (identity, string, error) {
	limit := time.Now().Add(12 * time.Second)
	ctx, cancel := context.WithDeadline(parent, limit)
	defer cancel()
	retry := time.NewTicker(300 * time.Millisecond)
	defer retry.Stop()
	loginRequired := false
	// The fortieth tick and the deadline can become ready together.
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
			return errIdentity
		}
		return nil
	}
	for {
		if e := check(); e != nil {
			return identity{}, "", e
		}
		id, v, err := probe(ctx)
		if errors.Is(err, errPending) && !errors.Is(err, errStarting) {
			loginRequired = true
		}
		// After restoring the original, allow its verified child a bounded
		// start-up interval. A trial's login remains an explicit pending state.
		starting := preserve && errors.Is(err, errStarting)
		if err == nil || !errors.Is(err, errLocal) && !starting && (u.full || !errors.Is(err, errPending)) {
			if err == nil && check() != nil {
				return identity{}, "", errIdentity
			}
			return id, v, err
		}
		select {
		case <-ctx.Done():
		case <-retry.C:
		}
		if e := check(); e != nil {
			return identity{}, "", e
		}
		if current, e := unit(ctx); e != nil || current != u {
			return identity{}, "", errNative
		}
	}
}
