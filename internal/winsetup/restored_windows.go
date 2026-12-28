//go:build windows && amd64

package winsetup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

var (
	errPriorRun     = errors.New("retain the operator that owns the existing trial")
	errRestoreProof = errors.New("unable to authenticate the closed Windows handoff")
)

const restoredQuestion = "更新 25d 的恢复组件吗？\n\n上次迁移已恢复原版。将核对原节点、两份备份和已关闭的交接记录，保留旧程序与记录，在新目录安装恢复组件并重启空闲的恢复服务。\n\n原版 Tailscale 会继续运行。开始新的 VPN 迁移前还会单独询问。"

func (k Keys) pin25d(ctx context.Context, lock *windowsfull.TrialLock, dir string) error {
	if lock.VerifyWizard(ctx, dir, public(k.Migration)) != nil ||
		windowsfull.ManifestDigest(ctx, dir) != windowsupdate.RestoredRecovery {
		return errPair
	}
	return ctx.Err()
}

// Journal routing normally permits recovery even when the original is
// missing. Updating its guard needs the stricter original eligibility checks.
func restoredEligible(i inspection, r recordedRun) bool {
	if i.choice() != resume || i.evidence != journalPresent || i.noGuard ||
		i.ownership != productMissing || (i.supplement != "missing" && i.supplement != "present") ||
		r.phase != "restored" || r.version != i.stock.FileVersion || !updateID.MatchString(r.id) {
		return false
	}
	choice, _ := i.originalDecision()
	return choice == preserve && i.stock.Destination == "present"
}

func (k Keys) proveRestored(ctx context.Context, dir string, payload fs.FS) (err error) {
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if lock.VerifyWizard(ctx, dir, public(k.Migration)) != nil ||
		windowsfull.ManifestDigest(ctx, dir) != targetRecovery || !samePart(ctx, payload, "Recovery", dir) {
		return errPair
	}
	child := exec.CommandContext(ctx, filepath.Join(dir, "observer-migrate.exe"), "windows", "check-restored")
	child.Dir = dir
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var output statusBuffer
	defer clear(output.b[:])
	child.Stdout = &output
	if runErr := child.Run(); runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			if issue := windowsfull.RestoredIssue(exit.ExitCode()); issue.Error() != "" {
				return issue
			}
		}
		return errRestoreProof
	}
	if !bytes.Equal(output.b[:output.n], []byte("restored-25d verified\n")) {
		return errRestoreProof
	}
	return ctx.Err()
}

type restoredSource struct {
	run   recordedRun
	owner windowsfull.Installation
	guard guardState
}

