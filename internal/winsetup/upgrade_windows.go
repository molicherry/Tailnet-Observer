//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// Use the same non-shared files and private ACLs as observer-migrate.
// Do not create a new vault, repair a bad ACL or consume its contents.
func recoveryLock(ctx context.Context, p windowsfull.TrialPaths, admin *windows.SID, name string) (*os.File, error) {
	return lockRecoveryFor(ctx, p, admin, name, preparedOnly)
}

func lockRecoveryFor(ctx context.Context, p windowsfull.TrialPaths, admin *windows.SID, name string, expected recoveryEvidence) (*os.File, error) {
	if expected != preparedOnly && (expected != journalPresent || name != "wizard.lock") {
		return nil, errGuardBusy
	}
	return openRecoveryLock(ctx, p, admin, name, expected)
}

func openRecoveryLock(ctx context.Context, p windowsfull.TrialPaths, admin *windows.SID, name string, expected recoveryEvidence) (*os.File, error) {
	if (name != "wizard.lock" && name != "writer.lock") || !windowsfull.TrialDirectory(ctx, admin, p.Private, false) || recoveryFiles(ctx, p.Private) != expected {
		return nil, errGuardBusy
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + admin.String() + "D:P(A;;FA;;;SY)(A;;FA;;;" + admin.String() + ")")
	if err != nil {
		return nil, errGuardBusy
	}
	path := filepath.Join(p.Private, name)
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil || ctx.Err() != nil {
		return nil, errGuardBusy
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, 0, &sa, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, errGuardBusy
	}
	f := os.NewFile(uintptr(h), path)
	st, err := f.Stat()
	if err != nil || st.Size() != 0 || !windowsfull.TrialHandle(admin, h, false, false) || recoveryFiles(ctx, p.Private) != expected || ctx.Err() != nil {
		return nil, errors.Join(errGuardBusy, f.Close())
	}
	return f, nil
}

func (k Keys) pinUpdate(ctx context.Context, lock *windowsfull.TrialLock, p windowsfull.TrialPaths, admin *windows.SID, payload fs.FS) error {
	dir := filepath.Dir(p.RecoverySlot(true).Recovery)
	if !windowsfull.TrialDirectory(ctx, admin, dir, false) || lock.VerifyWizard(ctx, dir, public(k.Migration)) != nil || !samePart(ctx, payload, "Recovery", dir) {
		return errPair
	}
	return ctx.Err()
}

// Publish one complete, verified, admin-only sibling by a no-replace move.
// If the process dies, either the original service is still selected or
// the new signed slot is visible and can be rechecked on the next launch.
func (k Keys) stageRecovery(ctx context.Context, p windowsfull.TrialPaths, admin *windows.SID, payload fs.FS) error {
	return k.stageGuard(ctx, p, admin, payload, preparedOnly)
}

func (k Keys) stageGuard(ctx context.Context, p windowsfull.TrialPaths, admin *windows.SID, payload fs.FS, evidence recoveryEvidence) error {
	if evidence != preparedOnly && evidence != journalPresent {
		return errGuardBusy
	}
	dir := filepath.Dir(p.RecoverySlot(true).Recovery)
	if windowsfull.TrialLocation(ctx, dir, true) != "missing" {
		return errChanged
	}
	return withStage(ctx, filepath.Dir(p.FullDir), func(stage string) error {
		root := filepath.Join(stage, "Recovery")
		source, err := fs.Sub(payload, "Recovery")
		if err != nil {
			return errPackage
		}
		if err := newDir(ctx, root, false); err != nil {
			return err
		}
		if err := CopyPart(ctx, source, root); err != nil {
			return err
		}
		var lock windowsfull.TrialLock
		verify := lock.VerifyWizard(ctx, root, public(k.Migration))
		if errors.Join(verify, lock.Close()) != nil || !windowsfull.TrialDirectory(ctx, admin, root, false) {
			return errPair
		}
		if evidence == journalPresent {
			if err := k.proveRestored(ctx, root, payload); err != nil {
				return err
			}
		}
		if recoveryFiles(ctx, p.Private) != evidence || ctx.Err() != nil {
			return errGuardBusy
		}
		return moveNew(root, dir)
	})
}

const updateQuestion = "更新恢复组件后继续检查吗？\n\n原版 Tailscale 将保持运行。安装向导会保留旧程序，在独立目录核验新恢复组件，并在需要时重启空闲的 Observer 恢复服务。\n\n这一步不会切换 VPN。切换前仍需另行确认。"

func askRecoveryUpdate() (bool, error) {
	answer, err := Dialog(updateQuestion, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION)
	return answer == 6, err
}

