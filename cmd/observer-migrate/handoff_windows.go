package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var (
	errWinGuard = errors.New("independent Windows recovery service is absent, unverified or stale")
	errKit      = errors.New("a separately signed Windows kit for the selected migration mode is required")
	errNative   = errors.New("Windows service configuration or process ownership changed")
	errStore    = errors.New("unsupported Windows state envelope or unexpected state change")
	errProfile  = errors.New("the isolated Windows profile directory is unavailable or in use")
)

// Read the shapes of opaque fields only. In particular, a TPM key object
// must never be opened in order to run a fresh-identity migration.
func windowsFormat(data []byte) string {
	return windowsEnvelope(data, false)
}

func windowsEnvelope(data []byte, requireProfile bool) string {
	if len(data) == 0 || len(data) > maxWinState {
		return ""
	}
	d := json.NewDecoder(bytes.NewReader(data))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return ""
	}
	fields := map[string]bool{}
	for d.More() {
		key, e := d.Token()
		name, ok := key.(string)
		if e != nil || !ok || name == "" || len(name) > 1024 || len(fields) >= 4096 {
			return ""
		}
		if _, seen := fields[name]; seen {
			return ""
		}
		if name == "key" {
			if t, e := d.Token(); e != nil || t != json.Delim('{') {
				return ""
			}
			keys := map[string]bool{}
			for d.More() {
				part, e := d.Token()
				k, ok := part.(string)
				var value opaque
				if e != nil || !ok || k != "Private" && k != "Public" || keys[k] || d.Decode(&value) != nil || !bool(value) {
					return ""
				}
				keys[k] = true
			}
			if t, e := d.Token(); e != nil || t != json.Delim('}') || len(keys) != 2 {
				return ""
			}
			fields[name] = true
		} else {
			var value opaque
			if d.Decode(&value) != nil {
				return ""
			}
			fields[name] = bool(value)
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return ""
	}
	if _, e := d.Token(); e != io.EOF {
		return ""
	}
	if len(fields) == 3 && fields["key"] && fields["nonce"] && fields["data"] {
		return "tpm"
	}
	for _, k := range []string{"key", "nonce", "data"} {
		if _, ok := fields[k]; ok {
			return ""
		}
	}
	if fields["_machinekey"] {
		// For an unsealed store check the presence of an unattended
		// profile before stopping the service. Do not decode its values.
		// The TPM provider alone can check the inner entries after opening.
		if requireProfile {
			if !fields["_profiles"] || !fields["server-mode-start-key"] {
				return ""
			}
			for k, present := range fields {
				if present && strings.HasPrefix(k, "profile-") && len(k) > len("profile-") {
					return "file"
				}
			}
			return ""
		}
		return "file"
	}
	return ""
}

type winUnit struct {
	full, automatic, running bool
	layout, instance         string
	owner                    windowsfull.Installation
}

func (u winUnit) valid() bool {
	return digest.MatchString(u.layout) && (u.running && runID.MatchString(u.instance) || !u.running && u.instance == "")
}

type winChange int

const (
	stopCore winChange = iota
	stageCore
	startCore
	commitCore
	originalCore
)

// No executable names, image commands, services, credentials or network
// settings are selectable by the caller. Mocks implement the same finite
// transitions as the SCM adapter.
type winHost interface {
	clock() (stamp, error)
	guard(context.Context) error
	kit(context.Context, bool) (measurement, daemon string, err error)
	original(context.Context) (version, measurement string, err error)
	profile(context.Context, bool) error
	store(context.Context) ([]byte, error)
	sharedStore(context.Context) ([]byte, error)
	canReplaceMissing(context.Context) error
	replaceMissing(context.Context, []byte) error
	unit(context.Context) (winUnit, error)
	observe(context.Context, winUnit, bool) (identity, string, error)
	change(context.Context, winUnit, winChange, bool) (winUnit, error)
}

type winMachine struct {
	host     winHost
	vault    winVault
	kit      string
	preserve bool
	daemon   string
}

