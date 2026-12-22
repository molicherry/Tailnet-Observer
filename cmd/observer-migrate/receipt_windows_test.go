package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

const (
	syntheticProfile = `{"_machinekey":"opaque","_profiles":"opaque","server-mode-start-key":"opaque","profile-0001":"opaque",`
	syntheticStopped = syntheticProfile + `"value":"stopped"}`
	syntheticUpdated = syntheticProfile + `"value":"updated"}`
)

func (h *mockWindows) sameDevice() {
	h.preserve = true
	h.raw = []byte(syntheticProfile + `"value":"running"}`)
	h.base.Identity.Policy.Unattended = true
	h.base.Identity.Addresses = hash([]byte("synthetic address set"))
	h.base.Identity.Device = hash([]byte("synthetic device"))
	h.live = h.base.Identity
	// A previous isolated login must not be touched in this mode.
	h.dirty = true
}

func (h *mockWindows) writeSlot(t *testing.T, tx transaction, slot int, data string) {
	t.Helper()
	f, err := h.vault.open(tx.ID+".handoff", windows.GENERIC_WRITE, windows.FILE_SHARE_READ, windows.OPEN_EXISTING)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(data))
	n, e := f.WriteAt(sum[:], int64(receiptHead+slot*sha256.Size))
	if errors.Join(e, f.Sync(), f.Close()) != nil || n != len(sum) {
		t.Fatal("receipt write failed")
	}
}

func TestWinPreserveLifecycle(t *testing.T) {
	for _, version := range kitrelease.WindowsOriginals() {
		t.Run(version, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.sameDevice()
			h.base.Version = version
			h.must(t, "plan", "")
			if len(h.transitions) != 0 || h.vault.onlyHandoff("") != nil {
				t.Fatal("plan caused a handoff")
			}
			tx := h.must(t, "begin", awaitingIdentity)
			if tx.Candidate != tx.Original.Identity.Node || !tx.preserves() || !h.u.full || !h.u.running || h.u.automatic {
				t.Fatal("wrong handoff state")
			}
			var out bytes.Buffer
			if winReport(&out, command{action: "status"}, tx, nil) != nil || !strings.Contains(out.String(), "EXPECTED_ORIGINAL_NODE_ID") {
				t.Fatal("missing second identity check")
			}
			for _, sensitive := range []string{"original-client", tx.Candidate, tx.Original.Daemon, tx.Original.Identity.Addresses, "login", "EXPECTED_NEW"} {
				if strings.Contains(out.String(), sensitive) {
					t.Fatal("unsafe status")
				}
			}
			if _, err := h.do(t, "confirm"); !errors.Is(err, errState) {
				t.Fatal("missing independent verification")
			}
			h.writeSlot(t, tx, 1, syntheticUpdated)
			h.must(t, "watch", awaitingIdentity) // interrupted before replacement
			h.raw = []byte(syntheticUpdated)
			h.must(t, "verify", verified)
			h.must(t, "confirm", committed)
			const next = syntheticProfile + `"value":"next"}`
			h.writeSlot(t, tx, 0, next)
			h.raw = []byte(next)
			h.must(t, "rollback", restored)
			h.checkOriginal(t)
			if !h.dirty || h.restored != 0 || string(h.raw) != next || h.vault.onlyHandoff("") != nil {
				t.Fatal("lost current state or touched old trial")
			}
			if _, err := h.vault.read(tx.ID+".closed", receiptSize); err != nil {
				t.Fatal("missing closed receipt")
			}
			h.must(t, "watch", restored)
			h.must(t, "plan", restored)
		})
	}
}