// Authenticate the installed pair even if setup only needs the recovery
// half of the new payload. Never reuse an old guard for a measured revision.
func (k Keys) prepareRecovery(parent context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, revised bool, trace *attemptTrace) (windowsfull.TrialPaths, error) {
	if i.evidence != preparedOnly || i.choice() != preserve {
		return p, errChanged
	}
	if !revised && i.supplement == "missing" && release.PreviousWindowsOriginal(i.stock.FileVersion) {
		return p, nil
	}
	needs, err := k.needsUpdate(parent, p, i, payload, revised)
	if err != nil || !needs {
		return p, err
	}
	yes, err := askRecoveryUpdate()
	if err != nil {
		return p, err
	}
	if !yes {
		trace.add(stepDeclined)
		return p, errRecheck
	}
	trace.add(stepUpdating)
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	next, after, err := inspect(ctx)
	if err != nil || next != p || after != i {
		return p, errChanged
	}
	var log diagnosticLog
	if err := log.checkPreserve(ctx, p, i); err != nil || log.revised != revised {
		return p, errChanged
	}
	if err := k.updateIdle(ctx, p, i, payload, revised); err != nil {
		return p, err
	}
	p = p.RecoverySlot(true)
	// Do not run a wizard against a journal that appeared during update.
	post, now, err := inspect(ctx)
	if err != nil || now.choice() != preserve || now.evidence != preparedOnly || now.supplement != "present" || post.RecoverySlot(true) != p ||
		now.stock != i.stock || now.noGuard != i.noGuard || !now.noGuard && post != p {
		return p, errChanged
	}
	trace.add(stepUpdated)
	return p, nil
}

func needsNewOperator(i inspection, kind generation, revised bool) bool {
	if i.evidence != preparedOnly || i.choice() != preserve || kind != previousKit && kind != stableKit {
		return false
	}
	return revised || i.supplement == "present" || kind == previousKit && !release.PreviousWindowsOriginal(i.stock.FileVersion)
}

func (k Keys) needsUpdate(ctx context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, revised bool) (needed bool, err error) {
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	kind, err := k.operator(ctx, &pins, p, i, payload)
	if err != nil && !errors.Is(err, errPriorVersion) || !k.matchFull(ctx, &pins, p, payload, kind) {
		return false, errPair
	}
	if kind != currentKit && kind != guard25h && kind != guard25i {
		if needsNewOperator(i, kind, revised) {
			return true, nil
		}
		return false, err
	}
	if !p.UsesUpdatedRecovery() {
		if i.supplement != "missing" {
			return false, errPair
		}
		return false, nil
	}
	err = withGuard(ctx, false, func(s *mgr.Service) error {
		now, e := (nativeGuard{p: p, service: s}).snapshot(ctx)
		if e != nil || !now.configured {
			return errGuardConfig
		}
		needed = !now.ready(true)
		return nil
	})
	return needed, err
}

// updateIdle is reachable only after the local administrator explicitly
// approved this step. No command line or arbitrary service name is accepted.
func (k Keys) updateIdle(ctx context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, revised bool) (err error) {
	if i.evidence != preparedOnly || i.choice() != preserve || p != p.RecoverySlot(p.UsesUpdatedRecovery()) {
		return errChanged
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return errGuardBusy
	}
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	if pins.PinRecoveryVault(ctx, p, admin) != nil || !windowsfull.TrialDirectory(ctx, admin, filepath.Dir(p.RecoverySlot(false).Recovery), false) {
		return errGuardBusy
	}
	wizard, err := recoveryLock(ctx, p, admin, "wizard.lock")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, wizard.Close()) }()
	old := p.RecoverySlot(false)
	kind, err := k.prior(ctx, &pins, filepath.Dir(old.Recovery), payload)
	if err != nil || !needsNewOperator(i, kind, revised) || !k.matchFull(ctx, &pins, old, payload, kind) {
		return errPair
	}
	if pins.PinOriginal(ctx, p) != nil {
		return errChanged
	}
	file, sha, err := p.VerifyOriginal(ctx)
	if err != nil || file != i.stock.FileVersion || revised && !release.WindowsRevisionMatch(file, sha, release.WindowsStock1066Stamp) {
		return errChanged
	}
	owner, err := p.RunningOriginal(ctx)
	if err != nil {
		return errChanged
	}
	idle := func(c context.Context) (io.Closer, error) {
		lock, e := recoveryLock(c, p, admin, "writer.lock")
		if e != nil {
			return nil, e
		}
		if now, e := p.RunningOriginal(c); e != nil || now != owner || recoveryFiles(c, p.Private) != preparedOnly {
			return nil, errors.Join(errGuardBusy, lock.Close())
		}
		return lock, nil
	}
	var before guardState
	if !i.noGuard {
		err = withGuard(ctx, false, func(s *mgr.Service) error {
			var e error
			before, e = (nativeGuard{p: p, service: s}).snapshot(ctx)
			if e != nil || before.configured != p.UsesUpdatedRecovery() {
				return errGuardConfig
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	switch i.supplement {
	case "missing":
		if i.noGuard != guardMissing() || p.UsesUpdatedRecovery() {
			return errGuardConfig
		}
		lock, e := idle(ctx)
		if e != nil {
			return e
		}
		if e := errors.Join(k.stageRecovery(ctx, p, admin, payload), lock.Close()); e != nil {
			return e
		}
	case "present":
	default:
		return errPair
	}
	if err := k.pinUpdate(ctx, &pins, p, admin, payload); err != nil {
		return err
	}
	if i.noGuard {
		// Missing is not stopped. Let the authenticated wizard create the
		// service only after its own checks, as on a fresh deployment.
		lock, e := idle(ctx)
		if e != nil {
			return e
		}
		if !guardMissing() {
			return errors.Join(errGuardConfig, lock.Close())
		}
		return lock.Close()
	}
	return withGuard(ctx, true, func(s *mgr.Service) error {
		n := nativeGuard{p: p, service: s}
		control := guardControl{idle: idle, read: n.snapshot, point: n.point, stop: n.stop, start: n.start}
		return control.activate(ctx, before)
	})
}
