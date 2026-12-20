package windowsfull

import (
	"context"
	"debug/pe"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
)

// Inspect performs local checks only. Both x64 targets require native AMD64.
func Inspect(ctx context.Context) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	r := inspectPlatform()
	exe, err := os.Executable()
	if err != nil {
		return Report{}, errors.New("cannot locate Agent Full executable")
	}
	r.WintunDigest, r.Signature, err = inspectDriver(ctx, filepath.Dir(exe), r.BinaryArch)
	return r, err
}

func inspectPlatform() Report {
	version := windows.RtlGetVersion()
	r := Report{
		WindowsBuild: version.BuildNumber, BinaryArch: runtime.GOARCH,
		NativeArch: "unknown", Signature: "not_checked", VPNBackend: "not_linked",
	}
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err == nil {
		switch native {
		case pe.IMAGE_FILE_MACHINE_AMD64:
			r.NativeArch = "amd64"
		case pe.IMAGE_FILE_MACHINE_ARM64:
			r.NativeArch = "arm64"
		}
	}
	var installation, build string
	if version.ProductType == 3 {
		installation, build = serverEdition()
	}
	r.classifyOS(version.MajorVersion, version.ProductType, installation, build)
	return r
}

// Use the same 64-bit values as MSI AppSearch. Unavailable, expandable or
// conflicting evidence must never turn a Server Core host into a GUI target.
func serverEdition() (string, string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return "", ""
	}
	installation, t1, e1 := k.GetStringValue("InstallationType")
	build, t2, e2 := k.GetStringValue("CurrentBuildNumber")
	if k.Close() != nil || e1 != nil || e2 != nil || t1 != registry.SZ || t2 != registry.SZ {
		return "", ""
	}
	return installation, build
}

// RunService handles an SCM launch only. The production backend is deliberately
// absent until the dedicated Full core and signed driver integration are ready.
func RunService(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fromSCM, err := svc.IsWindowsService()
	if err != nil || !fromSCM {
		return errors.New("service requires a Windows SCM launch; Full VPN backend unavailable")
	}
	if err := svc.Run("TailnetObserverFull", service{parent: ctx}); err != nil {
		return errors.New("Windows service dispatcher failed")
	}
	return errors.New("Full VPN backend unavailable")
}

// The backend signals readiness once after initialization and returns when
// stopped. SCM handles the final Stopped report using Execute's exit code.
type service struct {
	parent context.Context
	run    func(ctx context.Context, ready chan<- struct{}) error
}

const transitionTimeout = 15 * time.Second

func (s service) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	status := svc.Status{State: svc.StartPending, WaitHint: uint32(transitionTimeout.Milliseconds())}
	changes <- status
	if s.run == nil {
		return false, uint32(windows.ERROR_NOT_SUPPORTED)
	}
	ctx, cancel := context.WithCancel(s.parent)
	defer cancel()
	ready := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func(signal chan<- struct{}) { done <- s.run(ctx, signal) }(ready)
	startDeadline := time.NewTimer(transitionTimeout)
	defer startDeadline.Stop()
	var code uint32
loop:
	for {
		select {
		case <-ready:
			if ctx.Err() != nil {
				break loop
			}
			ready = nil
			startDeadline.Stop()
			status = svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			changes <- status
		case <-startDeadline.C:
			code = uint32(windows.ERROR_SERVICE_REQUEST_TIMEOUT)
			break loop
		case <-ctx.Done():
			break loop
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				return false, uint32(windows.ERROR_EXCEPTION_IN_SERVICE)
			}
			if ctx.Err() != nil {
				return false, 0
			}
			return false, uint32(windows.ERROR_PROCESS_ABORTED)
		case req, ok := <-requests:
			if !ok || req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
				break loop
			}
			if req.Cmd == svc.Interrogate {
				changes <- status
			}
		}
	}
	changes <- svc.Status{State: svc.StopPending, WaitHint: uint32(transitionTimeout.Milliseconds())}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			return false, uint32(windows.ERROR_EXCEPTION_IN_SERVICE)
		}
		return false, code
	case <-time.After(transitionTimeout):
		return false, uint32(windows.ERROR_SERVICE_REQUEST_TIMEOUT)
	}
}