func TestWinPreserveRefusesBeforeStop(t *testing.T) {
	for name, change := range map[string]func(*mockWindows){
		"earlier":        func(h *mockWindows) { h.base.Version = "1.102.5" },
		"missing patch":  func(h *mockWindows) { h.base.Version = "1.104.3" },
		"later":          func(h *mockWindows) { h.base.Version = "1.106.7" },
		"interactive":    func(h *mockWindows) { h.base.Identity.Policy.Unattended = false },
		"no addresses":   func(h *mockWindows) { h.base.Identity.Addresses = "" },
		"parent":         func(h *mockWindows) { h.untrustedParent = true },
		"missing":        func(h *mockWindows) { h.missing = true },
		"wrong envelope": func(h *mockWindows) { h.raw = []byte("{}") },
		"legacy profile": func(h *mockWindows) { h.raw = []byte(`{"_machinekey":"opaque","_daemon":"legacy"}`) },
		"no startup key": func(h *mockWindows) {
			h.raw = []byte(`{"_machinekey":"opaque","_profiles":"opaque","profile-0001":"opaque"}`)
		},
		"no profiles": func(h *mockWindows) {
			h.raw = []byte(`{"_machinekey":"opaque","server-mode-start-key":"opaque","profile-0001":"opaque"}`)
		},
		"no active profile": func(h *mockWindows) {
			h.raw = []byte(`{"_machinekey":"opaque","server-mode-start-key":"opaque","_profiles":"opaque"}`)
		},
		"no device":     func(h *mockWindows) { h.base.Identity.Device = "" },
		"prior handoff": func(h *mockWindows) {},
	} {
		t.Run(name, func(t *testing.T) {
			h := syntheticWindows(t, false)
			h.sameDevice()
			if name == "prior handoff" {
				if err := h.vault.write("prior.HANDOFF", []byte("occupied"), false); err != nil {
					t.Fatal(err)
				}
			}
			change(h)
			for _, action := range []string{"plan", "begin"} {
				if x, err := h.do(t, action); err == nil || x.ID != "" || len(h.transitions) != 0 {
					t.Fatal("unsupported handoff reached SCM")
				}
			}
		})
	}
}

func TestWinPreserveIdentityDrift(t *testing.T) {
	for name, change := range map[string]func(*mockWindows){
		"login":   func(h *mockWindows) { h.pending = true },
		"node":    func(h *mockWindows) { h.live.Node = hash([]byte(demoNode)) },
		"network": func(h *mockWindows) { h.live.Network = hash([]byte("different network")) },
		"policy":  func(h *mockWindows) { h.live.Policy.Routes = !h.live.Policy.Routes },
		"address": func(h *mockWindows) { h.live.Addresses = hash([]byte("reassigned")) },
		"device":  func(h *mockWindows) { h.live.Device = hash([]byte("other machine name or owner")) },
	} {
		for _, at := range []string{"begin", "watch", "verify", "confirm"} {
			t.Run(name+"/"+at, func(t *testing.T) {
				h := syntheticWindows(t, true)
				h.sameDevice()
				if at != "begin" {
					h.must(t, "begin", awaitingIdentity)
				}
				if at == "confirm" {
					h.must(t, "verify", verified)
				}
				change(h)
				if x, err := h.do(t, at); !errors.Is(err, errIdentity) || x.Phase != restored || h.vault.onlyHandoff("") != nil {
					t.Fatal("identity drift not recovered", x.Phase, err)
				}
				h.checkOriginal(t)
			})
		}
	}
}

