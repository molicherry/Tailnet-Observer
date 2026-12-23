package windowsfull

import (
	"context"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// RunningFullOwner binds a local API transport to the measured supervisor
// and child. Require automatic startup before handing over MSI ownership.
func (p TrialPaths) RunningFullOwner(ctx context.Context) (Installation, error) {
	first, err := readService(ctx)
	if err != nil || first.State != "running" || first.pid == 0 || first.config == nil ||
		first.config.StartType != windows.SERVICE_AUTO_START || !p.RunningFull(ctx) {
		return Installation{}, errTrial
	}
	owner, _, err := p.Processes(ctx, first.pid, true)
	last, e := readService(ctx)
	if err != nil || e != nil || last.pid != first.pid || last.State != "running" || last.config == nil ||
		last.config.StartType != first.config.StartType || last.config.BinaryPathName != first.config.BinaryPathName || ctx.Err() != nil {
		return Installation{}, errTrial
	}
	return owner, nil
}

// RunningFull only attests the current process location. A record, business
// confirmation and independent release verification are separate facts.
func (p TrialPaths) RunningFull(ctx context.Context) bool {
	current, err := readService(ctx)
	if err != nil || current.State != "running" || current.config == nil || current.pid == 0 {
		return false
	}
	config := current.config
	if config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS || !strings.EqualFold(config.ServiceStartName, "LocalSystem") ||
		config.DisplayName != TrialName || !strings.EqualFold(config.BinaryPathName, "\""+p.Core(true)+"\"") {
		return false
	}
	if _, _, err := p.Processes(ctx, current.pid, true); err != nil {
		return false
	}
	last, err := readService(ctx)
	return err == nil && ctx.Err() == nil && last.pid == current.pid && last.State == "running" && last.config != nil &&
		last.config.BinaryPathName == config.BinaryPathName && last.config.DisplayName == config.DisplayName
}

// RecoveryActivity never requests SERVICE_START, STOP or CHANGE_CONFIG.
func (p TrialPaths) RecoveryActivity(ctx context.Context) (out string) {
	if ctx.Err() != nil {
		return "unknown"
	}
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "unknown"
	}
	defer func() {
		if windows.CloseServiceHandle(m) != nil {
			out = "unknown"
		}
	}()
	n, err := windows.UTF16PtrFromString(RecoveryService)
	if err != nil {
		return "unknown"
	}
	h, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "unknown"
	}
	s := mgr.Service{Name: RecoveryService, Handle: h}
	defer func() {
		if s.Close() != nil {
			out = "unknown"
		}
	}()
	first, err := s.Query()
	if err != nil || ctx.Err() != nil {
		return "unknown"
	}
	if first.State == svc.Stopped {
		return "stopped"
	}
	if first.State != svc.Running {
		return "unknown"
	}
	if _, err := p.RecoveryInstance(ctx, first.ProcessId); err != nil {
		return "unknown"
	}
	last, err := s.Query()
	if err != nil || last.State != svc.Running || last.ProcessId != first.ProcessId || ctx.Err() != nil {
		return "unknown"
	}
	return "running"
}