func (m *winMachine) now() (stamp, error)      { return m.host.clock() }
func (m *winMachine) save(t transaction) error { return m.vault.save(winRecord{t, m.kit}) }

func (m *winMachine) approved(ctx context.Context) error {
	if err := m.host.guard(ctx); err != nil {
		return errWinGuard
	}
	kit, daemon, err := m.host.kit(ctx, m.preserve)
	if err != nil || !digest.MatchString(kit) || m.kit != "" && kit != m.kit ||
		m.preserve && !digest.MatchString(daemon) || !m.preserve && daemon != "" ||
		m.daemon != "" && daemon != m.daemon {
		return errKit
	}
	m.kit, m.daemon = kit, daemon
	return ctx.Err()
}

func (m *winMachine) state(ctx context.Context) ([]byte, error) {
	if m.preserve {
		return m.host.sharedStore(ctx)
	}
	return m.host.store(ctx)
}

func (m *winMachine) observe(ctx context.Context, u winUnit) (identity, string, error) {
	id, v, err := m.host.observe(ctx, u, m.preserve)
	if !m.preserve {
		id.Addresses = ""
		id.Device = ""
	}
	return id, v, err
}

func (m *winMachine) preflight(ctx context.Context) (baseline, error) {
	if err := m.approved(ctx); err != nil {
		return baseline{}, err
	}
	if err := m.vault.onlyHandoff(""); err != nil {
		return baseline{}, err
	}
	if !m.preserve && m.host.profile(ctx, false) != nil {
		return baseline{}, errProfile
	}
	u, err := m.host.unit(ctx)
	if err != nil || !u.valid() || u.full || !u.running {
		return baseline{}, errNative
	}
	v, measure, err := m.host.original(ctx)
	if err != nil || !nativeVersion(v) || !digest.MatchString(measure) {
		return baseline{}, errVersion
	}
	b, err := m.state(ctx)
	defer clear(b)
	if err != nil || windowsEnvelope(b, m.preserve) == "" {
		return baseline{}, errStore
	}
	id, live, err := m.observe(ctx, u)
	if err != nil || v != live || !digest.MatchString(id.Node) || !digest.MatchString(id.Network) || id.Policy.SSH {
		return baseline{}, errIdentity
	}
	if after, err := m.host.unit(ctx); err != nil || after != u || ctx.Err() != nil {
		return baseline{}, errNative
	}
	original := baseline{Identity: id, Version: v, Enabled: u.automatic, Invocation: u.instance, Installation: hash([]byte(u.layout + measure)), Daemon: m.daemon}
	if !original.validMode(m.preserve) {
		return baseline{}, errPreserve
	}
	return original, nil
}

func (m *winMachine) checked(ctx context.Context, t transaction) (winUnit, error) {
	u, err := m.host.unit(ctx)
	if err != nil || !u.valid() {
		return winUnit{}, errNative
	}
	v, measure, err := m.host.original(ctx)
	if err != nil || v != t.Original.Version || !digest.MatchString(measure) || hash([]byte(u.layout+measure)) != t.Original.Installation {
		return winUnit{}, errNative
	}
	return u, ctx.Err()
}

func (m *winMachine) backup(ctx context.Context, t transaction, stopped bool) (string, error) {
	u, err := m.checked(ctx, t)
	if err != nil || u.full || u.running == stopped || u.automatic != t.Original.Enabled || !stopped && u.instance != t.Original.Invocation {
		return "", errNative
	}
	b, err := m.state(ctx)
	defer clear(b)
	format := windowsEnvelope(b, m.preserve)
	if err != nil || format == "" {
		return "", errStore
	}
	if stopped {
		before, err := m.backupData(t, false)
		defer clear(before)
		if err != nil || windowsFormat(before) != format {
			return "", errBackup
		}
	}
	if ctx.Err() != nil || m.vault.sealed(winBackupName(t.ID, stopped), b, false) != nil {
		return "", errBackup
	}
	if after, err := m.host.unit(ctx); err != nil || after != u {
		return "", errNative
	}
	return hash(b), ctx.Err()
}

