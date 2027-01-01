package main

import (
	"context"
	"errors"
	"time"
)

var (
	errBBUpdate         = errors.New("the monitoring update is not ready. Keep the current installation and check the committed run, watchdog, backups and inactive writer")
	errBBUpdateRestored = errors.New("monitoring update stopped. The previous watchdog is running. The VPN was not switched")
	errBBUpdateConsole  = errors.New("cannot verify the monitoring watchdog. Keep both directories, the VPN and backups intact and check the independent console")
)

// Never include child output or an OS error in the operator's diagnostic.
func bbProofResult(line string, childErr error) error {
	switch line {
	case "verified\n":
		if childErr == nil {
			return nil
		}
	case "profile\n":
		return errors.New("check the dedicated collector account and its empty private directory")
	case "node\n", "core\n":
		return errors.New("the collector cannot verify the local Full node or read its counters")
	case "target\n", "policy\n":
		return errors.New("check the receiver address and expected network")
	case "receiver\n":
		return errors.New("the selected receiver did not pass the anonymous check. Verify its identity and Tailnet connectivity")
	}
	return errors.New("cannot verify the private connection handoff to the collector")
}

// The update cannot call any VPN start, stop, recovery or boot operation.
// Only two fully verified watchdog directories may trade places. Return
// whether the exchange happened even if syncing the parent failed.
type bbGuardChange interface {
	pause(context.Context, bool) error
	exchange(context.Context, bool) (bool, error)
	resume(context.Context, bool) error
}

func bbSwitchMonitor(ctx context.Context, change bbGuardChange) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	e := change.pause(ctx, false)
	swapped := false
	if e == nil && ctx.Err() == nil {
		swapped, e = change.exchange(ctx, false)
		if swapped && e == nil && ctx.Err() == nil && change.resume(ctx, true) == nil {
			return nil
		}
	}
	// CLI interruption must not abandon a stopped watchdog. Restore only
	// the exact previous pair, without ever touching the running core.
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	if swapped {
		if change.pause(recovery, true) != nil {
			return errBBUpdateConsole
		}
		restored, err := change.exchange(recovery, true)
		if !restored {
			return errBBUpdateConsole
		}
		if err != nil {
			return errors.Join(errBBUpdateConsole, change.resume(recovery, false))
		}
	}
	if change.resume(recovery, false) != nil {
		return errBBUpdateConsole
	}
	return errBBUpdateRestored
}
