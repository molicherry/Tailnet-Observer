package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type nativeWindows struct {
	paths windowsfull.TrialPaths
	vault winVault
	key   ed25519.PublicKey
	pins  *windowsfull.TrialLock
}

func (h nativeWindows) clock() (stamp, error) {
	// First field of SYSTEM_BOOT_ENVIRONMENT_INFORMATION is BootIdentifier.
	// No wall-time-derived or static fallback if the OS cannot provide it.
	var info [64]byte
	var n uint32
	if windows.NtQuerySystemInformation(windows.SystemBootEnvironmentInformation, unsafe.Pointer(&info[0]), uint32(len(info)), &n) != nil ||
		n < 16 || n > uint32(len(info)) || bytes.Equal(info[:16], make([]byte, 16)) {
		return stamp{}, errExpired
	}
	s := stamp{Boot: hash(info[:16]), Uptime: windows.DurationSinceBoot(), UTC: time.Now().UTC().Unix()}
	if !s.valid() {
		return stamp{}, errExpired
	}
	return s, nil
}

func (h nativeWindows) kit(ctx context.Context, preserve bool) (string, string, error) {
	if preserve {
		return h.pins.VerifyPreservedTrial(ctx, h.paths, h.key)
	}
	kit, err := h.pins.VerifyTrial(ctx, h.paths, h.key)
	return kit, "", err
}

func (h nativeWindows) sharedStore(ctx context.Context) ([]byte, error) {
	if h.vault.access.checkDirectory(ctx, filepath.Dir(h.paths.OriginalState), true) != nil {
		return nil, errStore
	}
	f, err := h.paths.SharedStateFile(ctx)
	if err != nil {
		return nil, errStore
	}
	valid := h.vault.access.stateFile(windows.Handle(f.Fd()))
	data, err := readWinBounded(f, maxWinState)
	sealed, e := encryptedStatePolicy(ctx)
	if err != nil || e != nil || !valid || !matchesPolicy(windowsEnvelope(data, true), sealed) {
		clear(data)
		return nil, errStore
	}
	return data, ctx.Err()
}

func matchesPolicy(kind string, sealed bool) bool {
	return kind == "file" && !sealed || kind == "tpm" && sealed
}

// Mirror the fixed upstream machine policy lookup order. Reject an
// unreadable policy rather than letting a provider migration decide.
func encryptedStatePolicy(ctx context.Context) (bool, error) {
	for _, path := range []string{`SOFTWARE\Policies\Tailscale`, `SOFTWARE\Tailscale IPN`} {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, errStore
		}
		value, _, err := k.GetIntegerValue("EncryptState")
		if k.Close() != nil {
			return false, errStore
		}
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		return value != 0, err
	}
	return false, ctx.Err()
}

func (h nativeWindows) original(ctx context.Context) (string, string, error) {
	if err := h.pins.PinOriginal(ctx, h.paths); err != nil {
		return "", "", errNative
	}
	return h.paths.VerifyOriginal(ctx)
}

func (h nativeWindows) run(ctx context.Context, cmd command) (t transaction, err error) {
	h.pins = new(windowsfull.TrialLock)
	defer func() {
		if h.pins.Close() != nil {
			err = errors.Join(err, errNative)
		}
	}()
	return winAction(ctx, h, h.vault, cmd)
}

func (h nativeWindows) profile(ctx context.Context, prepare bool) error {
	for _, dir := range []string{h.paths.ProfileRoot, h.paths.Profile} {
		if !prepare && windowsfull.TrialLocation(ctx, dir, true) == "missing" {
			continue
		}
		if err := h.vault.access.directory(ctx, dir, prepare); err != nil {
			return errProfile
		}
	}
	if !prepare && windowsfull.TrialLocation(ctx, h.paths.Profile, true) == "missing" {
		return nil
	}
	entries, err := os.ReadDir(h.paths.Profile)
	if err != nil || len(entries) != 0 {
		return errProfile
	}
	return ctx.Err()
}

func (h nativeWindows) store(ctx context.Context) ([]byte, error) {
	if windowsfull.TrialLocation(ctx, filepath.Dir(h.paths.OriginalState), true) != "present" {
		return nil, errStore
	}
	if windowsfull.TrialLocation(ctx, h.paths.OriginalState, false) == "missing" {
		return nil, os.ErrNotExist
	}
	f, err := h.paths.OriginalFile(ctx)
	if err != nil {
		return nil, errStore
	}
	return readWinBounded(f, maxWinState)
}

