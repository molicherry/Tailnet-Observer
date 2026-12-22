//go:build windows && amd64 && integration && observer_state_bridge

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Used by TestWindowsStateRoundTrip only. No real service, server settings,
// default paths or VPN state. The fixture is seeded by the pinned original.
func TestWindowsStateBridge(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	root, e := os.Getwd()
	if err != nil || e != nil || filepath.Base(root) != "observer-synthetic" {
		t.Fatal("fixture context required")
	}
	v := winVault{filepath.Join(root, "recovery"), winAccess{user.User.Sid}}
	stock := filepath.Join(root, "isolated")
	action := os.Getenv("OBSERVER_STATE_FIXTURE")
	if action == "prepare" {
		if _, err := os.Lstat(v.dir); !os.IsNotExist(err) || v.access.directory(t.Context(), v.dir, true) != nil {
			t.Fatal("expected an empty private fixture")
		}
		createStockTestDir(t, stock, v.access)
		return
	}
	if v.access.directory(t.Context(), v.dir, false) != nil || v.access.checkDirectory(t.Context(), stock, true) != nil ||
		v.access.directory(t.Context(), stock, false) == nil {
		t.Fatal("missing fixture")
	}
	h := mockWithVault(v, true)
	h.sameDevice()
	h.base.Identity.Node = hash([]byte("synthetic-device"))
	h.live = h.base.Identity
	h.base.Version = os.Getenv("OBSERVER_SYNTHETIC_VERSION")
	path := filepath.Join(stock, "observer-synthetic-state.json")
	f, err := os.Open(path)
	if err != nil || !v.access.stateFile(windows.Handle(f.Fd())) {
		if f != nil && f.Close() != nil {
			t.Error("close failed")
		}
		t.Fatal("unprotected synthetic state")
	}
	raw, err := readWinBounded(f, maxWinState)
	if err != nil || windowsFormat(raw) != "file" {
		t.Fatal("bad fixture")
	}
	h.raw = raw
	switch action {
	case "begin":
		h.trap = func(op winChange) error {
			if op == stopCore && !h.u.full {
				h.raw = raw
			}
			return nil
		}
		h.must(t, "begin", awaitingIdentity)
	case "rollback":
		record, err := v.load()
		if err != nil || !record.Trial.preserves() || record.Trial.Stopped == hash(raw) {
			t.Fatal("expected a real upstream state update")
		}
		h.u.full, h.u.automatic, h.u.instance = true, false, record.Trial.Invocation
		h.must(t, "watch", awaitingIdentity)
		x, err := winAction(t.Context(), h, v, command{action: "verify", id: record.Trial.ID, expected: "synthetic-device"})
		if err != nil || x.Phase != verified {
			t.Fatal("receipt verification", err)
		}
		h.must(t, "rollback", restored)
		h.checkOriginal(t)
		if v.onlyHandoff("") != nil || h.restored != 0 {
			t.Fatal("missing retirement or stale restore")
		}
	default:
		t.Fatal("expected synthetic bridge operation")
	}
}
