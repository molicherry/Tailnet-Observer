//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// Preparation never controls the VPN. A separate, independently signed
// recovery program owns the stopped-service transition and its watchdog.
type refreshSource struct {
	updateBaseline
	owner windowsfull.Installation
	guard guardState
}

func (k Keys) baseRecovery(ctx context.Context, l *windowsfull.TrialLock, p windowsfull.TrialPaths, full string) error {
	if l.VerifyBaseRecovery(ctx, p, full, public(k.Migration)) != nil {
		return errPair
	}
	return ctx.Err()
}

func (k Keys) checkRefresh(ctx context.Context, payload fs.FS, l *windowsfull.TrialLock) (refreshSource, error) {
	var none refreshSource
	if !k.Valid() || k.Migration == "" {
		return none, errPackage
	}
	p, i, err := inspect(ctx)
	if err != nil || i.evidence != journalPresent || i.choice() != resume || i.noGuard ||
		i.stock.Destination != "present" || windowsfull.TrialLocation(ctx, p.RefreshBackup(), true) != "missing" ||
		windowsfull.TrialLocation(ctx, filepath.Join(p.Private, "core-update.pending"), false) != "missing" {
		return none, errChanged
	}
	full := windowsfull.ManifestDigest(ctx, p.FullDir)
	if !release.RefreshSource(full) || samePart(ctx, payload, "Full", p.FullDir) {
		return none, errPair
	}
	if _, _, err := l.VerifyPreservedTrial(ctx, p, public(k.Migration)); err != nil || !l.ProtectedFull() || windowsfull.ManifestDigest(ctx, p.FullDir) != full {
		return none, errPair
	}
	if err := k.baseRecovery(ctx, l, p, full); err != nil {
		return none, err
	}
	if p.UsesCollectorRecovery() || p.UsesRefreshRecovery() {
		if err := k.pinRefreshGuard(ctx, payload, p, l); err != nil {
			return none, err
		}
	}
	if l.PinOriginal(ctx, p) != nil {
		return none, errChanged
	}
	g, err := confirmedGuardian(ctx, p)
	if err != nil {
		return none, errGuardConfig
	}
	r := readRecordedRun(ctx, p)
	if r.phase != "committed" || !release.CanPreserveWindows(r.version) {
		return none, errHandoff
	}
	version, _, err := p.VerifyOriginal(ctx)
	if err != nil || version != r.version {
		return none, errChanged
	}
	owner, sample, err := fullSample(ctx, p)
	if err != nil {
		return none, errIdentity
	}
	return refreshSource{updateBaseline{p: p, run: r, image: full, sample: sample}, owner, g}, ctx.Err()
}

func (k Keys) refreshAvailable(ctx context.Context, payload fs.FS) bool {
	var pins windowsfull.TrialLock
	_, err := k.checkRefresh(ctx, payload, &pins)
	return errors.Join(err, pins.Close()) == nil
}

func (k Keys) pinRefreshGuard(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, l *windowsfull.TrialLock) error {
	if p != p.CollectorSlot() && p != p.RefreshSlot() {
		return errPair
	}
	dir := filepath.Dir(p.Recovery)
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || !windowsfull.TrialDirectory(ctx, admin, dir, false) || l.VerifyWizard(ctx, dir, public(k.Migration)) != nil {
		return errPair
	}
	// Only the already selected refresh service may use the preceding
	// signed program. A new staging directory must match this payload.
	if p.UsesCollectorRecovery() {
		selected, err := configuredSlot(ctx, p)
		_, prior := previousCollectorGuard(p, recoveryFiles(ctx, p.Private), windowsfull.ManifestDigest(ctx, dir))
		if err != nil || selected != p || !prior {
			return errPair
		}
	} else if !samePart(ctx, payload, "Recovery", dir) || windowsfull.ManifestDigest(ctx, dir) != targetRecovery {
		return errPair
	}
	return ctx.Err()
}

func (k Keys) pinRefreshFull(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, l *windowsfull.TrialLock) error {
	if _, _, err := l.VerifyPreservedTrial(ctx, p, public(k.Migration)); err != nil || !l.ProtectedFull() ||
		!samePart(ctx, payload, "Full", p.FullDir) || release.RefreshSource(windowsfull.ManifestDigest(ctx, p.FullDir)) {
		return errPair
	}
	return ctx.Err()
}

// Refuse to overwrite or merge a directory. A previously staged part is
// only reused after re-verifying its entire signed inventory below.
func (k Keys) stageRefreshPart(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, full bool) error {
	part, dst := "Recovery", filepath.Dir(p.RefreshSlot().Recovery)
	if full {
		part, dst = "Full", p.RefreshNext()
	}
	switch windowsfull.TrialLocation(ctx, dst, true) {
	case "present":
		return nil
	case "missing":
	default:
		return errChanged
	}
	return withStage(ctx, filepath.Dir(p.FullDir), func(stage string) error {
		dir := filepath.Join(stage, part)
		source, err := fs.Sub(payload, part)
		if err != nil || newDir(ctx, dir, full) != nil || CopyPart(ctx, source, dir) != nil {
			return errPackage
		}
		var l windowsfull.TrialLock
		if full {
			staged := p
			staged.FullDir = dir
			err = k.pinRefreshFull(ctx, payload, staged, &l)
		} else {
			err = l.VerifyWizard(ctx, dir, public(k.Migration))
		}
		if errors.Join(err, l.Close(), ctx.Err()) != nil || !samePart(ctx, payload, part, dir) {
			return errPair
		}
		return moveNew(dir, dst)
	})
}