func (m *winMachine) backupData(t transaction, stopped bool) ([]byte, error) {
	want := t.Before
	if stopped {
		want = t.Stopped
	}
	b, err := m.vault.unseal(winBackupName(t.ID, stopped), maxWinState)
	if err != nil || !digest.MatchString(want) || hash(b) != want || windowsFormat(b) == "" {
		clear(b)
		return nil, errBackup
	}
	return b, nil
}

type originalStoreCheck uint8

const (
	requireFrozen originalStoreCheck = iota
	checkRecovery
	restoreStopped
	beforeTransfer
)

func (m *winMachine) frozen(ctx context.Context, t transaction, check originalStoreCheck) error {
	before, err := m.backupData(t, false)
	defer clear(before)
	if err != nil {
		return err
	}
	after, err := m.backupData(t, true)
	defer clear(after)
	if err != nil || windowsFormat(after) != windowsFormat(before) {
		return errBackup
	}
	current, err := m.state(ctx)
	defer clear(current)
	if t.preserves() {
		if !m.preserve || err != nil || windowsFormat(current) != windowsFormat(after) {
			return errStore
		}
		if check == beforeTransfer {
			if !bytes.Equal(current, after) || m.vault.onlyHandoff("") != nil {
				return errStore
			}
			return ctx.Err()
		}
		return m.vault.verifiedWrite(t, windowsFormat(after), current, check)
	}
	if errors.Is(err, os.ErrNotExist) && check == checkRecovery {
		return m.host.canReplaceMissing(ctx)
	}
	if errors.Is(err, os.ErrNotExist) && check == restoreStopped {
		// Only a stopped original may be reconstructed. Never replace an
		// existing file, even if it is unreadable or appears to be corrupted.
		if m.host.replaceMissing(ctx, after) != nil {
			return errBackup
		}
		current, err = m.host.store(ctx)
		defer clear(current)
	}
	if err != nil || !bytes.Equal(after, current) {
		return errStore
	}
	return ctx.Err()
}

func (m *winMachine) stopOriginal(ctx context.Context, t transaction) error {
	u, err := m.checked(ctx, t)
	if err != nil || u.full || u.automatic != t.Original.Enabled || !u.running || u.instance != t.Original.Invocation {
		return errNative
	}
	b, err := m.backupData(t, false)
	clear(b)
	if err != nil {
		return err
	}
	if m.host.guard(ctx) != nil {
		return errWinGuard
	}
	if err := checkTrial(ctx, m, t); err != nil {
		return err
	}
	_, err = m.host.change(ctx, u, stopCore, u.automatic)
	return err
}

func (m *winMachine) startFull(ctx context.Context, t transaction) (string, error) {
	u, err := m.checked(ctx, t)
	if err != nil || u.full || u.running || u.automatic != t.Original.Enabled {
		return "", errNative
	}
	if err := m.approved(ctx); err != nil {
		return "", err
	}
	if err := m.frozen(ctx, t, beforeTransfer); err != nil {
		return "", err
	}
	if !t.preserves() && m.host.profile(ctx, true) != nil {
		return "", errProfile
	}
	if err := checkTrial(ctx, m, t); err != nil {
		return "", err
	}
	staged, err := m.host.change(ctx, u, stageCore, false)
	if err != nil || !staged.full || staged.running || staged.automatic {
		return "", errNative
	}
	if t.preserves() {
		if err := m.frozen(ctx, t, beforeTransfer); err != nil {
			return "", err
		}
		b, err := m.backupData(t, true)
		defer clear(b)
		if err != nil || m.vault.armHandoff(t, windowsFormat(b)) != nil {
			return "", errStore
		}
	}
	if err := checkTrial(ctx, m, t); err != nil {
		return "", err
	}
	started, err := m.host.change(ctx, staged, startCore, false)
	if err != nil || !started.valid() || !started.full || !started.running || started.automatic {
		return "", errNative
	}
	return started.instance, nil
}

