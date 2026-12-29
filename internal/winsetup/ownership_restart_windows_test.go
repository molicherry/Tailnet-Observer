//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestOwnershipPendingRebootPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, key     string
		size          int
		kind          uint32
		failure, want error
	}{
		{"absent", "", 0, 0, nil, nil},
		{"empty", "PendingFileRenameOperations", 0, registry.MULTI_SZ, nil, nil},
		{"pending", "PendingFileRenameOperations", 2048, registry.MULTI_SZ, nil, errOwnerReboot},
		{"second", "PendingFileRenameOperations2", 64, registry.MULTI_SZ, nil, errOwnerReboot},
		{"wrong-type", "PendingFileRenameOperations", 12, registry.SZ, nil, errOwnerRebootCheck},
		{"odd-length", "PendingFileRenameOperations", 7, registry.MULTI_SZ, nil, errOwnerRebootCheck},
		{"denied", "PendingFileRenameOperations2", 0, 0, windows.ERROR_ACCESS_DENIED, errOwnerRebootCheck},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			read := 0
			e := pendingOwnerFiles(t.Context(), func(key string, buf []byte) (int, uint32, error) {
				read++
				if buf != nil || (key != "PendingFileRenameOperations" && key != "PendingFileRenameOperations2") {
					t.Fatal("read file contents or unknown registry value")
				}
				if tc.key != key {
					return 0, 0, registry.ErrNotExist
				}
				return tc.size, tc.kind, tc.failure
			})
			if !errors.Is(e, tc.want) || read == 0 || (tc.want == nil && read != 2) {
				t.Fatalf("err=%v checks=%d", e, read)
			}
			if tc.want != nil {
				message := ownershipAdvice(e)
				code := "OWN12"
				if tc.want == errOwnerRebootCheck {
					code = "OWN13"
				}
				if !strings.HasPrefix(message, code) {
					t.Fatal("wrong action")
				}
				assertSafe(t, message)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(pendingOwnerFiles(ctx, nil), context.Canceled) {
		t.Fatal("cancelled inspection")
	}
}

type fakeRollbackTarget struct {
	cfg                           mgr.Config
	status                        svc.Status
	configErr, queryErr, startErr error
	starts                        int
}

func (f *fakeRollbackTarget) Config() (mgr.Config, error) { return f.cfg, f.configErr }
func (f *fakeRollbackTarget) Query() (svc.Status, error)  { return f.status, f.queryErr }
func (f *fakeRollbackTarget) Start(args ...string) error {
	f.starts++
	if len(args) != 0 {
		return errors.New("unexpected service arguments")
	}
	return f.startErr
}

func TestOwnershipResumeStoppedFull(t *testing.T) {
	paths := windowsfull.TrialPaths{FullDir: `C:\Program Files\Tailnet Observer Full`}
	base := mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: windows.SERVICE_AUTO_START,
		BinaryPathName: "\"" + paths.Core(true) + "\"", DisplayName: windowsfull.TrialName, ServiceStartName: "LocalSystem", Dependencies: []string{"Tcpip"}}
	for _, tc := range []struct {
		name   string
		change func(*fakeRollbackTarget)
		ok     bool
		starts int
	}{
		{"stopped", func(*fakeRollbackTarget) {}, true, 1},
		{"running", func(s *fakeRollbackTarget) { s.status.State = svc.Running; s.status.ProcessId = 213 }, true, 0},
		{"pending", func(s *fakeRollbackTarget) { s.status.State = svc.StartPending }, true, 0},
		{"stopping", func(s *fakeRollbackTarget) { s.status.State = svc.StopPending }, false, 0},
		{"stale-pid", func(s *fakeRollbackTarget) { s.status.ProcessId = 213 }, false, 0},
		{"config", func(s *fakeRollbackTarget) { s.configErr = errChanged }, false, 0},
		{"status", func(s *fakeRollbackTarget) { s.queryErr = errChanged }, false, 0},
		{"extra-argument", func(s *fakeRollbackTarget) { s.cfg.BinaryPathName += " --other" }, false, 0},
		{"path", func(s *fakeRollbackTarget) { s.cfg.BinaryPathName = `"C:\Windows\tailscaled.exe"` }, false, 0},
		{"start-type", func(s *fakeRollbackTarget) { s.cfg.StartType = windows.SERVICE_DISABLED }, false, 0},
		{"account", func(s *fakeRollbackTarget) { s.cfg.ServiceStartName = "LocalService" }, false, 0},
		{"kind", func(s *fakeRollbackTarget) { s.cfg.ServiceType = windows.SERVICE_WIN32_SHARE_PROCESS }, false, 0},
		{"name", func(s *fakeRollbackTarget) { s.cfg.DisplayName = "Tailscale" }, false, 0},
		{"delayed", func(s *fakeRollbackTarget) { s.cfg.DelayedAutoStart = true }, false, 0},
		{"dependencies", func(s *fakeRollbackTarget) { s.cfg.Dependencies = []string{"Other"} }, false, 0},
		{"sid", func(s *fakeRollbackTarget) { s.cfg.SidType++ }, false, 0},
		{"error-control", func(s *fakeRollbackTarget) { s.cfg.ErrorControl++ }, false, 0},
		{"start-denied", func(s *fakeRollbackTarget) { s.startErr = windows.ERROR_ACCESS_DENIED }, false, 1},
		{"raced-with-system", func(s *fakeRollbackTarget) { s.startErr = windows.ERROR_SERVICE_ALREADY_RUNNING }, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := &fakeRollbackTarget{cfg: base, status: svc.Status{State: svc.Stopped}}
			tc.change(s)
			err := resumeStoppedFull(t.Context(), s, paths, base, func(context.Context) error { return nil })
			if (err == nil) != tc.ok || s.starts != tc.starts {
				t.Fatalf("err=%v starts=%d", err, s.starts)
			}
		})
	}
	for _, reason := range []string{"conflict", "late-config", "late-running", "cancelled", "bad-baseline"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			before := base
			if reason == "bad-baseline" {
				before.BinaryPathName += " --other"
			}
			s := &fakeRollbackTarget{cfg: before, status: svc.Status{State: svc.Stopped}}
			err := resumeStoppedFull(ctx, s, paths, before, func(context.Context) error {
				switch reason {
				case "conflict":
					return errChanged
				case "late-config":
					s.cfg.StartType = windows.SERVICE_DEMAND_START
				case "late-running":
					s.status.State = svc.Running
					s.status.ProcessId = 214
				case "cancelled":
					cancel()
				case "bad-baseline":
					t.Fatal("invalid baseline")
				}
				return nil
			})
			if (err == nil) != (reason == "late-running") || s.starts != 0 {
				t.Fatalf("err=%v starts=%d", err, s.starts)
			}
		})
	}
}