func (k Keys) restoredSource(ctx context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, pins *windowsfull.TrialLock) (restoredSource, error) {
	var none restoredSource
	if p != p.RecoverySlot(p.UsesUpdatedRecovery()) || i.evidence != journalPresent || i.noGuard {
		return none, errPriorRun
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	old := p.RecoverySlot(false)
	dir := filepath.Dir(old.Recovery)
	if err != nil || !windowsfull.TrialDirectory(ctx, admin, dir, false) ||
		k.pin25d(ctx, pins, dir) != nil || !k.matchFull(ctx, pins, old, payload, guard25d) {
		return none, errPair
	}
	if i.supplement == "present" && (k.pinUpdate(ctx, pins, p, admin, payload) != nil ||
		windowsfull.ManifestDigest(ctx, filepath.Dir(p.RecoverySlot(true).Recovery)) != targetRecovery) {
		return none, errPair
	}
	// Only query the authenticated 25d primary. An accidentally staged
	// sibling never gains the right to describe or supersede the old run.
	run := readRecordedRun(ctx, old)
	if run.phase != "restored" {
		return none, errPriorRun
	}
	if !restoredEligible(i, run) || pins.PinRecoveryVault(ctx, p, admin) != nil ||
		pins.PinRestoredBackups(ctx, p, admin, run.id) != nil || !windowsfull.RestoredInventory(ctx, p.Private, run.id) ||
		pins.PinOriginal(ctx, p) != nil {
		return none, errRestoreProof
	}
	owner, err := p.RunningOriginal(ctx)
	if err != nil {
		return none, errRestoreProof
	}
	file, _, err := p.VerifyOriginal(ctx)
	if err != nil || file != run.version {
		return none, errRestoreProof
	}
	var g guardState
	err = withGuard(ctx, false, func(s *mgr.Service) error {
		var e error
		g, e = (nativeGuard{p: p, service: s}).snapshot(ctx)
		return e
	})
	if err != nil || !canUpdateRestored(g, p.UsesUpdatedRecovery(), i.supplement) {
		return none, errGuardConfig
	}
	return restoredSource{run, owner, g}, ctx.Err()
}

// Only an authenticated staged update can explain a half-switched guard.
// Never take over a stopped, missing or unmatched original service.
func canUpdateRestored(s guardState, updated bool, supplement string) bool {
	if s.configured != updated {
		return false
	}
	if !updated {
		return s.ready(false) && (supplement == "missing" || supplement == "present")
	}
	return supplement == "present" && !s.ready(true)
}

func (k Keys) prepareRestored(ctx context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, trace *attemptTrace) (windowsfull.TrialPaths, error) {
	if i.evidence != journalPresent || p != p.RecoverySlot(p.UsesUpdatedRecovery()) ||
		windowsfull.ManifestDigest(ctx, filepath.Dir(p.RecoverySlot(false).Recovery)) != windowsupdate.RestoredRecovery {
		return p, nil
	}
	if p.UsesUpdatedRecovery() {
		// An already active new operator owns any subsequent trial. Do not
		// interpret a new transaction as another request to update the guard.
		if _, err := confirmedGuardian(ctx, p); err == nil {
			return p, nil
		}
	}
	var pins windowsfull.TrialLock
	proof, err := k.restoredSource(ctx, p, i, payload, &pins)
	if err := errors.Join(err, pins.Close()); err != nil {
		return p, err
	}
	answer, err := Dialog(restoredQuestion, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION)
	if err != nil {
		return p, err
	}
	if answer != 6 {
		trace.add(stepDeclined)
		return p, errRecheck
	}
	trace.add(stepUpdating)
	if err := k.updateRestored(ctx, p, i, payload, proof); err != nil {
		return p, err
	}
	trace.add(stepUpdated)
	return p.RecoverySlot(true), nil
}

func (k Keys) updateRestored(parent context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, proof restoredSource) (err error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	next, after, err := inspect(ctx)
	if err != nil || p != next || i != after {
		return errChanged
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return errGuardBusy
	}
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	current, err := k.restoredSource(ctx, p, i, payload, &pins)
	if err != nil {
		return err
	}
	if current != proof {
		return errChanged
	}
	wizard, err := lockRecoveryFor(ctx, p, admin, "wizard.lock", journalPresent)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, wizard.Close()) }()
	if run := readRecordedRun(ctx, p.RecoverySlot(false)); run != proof.run {
		return errChanged
	}
	idle := func(c context.Context) (io.Closer, error) {
		f, e := openRecoveryLock(c, p, admin, "writer.lock", journalPresent)
		if e != nil {
			return nil, e
		}
		if live, e := p.RunningOriginal(c); e != nil || live != proof.owner ||
			!windowsfull.RestoredInventory(c, p.Private, proof.run.id) {
			return nil, errors.Join(errGuardBusy, f.Close())
		}
		return f, nil
	}
	if i.supplement == "missing" {
		lock, e := idle(ctx)
		if e != nil {
			return e
		}
		if e := errors.Join(k.stageGuard(ctx, p, admin, payload, journalPresent), lock.Close()); e != nil {
			return e
		}
	}
	if k.pinUpdate(ctx, &pins, p, admin, payload) != nil {
		return errPair
	}
	updated := p.RecoverySlot(true)
	if err := k.proveRestored(ctx, filepath.Dir(updated.Recovery), payload); err != nil {
		return err
	}
	return withGuard(ctx, true, func(s *mgr.Service) error {
		n := nativeGuard{p: p, service: s}
		control := guardControl{idle: idle, read: n.snapshot, point: n.point, stop: n.stop, start: n.start}
		return activateRestored(ctx, control, proof.guard, func(c context.Context) error {
			// Plan obtains a fresh guard heartbeat and verifies the original
			// again. It never archives a record, starts a trial or stops a VPN.
			child := exec.CommandContext(c, updated.Recovery, "windows", "plan", "--preserve-identity")
			child.Dir = filepath.Dir(updated.Recovery)
			child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if child.Run() != nil || readRecordedRun(c, updated) != proof.run {
				return errRestoreProof
			}
			if live, e := p.RunningOriginal(c); e != nil || live != proof.owner {
				return errChanged
			}
			return c.Err()
		})
	})
}

// A responsive SCM process alone cannot prove the new guard can protect
// the previous installation. Roll back only our own verified, idle switch.
func activateRestored(ctx context.Context, g guardControl, before guardState, check func(context.Context) error) error {
	var started guardState
	start := g.start
	g.start = func(c context.Context, updated bool) (guardState, error) {
		s, err := start(c, updated)
		if updated && err == nil {
			started = s
		}
		return s, err
	}
	if err := g.activate(ctx, before); err != nil {
		return err
	}
	active, err := g.read(ctx)
	if err != nil || !active.ready(true) || active != started {
		return errGuardUnknown
	}
	err = errors.Join(check(ctx), ctx.Err())
	repair, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	now, e := g.read(repair)
	if e != nil || now != active {
		return errors.Join(errGuardUnknown, err)
	}
	if err == nil {
		return ctx.Err()
	}
	var touched bool
	if e = g.switchTo(repair, now, false, &touched); e != nil {
		return errors.Join(errGuardUnknown, err, e)
	}
	return errors.Join(errGuardReverted, err)
}
