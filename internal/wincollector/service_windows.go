package wincollector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	displayName = "Tailnet Observer Background Collector"
	queryAccess = windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS
)

func expectedPath() string {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, 0)
	if err != nil || !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, windowsfull.DesktopDirectory, "observer-agent-full.exe")
}

func matches(cfg mgr.Config, agent string) bool {
	return filepath.IsAbs(agent) && cfg.ServiceType == windows.SERVICE_WIN32_OWN_PROCESS &&
		(cfg.StartType == mgr.StartAutomatic || cfg.StartType == mgr.StartDisabled) &&
		strings.EqualFold(cfg.BinaryPathName, syscall.EscapeArg(agent)+" full-service run") &&
		cfg.DisplayName == displayName && strings.EqualFold(cfg.ServiceStartName, account) &&
		len(cfg.Dependencies) == 0 && cfg.LoadOrderGroup == "" && cfg.ErrorControl == mgr.ErrorNormal
}

func openService(extra uint32) (*mgr.Service, error) {
	name, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		return nil, ErrSetup
	}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, ErrSetup
	}
	h, err := windows.OpenService(scm, name, queryAccess|extra)
	closeErr := windows.CloseServiceHandle(scm)
	if err != nil {
		return nil, errors.Join(err, closeErr)
	}
	s := &mgr.Service{Name: Name, Handle: h}
	if closeErr != nil {
		return nil, errors.Join(ErrSetup, s.Close())
	}
	return s, nil
}

func checked(s *mgr.Service) (mgr.Config, svc.Status, error) {
	c, e := s.Config()
	if e != nil || !matches(c, expectedPath()) {
		return mgr.Config{}, svc.Status{}, ErrSetup
	}
	st, e := s.Query()
	if e != nil {
		return mgr.Config{}, svc.Status{}, ErrSetup
	}
	return c, st, nil
}

// Inspect requires only read access to SCM and the public heartbeat.
// A lost query must never be mistaken for evidence that a service is absent.
func Inspect() (out View) {
	bad := View{State: Unavailable}
	s, err := openService(0)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return View{State: Absent}
	}
	if err != nil {
		return bad
	}
	defer func() {
		if s.Close() != nil {
			out = bad
		}
	}()
	cfg, st, err := checked(s)
	if err != nil {
		return bad
	}
	auto := cfg.StartType == mgr.StartAutomatic
	switch st.State {
	case svc.StartPending:
		return View{State: Starting, Automatic: auto}
	case svc.StopPending:
		return View{State: Stopping, Automatic: auto}
	case svc.Running, svc.Stopped:
	default:
		return bad
	}
	var p pulse
	if readRecord(healthKey, &p) != nil {
		return bad
	}
	return observed(p, st.ProcessId, st.State == svc.Running, auto, time.Now())
}

func administrator() (string, bool) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return "", false
	}
	path, ok := windowsfull.BackgroundImage()
	exe, err := os.Executable()
	return path, ok && err == nil && strings.EqualFold(path, exe)
}

func recoveries() []mgr.RecoveryAction {
	return []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 2 * time.Minute},
		{Type: mgr.NoAction},
	}
}

func waitFor(ctx context.Context, s *mgr.Service, state svc.State) error {
	for {
		if ctx.Err() != nil {
			return ErrSetup
		}
		st, err := s.Query()
		if err != nil {
			return ErrSetup
		}
		if st.State == state {
			return nil
		}
		if st.State != svc.StopPending && st.State != svc.StartPending && st.State != svc.Running {
			return ErrSetup
		}
		if delay(ctx, 200*time.Millisecond) != nil {
			return ErrSetup
		}
	}
}

func startService(ctx context.Context, s *mgr.Service) error {
	c, st, err := checked(s)
	if err != nil || c.StartType != mgr.StartAutomatic || ctx.Err() != nil {
		return ErrSetup
	}
	if st.State == svc.Running {
		return nil
	}
	if st.State != svc.Stopped || s.Start() != nil {
		return ErrSetup
	}
	return waitFor(ctx, s, svc.Running)
}
func stopService(ctx context.Context, s *mgr.Service) error {
	_, st, err := checked(s)
	if err != nil || ctx.Err() != nil {
		return ErrSetup
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State == svc.Running {
		if _, err = s.Control(svc.Stop); err != nil {
			return ErrSetup
		}
	} else if st.State != svc.StopPending {
		return ErrSetup
	}
	return waitFor(ctx, s, svc.Stopped)
}
func startup(s *mgr.Service, t uint32) error {
	if t != mgr.StartDisabled && t != mgr.StartAutomatic {
		return ErrSetup
	}
	if windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, t, windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, nil) != nil {
		return ErrSetup
	}
	return nil
}