func (k Keys) prepareRefresh(parent context.Context, payload fs.FS) (out updateBaseline, err error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return out, errGuardBusy
	}
	var old, guard, candidate windowsfull.TrialLock
	defer func() { err = errors.Join(err, old.Close(), guard.Close(), candidate.Close()) }()
	proof, err := k.checkRefresh(ctx, payload, &old)
	if err != nil {
		return out, err
	}
	p := proof.p
	if old.PinRecoveryVault(ctx, p, admin) != nil || old.PinCommittedBackups(ctx, p, admin, proof.run.id) != nil {
		return out, errHandoff
	}
	wizard, err := lockRecoveryFor(ctx, p, admin, "wizard.lock", journalPresent)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, wizard.Close()) }()
	if current := readRecordedRun(ctx, p); current != proof.run {
		return out, errChanged
	}
	for _, full := range []bool{true, false} {
		if err := k.stageRefreshPart(ctx, payload, p, full); err != nil {
			return out, err
		}
	}
	staged := p
	staged.FullDir = p.RefreshNext()
	if k.pinRefreshFull(ctx, payload, staged, &candidate) != nil || k.pinRefreshGuard(ctx, payload, p.RefreshSlot(), &guard) != nil {
		return out, errPair
	}
	if !p.UsesRefreshRecovery() {
		idle := func(c context.Context) (io.Closer, error) {
			f, e := openRecoveryLock(c, p, admin, "writer.lock", journalPresent)
			if e != nil {
				return nil, e
			}
			if live, e := p.RunningFullOwner(c); e != nil || live != proof.owner || windowsfull.TrialLocation(c, filepath.Join(p.Private, "core-update.pending"), false) != "missing" {
				return nil, errors.Join(errGuardBusy, f.Close())
			}
			return f, nil
		}
		err = withGuard(ctx, true, func(s *mgr.Service) error {
			g := nativeGuard{p: p, service: s, refresh: true}
			before, e := g.snapshot(ctx)
			if e != nil || !before.ready(false) || before.instance != proof.guard.instance {
				return errGuardConfig
			}
			return (guardControl{idle: idle, read: g.snapshot, point: g.point, stop: g.stop, start: g.start}).activate(ctx, before)
		})
		if err != nil {
			return out, err
		}
	}
	p = p.RefreshSlot()
	if _, err := confirmedGuardian(ctx, p); err != nil {
		return out, err
	}
	if live, e := p.RunningFullOwner(ctx); e != nil || live != proof.owner {
		return out, errChanged
	}
	proof.p = p
	return proof.updateBaseline, ctx.Err()
}

func (k Keys) refreshStep(parent context.Context, payload fs.FS, p windowsfull.TrialPaths, action string) (err error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	var guard windowsfull.TrialLock
	defer func() { err = errors.Join(err, guard.Close()) }()
	local, err := windowsfull.LocalTrialPaths()
	if err != nil || local.RefreshSlot() != p || k.pinRefreshGuard(ctx, payload, p, &guard) != nil {
		return errPair
	}
	args := []string{"windows", action}
	switch action {
	case "update-check":
	case "update-start", "update-rollback":
		args = append(args, "--recovery-console")
	case "update-confirm":
		args = append(args, "--business-verified")
	default:
		return errChanged
	}
	child := exec.CommandContext(ctx, p.Recovery, args...)
	child.Dir = filepath.Dir(p.Recovery)
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return runUpdateOperator(ctx, child, action)
}

// Fixed, elevated maintenance entry for a server without an interactive
// desktop. No automatic elevation, path, service, command or direct switch.
func (k Keys) stageFromConsole(ctx context.Context, payload fs.FS, stage bool) (err error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errLaunchAdmin
	}
	exe, err := os.Executable()
	if err != nil {
		return errLaunchFile
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := pinLauncher(ctx, &lock, exe, k); err != nil {
		return err
	}
	if kind, managed := managedRoute(payload); managed {
		if !stage {
			_, err := k.managedSource(ctx, payload, kind)
			return err
		}
		_, err := k.prepareManaged(ctx, payload, kind)
		return err
	}
	if !stage {
		if !k.refreshAvailable(ctx, payload) {
			return errChanged
		}
		return nil
	}
	before, err := k.prepareRefresh(ctx, payload)
	if err != nil {
		return err
	}
	return k.refreshStep(ctx, payload, before.p, "update-check")
}

// Only identify a verified recovery outcome. Never put process details,
// paths or the underlying operating system error into a customer dialog.
func refreshPreparationWarning(err error) string {
	const unchanged = "尚未请求切换 VPN。请保留现有程序、恢复目录和备份。"
	switch {
	case errors.Is(err, errGuardUnknown):
		return "无法确认恢复服务是否已启动。请暂停升级，在独立控制台核对 TailnetObserverRecovery 的运行状态。\n\n" + unchanged
	case errors.Is(err, errGuardReverted):
		return "新版恢复服务未能就绪。已核实原恢复服务正在运行。请查看诊断日志。\n\n" + unchanged
	case errors.Is(err, errGuardConfig), errors.Is(err, errGuardRestart):
		return "恢复服务的配置或运行状态未通过检查。请查看诊断日志，核对 TailnetObserverRecovery。\n\n" + unchanged
	default:
		return "准备检查没有通过。请查看诊断日志。\n\n" + unchanged
	}
}