func TestWinPreserveInvalidWrites(t *testing.T) {
	for _, reason := range []string{"missing store", "missing receipt", "invalid receipt", "other transaction", "other image", "other node", "other snapshot", "swapped store", "wrong format", "removed profile", "truncated", "duplicate", "link"} {
		t.Run(reason, func(t *testing.T) {
			h := syntheticWindows(t, false)
			h.sameDevice()
			tx := h.must(t, "begin", awaitingIdentity)
			path := filepath.Join(h.vault.dir, tx.ID+".handoff")
			raw, err := h.vault.read(tx.ID+".handoff", receiptSize)
			if err != nil || len(raw) != receiptSize {
				t.Fatal("no receipt")
			}
			switch reason {
			case "missing store":
				h.missing = true
			case "missing receipt":
				err = os.Remove(path)
			case "link":
				err = os.Link(path, path+".link")
			case "duplicate":
				err = h.vault.write("other.handoff", raw, false)
			case "swapped store":
				h.raw = []byte(syntheticUpdated)
			case "removed profile":
				// A slot match alone cannot make a logged-out store usable.
				const empty = `{"_machinekey":"opaque","_profiles":"opaque","server-mode-start-key":"opaque"}`
				h.writeSlot(t, tx, 1, empty)
				h.raw = []byte(empty)
			case "wrong format":
				const sealed = `{"data":"opaque","nonce":"nonce","key":{"Public":"a","Private":"b"}}`
				h.writeSlot(t, tx, 1, sealed)
				h.raw = []byte(sealed)
			default:
				switch reason {
				case "invalid receipt":
					raw[0] ^= 1
				case "other transaction":
					raw[5] ^= 1
				case "other image":
					raw[receiptHead-65] ^= 1
				case "other node":
					raw[receiptHead-1] ^= 1
				case "other snapshot":
					raw[37] ^= 1
				case "truncated":
					raw = raw[:receiptSize-1]
				}
				err = os.WriteFile(path, raw, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			untouched := bytes.Clone(h.raw)
			for _, phase := range []string{recovering, recovering, rescue} {
				x, err := h.do(t, "watch")
				if !errors.Is(err, errRestore) || x.Phase != phase || h.restored != 0 || !h.u.full || !h.u.running || !bytes.Equal(untouched, h.raw) {
					t.Fatal("untrusted file accepted or overwritten", x.Phase, err)
				}
			}
		})
	}
}

func TestWinPreserveTrialBoundaries(t *testing.T) {
	for _, which := range []string{"expiry", "reboot", "wrong peer", "guard-stop", "boot change"} {
		t.Run(which, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.sameDevice()
			tx := h.must(t, "begin", awaitingIdentity)
			c := command{action: "watch", id: tx.ID}
			switch which {
			case "expiry":
				h.at.UTC += int64(window / time.Second)
			case "reboot":
				h.at.Boot = hash([]byte("next boot"))
			case "wrong peer":
				c.action, c.expected = "verify", demoNode
			case "guard-stop":
				c.action = "guard-stop"
			case "boot change":
				h.u.automatic = true
			}
			x, err := winAction(t.Context(), h, h.vault, c)
			if x.Phase != restored || c.action == "watch" && err == nil || c.action == "verify" && !errors.Is(err, errIdentity) {
				t.Fatal("trial did not recover", x.Phase, err)
			}
			h.checkOriginal(t)
		})
	}
}

func TestWinPreserveSchemaAndAddressSets(t *testing.T) {
	h := syntheticWindows(t, false)
	h.sameDevice()
	tx := h.must(t, "begin", awaitingIdentity)
	for _, change := range []func(*transaction){
		func(x *transaction) { x.Schema = schema }, func(x *transaction) { x.Phase = waiting },
		func(x *transaction) { x.Original.Daemon = "" }, func(x *transaction) { x.Original.Identity.Addresses = "" },
		func(x *transaction) { x.Candidate = "" }, func(x *transaction) { x.Candidate = hash([]byte(demoNode)) },
	} {
		x := tx
		change(&x)
		if x.valid() {
			t.Fatal("accepted mixed journal")
		}
	}
	fresh := syntheticWindows(t, false).must(t, "begin", waiting)
	raw, err := json.Marshal(fresh)
	if err != nil || bytes.Contains(raw, []byte("Addresses")) || bytes.Contains(raw, []byte("Daemon")) {
		t.Fatal("legacy journal changed")
	}
	a, b := netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("fd7a:115c:a1e0::10")
	first, e1 := addressSet([]netip.Addr{a, b})
	second, e2 := addressSet([]netip.Addr{b, a})
	if e1 != nil || e2 != nil || first != second || !digest.MatchString(first) {
		t.Fatal("order-dependent address digest")
	}
	for _, ips := range [][]netip.Addr{nil, {a, a}, {{}}, {b.WithZone("zone")}, {netip.MustParseAddr("::ffff:100.64.0.1")}} {
		if _, err := addressSet(ips); err == nil {
			t.Fatal("ambiguous address")
		}
	}
	matchesPolicy := windowsfull.MatchesStatePolicy
	if !matchesPolicy("file", false) || !matchesPolicy("tpm", true) || matchesPolicy("file", true) || matchesPolicy("tpm", false) || matchesPolicy("", false) {
		t.Fatal("implicit format conversion")
	}
}

func TestWinPreserveSealedEnvelope(t *testing.T) {
	// Only the outer storage shape is synthetic here. This is not TPM
	// hardware, a wrapped key, or an exercise of the TPM provider.
	const sealed = `{"key":{"Private":"opaque","Public":"opaque"},"data":"opaque","nonce":"opaque"}`
	const updated = `{"key":{"Private":"opaque","Public":"opaque"},"data":"next","nonce":"other"}`
	h := syntheticWindows(t, true)
	h.sameDevice()
	h.raw = []byte(sealed)
	h.trap = func(op winChange) error {
		if op == stopCore && !h.u.full {
			h.raw = []byte(sealed)
		}
		return nil
	}
	tx := h.must(t, "begin", awaitingIdentity)
	mark, err := h.vault.read(tx.ID+".handoff", receiptSize)
	if err != nil || len(mark) != receiptSize || string(mark[:5]) != "TOH1t" {
		t.Fatal("sealed kind not pinned")
	}
	h.writeSlot(t, tx, 1, updated)
	h.raw = []byte(updated)
	h.must(t, "verify", verified)
	h.must(t, "rollback", restored)
	h.checkOriginal(t)
	if string(h.raw) != updated || h.restored != 0 {
		t.Fatal("rewrote sealed envelope")
	}
}

func TestWinPreserveClosedReplay(t *testing.T) {
	h := syntheticWindows(t, true)
	h.sameDevice()
	tx := h.must(t, "begin", awaitingIdentity)
	h.writeSlot(t, tx, 1, syntheticUpdated)
	h.raw = []byte(syntheticUpdated)
	h.trap = func(op winChange) error {
		if op == startCore && !h.u.full {
			// Interrupted after retirement, before the original core starts.
			h.u.running = false
			h.u.instance = ""
			return errInjected
		}
		return nil
	}
	if x, err := h.do(t, "rollback"); !errors.Is(err, errRestore) || x.Phase != recovering || h.vault.onlyHandoff("") != nil {
		t.Fatal("did not reach closed handoff")
	}
	h.trap = nil
	h.must(t, "watch", restored)
	h.checkOriginal(t)
	if string(h.raw) != syntheticUpdated {
		t.Fatal("closed receipt did not protect latest state")
	}
}

func TestWinPreserveClosedBeforeSwitch(t *testing.T) {
	for _, change := range []string{"unchanged", "replaced"} {
		t.Run(change, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.sameDevice()
			tx := h.must(t, "begin", awaitingIdentity)
			h.writeSlot(t, tx, 1, syntheticUpdated)
			h.raw = []byte(syntheticUpdated)
			h.trap = func(op winChange) error {
				if op == stopCore && h.u.full {
					return errInjected
				}
				return nil
			}
			x, err := h.do(t, "rollback")
			if !errors.Is(err, errRestore) || x.Phase != recovering || h.u.running || !h.u.full || h.vault.closeHandoff(x) != nil {
				t.Fatal("failed to model interruption after receipt retirement")
			}
			h.trap = nil
			h.at.Boot = hash([]byte("next boot"))
			if change == "replaced" {
				const unknown = syntheticProfile + `"value":"unknown"}`
				h.raw = []byte(unknown)
				count := len(h.transitions)
				if next, err := h.do(t, "watch"); !errors.Is(err, errRestore) || next.Phase != recovering ||
					len(h.transitions) != count || string(h.raw) != unknown {
					t.Fatal("retired handoff authorized an unknown replacement")
				}
				return
			}
			h.must(t, "watch", restored)
			h.checkOriginal(t)
			if string(h.raw) != syntheticUpdated {
				t.Fatal("retired handoff failed to preserve the last write")
			}
		})
	}
}