// Install is called only after native confirmation and anonymous proof.
// Create disabled first. A crash midway cannot enable a partially provisioned
// writer. Cleanup never opens or deletes a service left by someone else.
func Install(ctx context.Context, b Binding) (err error) {
	exe, ok := administrator()
	if !ok || !b.Valid() || ctx.Err() != nil {
		return ErrSetup
	}
	scm, e := mgr.Connect()
	if e != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, scm.Disconnect()) }()
	s, e := scm.CreateService(Name, exe, mgr.Config{
		DisplayName: displayName, ServiceStartName: account, ServiceType: windows.SERVICE_WIN32_OWN_PROCESS,
		StartType: mgr.StartDisabled, ErrorControl: mgr.ErrorNormal,
		Description: "Reports approved Observer Full telemetry without a signed-in desktop. Does not manage the VPN.",
	}, "full-service", "run")
	if e != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	if _, _, e = checked(s); e != nil || ctx.Err() != nil || provision(b) != nil ||
		s.SetRecoveryActions(recoveries(), 86400) != nil || s.SetRecoveryActionsOnNonCrashFailures(false) != nil ||
		ctx.Err() != nil || startup(s, mgr.StartAutomatic) != nil {
		return errors.Join(ErrSetup, s.Delete())
	}
	// The unbound network may take minutes to appear. The service is running
	// when the supervisor is ready, not when a server approves a new identity.
	return startService(ctx, s)
}

func Manage(ctx context.Context, action string) (err error) {
	if _, ok := administrator(); !ok || ctx.Err() != nil {
		return ErrSetup
	}
	flags := uint32(windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_STOP)
	switch action {
	case "remove":
		flags |= windows.DELETE
	case "pause":
	case "resume":
		flags = windows.SERVICE_CHANGE_CONFIG | windows.SERVICE_START
	default:
		return ErrSetup
	}
	s, e := openService(flags)
	if e != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	_, st, e := checked(s)
	if e != nil || ctx.Err() != nil {
		return ErrSetup
	}
	if action == "resume" {
		var b Binding
		var p pulse
		if st.State != svc.Stopped || readRecord(baseKey, &b) != nil || !b.Valid() || readRecord(healthKey, &p) != nil ||
			p.Health.blocked() || startup(s, mgr.StartAutomatic) != nil {
			return ErrSetup
		}
		return startService(ctx, s)
	}
	if startup(s, mgr.StartDisabled) != nil || stopService(ctx, s) != nil {
		return ErrSetup
	}
	if action == "remove" {
		if ctx.Err() != nil || s.Delete() != nil {
			return ErrSetup
		}
	}
	return nil
}

// During a signed desktop exchange hold the exact SCM handle. Never enable
// a paused service, start a replacement service, or run an unverified image.
func WithUpdate(ctx context.Context, live string, verify func(context.Context, bool) bool, update func(Activate) error) (err error) {
	if update == nil || verify == nil || ctx.Err() != nil || !strings.EqualFold(live, filepath.Dir(expectedPath())) {
		return ErrSetup
	}
	s, e := openService(windows.SERVICE_START | windows.SERVICE_STOP)
	if errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return (updateGuard{stopped: func() bool { return Inspect().State == Absent }}).exchange(ctx, false, update)
	}
	if e != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, s.Close()) }()
	c, st, e := checked(s)
	if e != nil {
		return ErrSetup
	}
	running := st.State == svc.Running && c.StartType == mgr.StartAutomatic
	paused := st.State == svc.Stopped && c.StartType == mgr.StartDisabled
	if !running && !paused {
		// An automatic recovery may still be queued by SCM. Do not race it.
		return ErrInUse
	}
	g := updateGuard{
		stopped: func() bool {
			cfg, status, err := checked(s)
			return err == nil && cfg.StartType == c.StartType && status.State == svc.Stopped
		},
		stop:  func(c context.Context) error { return stopService(c, s) },
		start: func(c context.Context) error { return startService(c, s) },
		verify: func(c context.Context, old bool) bool {
			_, ok := windowsfull.BackgroundImage()
			return ok && verify(c, old)
		},
	}
	return g.exchange(ctx, running, update)
}