func (m *winMachine) inspect(ctx context.Context, t transaction) (identity, error) {
	u, err := m.host.unit(ctx)
	expectAuto := t.Phase == committed && t.Original.Enabled
	if err != nil || !u.valid() || !u.full || !u.running || u.automatic != expectAuto || u.instance != t.Invocation {
		return identity{}, errNative
	}
	id, _, observation := m.observe(ctx, u)
	if t.preserves() && observation == nil {
		if err := m.currentWrite(ctx, t); err != nil {
			return identity{}, err
		}
	}
	if after, e := m.host.unit(ctx); e != nil || after != u || ctx.Err() != nil {
		return identity{}, errNative
	}
	return id, observation
}

func (m *winMachine) enableFull(ctx context.Context, t transaction) error {
	if err := m.approved(ctx); err != nil {
		return err
	}
	u, err := m.checked(ctx, t)
	if err != nil || !u.full || !u.running || u.instance != t.Invocation || u.automatic {
		return errNative
	}
	if err := m.frozen(ctx, t, requireFrozen); err != nil {
		return err
	}
	if err := checkTrial(ctx, m, t); err != nil {
		return err
	}
	_, err = m.host.change(ctx, u, commitCore, t.Original.Enabled)
	return err
}

func (m *winMachine) prepareRevert(ctx context.Context, t transaction) error {
	if m.host.guard(ctx) != nil {
		return errWinGuard
	}
	u, err := m.checked(ctx, t)
	if err != nil || !u.full || u.automatic != t.Original.Enabled {
		return errNative
	}
	return m.frozen(ctx, t, requireFrozen)
}

func (m *winMachine) restore(ctx context.Context, t transaction) error {
	u, err := m.checked(ctx, t)
	if err != nil {
		return err
	}
	if u.full {
		if t.Stopped == "" {
			return errBackup
		}
		if u.running {
			// An unusable rollback must not also take down the only running
			// client. Verify again after stopping, before any write or switch.
			if err := m.frozen(ctx, t, checkRecovery); err != nil {
				return err
			}
			u, err = m.host.change(ctx, u, stopCore, u.automatic)
			if err != nil || u.running {
				return errNative
			}
		}
		if err := m.frozen(ctx, t, restoreStopped); err != nil {
			return err
		}
		// Changing the image can immediately restore stock auto-start. If
		// Windows reboots here, the original can run and advance the file
		// before recovery reopens the journal. Retire the writer first.
		if t.preserves() && m.vault.closeHandoff(t) != nil {
			return errStore
		}
		u, err = m.host.change(ctx, u, originalCore, t.Original.Enabled)
		if err != nil {
			return errNative
		}
	}
	if u.full || u.automatic != t.Original.Enabled {
		return errNative
	}
	if !u.running {
		if t.Stopped != "" {
			if err := m.frozen(ctx, t, restoreStopped); err != nil {
				return err
			}
		} else {
			// A crash before the stopped backup can leave a legitimate final
			// write. No candidate could have been selected at this phase.
			before, err := m.backupData(t, false)
			defer clear(before)
			if err != nil {
				return err
			}
			cur, e := m.state(ctx)
			defer clear(cur)
			if e != nil || windowsEnvelope(cur, t.preserves()) != windowsFormat(before) {
				return errStore
			}
		}
		if t.preserves() && t.Stopped != "" && m.vault.closeHandoff(t) != nil {
			return errStore
		}
		u, err = m.host.change(ctx, u, startCore, u.automatic)
		if err != nil {
			return errNative
		}
	}
	if !u.valid() || !u.running || u.full || u.automatic != t.Original.Enabled {
		return errNative
	}
	if t.preserves() && m.vault.onlyHandoff("") != nil {
		return errStore
	}
	id, v, err := m.observe(ctx, u)
	if errors.Is(err, errWinOriginalTimeout) {
		return errWinOriginalTimeout
	}
	if err != nil || v != t.Original.Version || id != t.Original.Identity {
		return errIdentity
	}
	if final, err := m.checked(ctx, t); err != nil || final != u || ctx.Err() != nil {
		return errNative
	}
	return nil
}