func (h nativeWindows) canReplaceMissing(ctx context.Context) error {
	if windowsfull.TrialLocation(ctx, h.paths.OriginalState, false) != "missing" ||
		h.vault.access.directory(ctx, filepath.Dir(h.paths.OriginalState), false) != nil {
		return errStore
	}
	return ctx.Err()
}

func (h nativeWindows) replaceMissing(ctx context.Context, b []byte) error {
	if windowsFormat(b) == "" || h.canReplaceMissing(ctx) != nil {
		return errStore
	}
	original := winVault{dir: filepath.Dir(h.paths.OriginalState), access: h.vault.access}
	u, err := h.unit(ctx)
	if err != nil || u.running || ctx.Err() != nil {
		return errNative
	}
	// CREATE_NEW + rename without REPLACE_EXISTING. A concurrent new state
	// always wins. Never copy either snapshot into the candidate profile.
	return original.write("server-state.conf", b, false)
}

func withService(ctx context.Context, name string, rights uint32, fn func(*mgr.Service) error) (err error) {
	if name != "Tailscale" && name != windowsfull.RecoveryService || ctx.Err() != nil {
		return errNative
	}
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return errNative
	}
	defer func() {
		if windows.CloseServiceHandle(m) != nil {
			err = errNative
		}
	}()
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return errNative
	}
	handle, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG|rights)
	if err != nil {
		return errNative
	}
	s := mgr.Service{Name: name, Handle: handle}
	defer func() {
		if s.Close() != nil {
			err = errNative
		}
	}()
	return fn(&s)
}

func fixedUnit(p windowsfull.TrialPaths, c mgr.Config) (winUnit, error) {
	u := winUnit{}
	if c.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS || !strings.EqualFold(c.ServiceStartName, "LocalSystem") ||
		c.DelayedAutoStart || c.StartType != windows.SERVICE_DEMAND_START && c.StartType != windows.SERVICE_AUTO_START || c.Password != "" {
		return u, errNative
	}
	switch {
	case c.DisplayName == "Tailscale" && strings.EqualFold(c.BinaryPathName, `"`+p.Core(false)+`"`):
	case c.DisplayName == windowsfull.TrialName && strings.EqualFold(c.BinaryPathName, `"`+p.Core(true)+`"`):
		u.full = true
	default:
		return u, errNative
	}
	u.automatic = c.StartType == windows.SERVICE_AUTO_START
	// Detect a change to any other manager-reported setting. The journal
	// only receives the digest, never custom configuration or commands.
	c.StartType, c.BinaryPathName, c.DisplayName = 0, "", ""
	data, err := json.Marshal(c)
	if err != nil {
		return winUnit{}, errNative
	}
	u.layout = hash(data)
	return u, nil
}

func (h nativeWindows) sample(ctx context.Context, s *mgr.Service) (winUnit, error) {
	if ctx.Err() != nil {
		return winUnit{}, errNative
	}
	c, err := s.Config()
	if err != nil {
		return winUnit{}, errNative
	}
	u, err := fixedUnit(h.paths, c)
	if err != nil {
		return winUnit{}, err
	}
	st, err := s.Query()
	if err != nil || st.State != svc.Running && st.State != svc.Stopped || st.State == svc.Running && st.ProcessId == 0 || st.State == svc.Stopped && st.ProcessId != 0 {
		return winUnit{}, errNative
	}
	u.running = st.State == svc.Running
	u.owner, u.instance, err = h.paths.Processes(ctx, st.ProcessId, u.full)
	if err != nil || !u.valid() {
		return winUnit{}, errNative
	}
	after, e := s.Query()
	if e != nil || after.State != st.State || after.ProcessId != st.ProcessId || ctx.Err() != nil {
		return winUnit{}, errNative
	}
	return u, nil
}

func (h nativeWindows) unit(ctx context.Context) (u winUnit, err error) {
	err = withService(ctx, "Tailscale", 0, func(s *mgr.Service) error {
		var e error
		u, e = h.sample(ctx, s)
		return e
	})
	return u, err
}

