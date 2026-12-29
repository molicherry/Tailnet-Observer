//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

var errOwnerRestart = errors.New("could not verify the restored Full service")

// Keep only the configuration captured under the existing wizard and payload
// locks. An open SCM service handle across MSI removal would block deletion.
type rollbackService struct {
	proof  ownershipEvidence
	before mgr.Config
}

type rollbackTarget interface {
	Config() (mgr.Config, error)
	Query() (svc.Status, error)
	Start(...string) error
}

func withRollbackTarget(ctx context.Context, start bool, use func(rollbackTarget) error) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	manager, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		return errOwnership
	}
	defer func() { err = errors.Join(err, windows.CloseServiceHandle(manager)) }()
	name, e := windows.UTF16PtrFromString("Tailscale")
	if e != nil {
		return errOwnership
	}
	access := uint32(windows.SERVICE_QUERY_STATUS | windows.SERVICE_QUERY_CONFIG)
	if start {
		access |= windows.SERVICE_START
	}
	h, e := windows.OpenService(manager, name, access)
	if e != nil {
		return errOwnership
	}
	s := &mgr.Service{Name: "Tailscale", Handle: h}
	defer func() { err = errors.Join(err, s.Close()) }()
	return use(s)
}

func restartableFull(config mgr.Config, p windowsfull.TrialPaths) bool {
	return p.FullDir != "" && config.ServiceType == windows.SERVICE_WIN32_OWN_PROCESS &&
		config.StartType == windows.SERVICE_AUTO_START && !config.DelayedAutoStart &&
		config.DisplayName == windowsfull.TrialName && strings.EqualFold(config.ServiceStartName, "LocalSystem") &&
		strings.EqualFold(config.BinaryPathName, "\""+p.Core(true)+"\"")
}

func sameFullConfig(a, b mgr.Config) bool {
	return a.ServiceType == b.ServiceType && a.StartType == b.StartType && a.ErrorControl == b.ErrorControl &&
		a.BinaryPathName == b.BinaryPathName && a.LoadOrderGroup == b.LoadOrderGroup && a.TagId == b.TagId &&
		slices.Equal(a.Dependencies, b.Dependencies) && a.ServiceStartName == b.ServiceStartName &&
		a.DisplayName == b.DisplayName && a.SidType == b.SidType && a.DelayedAutoStart == b.DelayedAutoStart
}

func (r *rollbackService) capture(ctx context.Context) error {
	if err := r.proof.beforeRemoval(ctx); err != nil {
		return err
	}
	return withRollbackTarget(ctx, false, func(s rollbackTarget) error {
		config, err := s.Config()
		status, queryErr := s.Query()
		if err != nil || queryErr != nil || status.State != svc.Running || status.ProcessId == 0 ||
			!restartableFull(config, r.proof.host.paths) {
			return errOwnership
		}
		owner, _, err := r.proof.host.paths.Processes(ctx, status.ProcessId, true)
		if err != nil || owner != r.proof.owner {
			return errIdentity
		}
		if err := checkOwnershipReboot(ctx); err != nil {
			return err
		}
		r.before = config
		return ctx.Err()
	})
}

// Only called after a positively acknowledged rollback. Never recreate or
// retarget the service, touch an existing process or use a remembered path
// to launch a daemon. Reconciliation separately checks the live identity.
func (r *rollbackService) resume(ctx context.Context) error {
	p := r.proof.host.paths
	if err := stockRegistered(ctx, p, r.proof.run.version); err != nil {
		return err
	}
	if err := r.proof.unchangedStore(ctx); err != nil {
		return err
	}
	err := withRollbackTarget(ctx, true, func(s rollbackTarget) error {
		return resumeStoppedFull(ctx, s, p, r.before, func(c context.Context) error {
			_, _, e := p.Processes(c, 0, true)
			return e
		})
	})
	if err != nil {
		return errors.Join(errOwnerRestart, err)
	}
	return nil
}

func resumeStoppedFull(ctx context.Context, s rollbackTarget, paths windowsfull.TrialPaths, before mgr.Config, idle func(context.Context) error) error {
	if !restartableFull(before, paths) {
		return errOwnerRestart
	}
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		config, err := s.Config()
		status, queryErr := s.Query()
		if err != nil || queryErr != nil || !sameFullConfig(before, config) {
			return errOwnerRestart
		}
		switch status.State {
		case svc.StartPending, svc.Running:
			return ctx.Err()
		case svc.Stopped:
			if status.ProcessId != 0 {
				return errOwnerRestart
			}
		default:
			return errOwnerRestart
		}
		if attempt == 0 && idle(ctx) != nil {
			return errOwnerRestart
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return errOwnerRestart
	}
	return nil
}