func TestWinPreserveAutoStartDuringRestore(t *testing.T) {
	h := syntheticWindows(t, true)
	h.sameDevice()
	tx := h.must(t, "begin", awaitingIdentity)
	h.writeSlot(t, tx, 1, syntheticUpdated)
	h.raw = []byte(syntheticUpdated)
	h.trap = func(op winChange) error {
		if op == originalCore {
			return errInjected
		}
		return nil
	}
	if x, err := h.do(t, "rollback"); !errors.Is(err, errRestore) || x.Phase != recovering || h.u.full || !h.u.automatic || h.u.running {
		t.Fatal("did not stop after restoring stock auto-start")
	}
	// SCM starts the original before the recovery service on the next boot.
	// It may have already written a newer snapshot under its own authority.
	h.trap = nil
	h.at.Boot = hash([]byte("next boot"))
	h.u.running, h.u.instance = true, hash([]byte("stock after reboot"))[:32]
	const restarted = syntheticProfile + `"value":"stock restarted"}`
	h.raw = []byte(restarted)
	count := len(h.transitions)
	h.must(t, "watch", restored)
	h.checkOriginal(t)
	if len(h.transitions) != count || string(h.raw) != restarted || h.vault.onlyHandoff("") != nil {
		t.Fatal("recovery changed a running stock service or left the handoff active")
	}
}

func TestWinPreserveRejectMixedRecords(t *testing.T) {
	h := syntheticWindows(t, true)
	h.sameDevice()
	tx := h.must(t, "begin", awaitingIdentity)
	raw, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeJournal(raw); !errors.Is(err, errInvalid) {
		t.Fatal("Windows handoff accepted by Linux journal")
	}
	if _, err := winAction(t.Context(), h, h.vault, command{action: "begin"}); !errors.Is(err, errState) {
		t.Fatal("second trial")
	}
	h.must(t, "rollback", restored)
	h.preserve = false
	h.dirty = false
	h.live.Node = hash([]byte(demoNode))
	fresh := h.must(t, "begin", waiting)
	if fresh.preserves() || fresh.ID == tx.ID || fresh.Original.Daemon != "" || fresh.Original.Identity.Addresses != "" || fresh.Original.Identity.Device != "" {
		t.Fatal("cross-mode authorization")
	}
	h.must(t, "verify", verified)
	h.must(t, "rollback", restored)
	h.sameDevice()
	h.must(t, "begin", awaitingIdentity)
	h.must(t, "rollback", restored)
	h.checkOriginal(t)
}