func targetUnit(u winUnit, operation winChange, auto bool) (winUnit, uint32, error) {
	if !u.valid() {
		return winUnit{}, 0, errNative
	}
	rights := uint32(windows.SERVICE_CHANGE_CONFIG)
	switch operation {
	case stopCore:
		if !u.running || auto != u.automatic {
			return winUnit{}, 0, errNative
		}
		u.running = false
		rights = windows.SERVICE_STOP
	case startCore:
		if u.running || auto != u.automatic || u.full && auto {
			return winUnit{}, 0, errNative
		}
		u.running = true
		rights = windows.SERVICE_START
	case stageCore:
		if u.running || u.full || auto {
			return winUnit{}, 0, errNative
		}
		u.full, u.automatic = true, false
	case originalCore:
		if u.running || !u.full {
			return winUnit{}, 0, errNative
		}
		u.full, u.automatic = false, auto
	case commitCore:
		if !u.full || !u.running || u.automatic {
			return winUnit{}, 0, errNative
		}
		u.automatic = auto
	default:
		return winUnit{}, 0, errNative
	}
	return u, rights, nil
}

func (h nativeWindows) change(ctx context.Context, u winUnit, operation winChange, auto bool) (out winUnit, err error) {
	target, rights, err := targetUnit(u, operation, auto)
	if err != nil {
		return winUnit{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = withService(ctx, "Tailscale", rights, func(s *mgr.Service) error {
		current, e := h.sample(ctx, s)
		if e != nil || current != u || ctx.Err() != nil {
			return errNative
		}
		switch operation {
		case stopCore:
			if _, e := s.Control(svc.Stop); e != nil {
				return errNative
			}
		case startCore:
			if s.Start() != nil {
				return errNative
			}
		default:
			var image, name *uint16
			if operation != commitCore {
				display := "Tailscale"
				if target.full {
					display = windowsfull.TrialName
				}
				image, e = windows.UTF16PtrFromString(`"` + h.paths.Core(target.full) + `"`)
				if e != nil {
					return errNative
				}
				name, e = windows.UTF16PtrFromString(display)
				if e != nil {
					return errNative
				}
			}
			start := uint32(windows.SERVICE_DEMAND_START)
			if target.automatic {
				start = windows.SERVICE_AUTO_START
			}
			if u.automatic != target.automatic || u.full != target.full {
				if windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, start, windows.SERVICE_NO_CHANGE, image, nil, nil, nil, nil, nil, name) != nil {
					return errNative
				}
			}
		}
		poll := time.NewTicker(250 * time.Millisecond)
		defer poll.Stop()
		for {
			unit, e := h.sample(ctx, s)
			if e == nil {
				if unit.layout != target.layout || unit.full != target.full || unit.automatic != target.automatic {
					return errNative
				}
				if unit.running == target.running {
					if operation == commitCore && unit.instance != u.instance {
						return errNative
					}
					out = unit
					return nil
				}
			}
			select {
			case <-ctx.Done():
				return errNative
			case <-poll.C:
			}
		}
	})
	return out, err
}

func reliableRecovery(config mgr.Config, actions []mgr.RecoveryAction, path string) bool {
	if config.StartType != windows.SERVICE_AUTO_START || config.DelayedAutoStart || config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS ||
		!strings.EqualFold(config.ServiceStartName, "LocalSystem") || !strings.EqualFold(config.BinaryPathName, `"`+path+`" windows guard`) || len(actions) == 0 || len(config.Dependencies) > 0 {
		return false
	}
	for _, action := range actions {
		if action.Type != mgr.ServiceRestart || action.Delay < 0 || action.Delay > 30*time.Second {
			return false
		}
	}
	return true
}

func (h nativeWindows) guardInstance(ctx context.Context) (instance string, err error) {
	err = withService(ctx, windowsfull.RecoveryService, 0, func(s *mgr.Service) error {
		config, e1 := s.Config()
		st, e2 := s.Query()
		actions, e3 := s.RecoveryActions()
		restart, e4 := s.RecoveryActionsOnNonCrashFailures()
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || !restart || st.State != svc.Running || !reliableRecovery(config, actions, h.paths.Recovery) {
			return errWinGuard
		}
		var e error
		instance, e = h.paths.RecoveryInstance(ctx, st.ProcessId)
		if e != nil {
			return errWinGuard
		}
		return nil
	})
	if err != nil {
		return "", errWinGuard
	}
	return instance, nil
}
