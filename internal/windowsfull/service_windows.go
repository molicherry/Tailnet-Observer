package windowsfull

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// ServiceSnapshot is local SCM evidence only. Service state is distinct from
// network membership, activity, driver validation and collector registration.
type ServiceSnapshot struct {
	State    string `json:"state"`
	Location string `json:"location"`
	Startup  string `json:"startup"`
}

// This describes SCM configuration only. It does not imply that a user
// has enabled unattended access or that a login will survive a reboot.
func serviceStartup(cfg *mgr.Config) string {
	if cfg == nil {
		return "unknown"
	}
	switch cfg.StartType {
	case windows.SERVICE_AUTO_START:
		if cfg.DelayedAutoStart {
			return "delayed"
		}
		return "automatic"
	case windows.SERVICE_DEMAND_START:
		return "manual"
	case windows.SERVICE_DISABLED:
		return "disabled"
	}
	return "unknown"
}

func location(binary, dir string) string {
	args, err := windows.DecomposeCommandLine(binary)
	if err != nil || len(args) == 0 || !filepath.IsAbs(args[0]) || !filepath.IsAbs(dir) {
		return "unknown"
	}
	path := args[0]
	if !strings.EqualFold(filepath.Clean(path), filepath.Join(dir, "tailscaled.exe")) {
		return "separate"
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.EqualFold(real, path) {
		return "unknown"
	}
	return "adjacent"
}

// Open just the existing SCM and service with read access. Never relaunch,
// install or switch the upstream daemon in response to a dashboard refresh.
func LocalService(ctx context.Context) (ServiceSnapshot, error) {
	return inspectService(ctx, nil, "")
}

func inspectService(ctx context.Context, target *Installation, desktop string) (ServiceSnapshot, error) {
	r, err := readService(ctx)
	if err == nil && target != nil && r.State == "running" && (r.Location == "adjacent" || r.Location == "companion") && r.config != nil {
		*target = installed(ctx, *r.config, r.pid, desktop)
	}
	return r.ServiceSnapshot, errors.Join(err, ctx.Err())
}

// The raw configuration and PID never leave this package. Reading them
// does not confer permission to change the service.
type serviceReading struct {
	ServiceSnapshot
	config *mgr.Config
	pid    uint32
}

func readService(ctx context.Context) (out serviceReading, err error) {
	out.ServiceSnapshot = ServiceSnapshot{State: "unknown", Location: "unknown", Startup: "unknown"}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	m, openErr := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if openErr != nil {
		return out, nil
	}
	defer func() {
		if windows.CloseServiceHandle(m) != nil {
			err = errors.Join(err, errors.New("SCM close failed"))
		}
	}()
	name, convErr := windows.UTF16PtrFromString("Tailscale")
	if convErr != nil {
		return out, errors.New("invalid service name")
	}
	handle, openErr := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if errors.Is(openErr, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		out.State = "missing"
		return out, nil
	}
	if openErr != nil {
		return out, nil
	}
	s := mgr.Service{Name: "Tailscale", Handle: handle}
	defer func() {
		if s.Close() != nil {
			err = errors.Join(err, errors.New("service close failed"))
		}
	}()
	cfg, cfgErr := s.Config()
	if cfgErr == nil {
		out.config = &cfg
		out.Startup = serviceStartup(&cfg)
		if exe, exeErr := os.Executable(); exeErr == nil {
			core := coreDirectory(exe)
			out.Location = location(cfg.BinaryPathName, core)
			if out.Location == "adjacent" && !strings.EqualFold(core, filepath.Dir(exe)) {
				out.Location = "companion"
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if st, qerr := s.Query(); qerr == nil {
		switch st.State {
		case svc.Running:
			out.State = "running"
			out.pid = st.ProcessId
		case svc.Stopped:
			out.State = "stopped"
		case svc.Paused:
			out.State = "paused"
		case svc.StartPending, svc.StopPending, svc.PausePending, svc.ContinuePending:
			out.State = "changing"
		}
	}
	return out, ctx.Err()
}
