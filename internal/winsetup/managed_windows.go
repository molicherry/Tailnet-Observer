//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

type managedProblem string

func (p managedProblem) Error() string { return "Full update check: " + string(p) }

const (
	managedRecordCheck    managedProblem = "record"
	managedProductCheck   managedProblem = "registration"
	managedImageCheck     managedProblem = "files"
	managedLoginCheck     managedProblem = "unattended"
	managedTrialCheck     managedProblem = "pending"
	managedBusyCheck      managedProblem = "busy"
	managedGuardCheck     managedProblem = "guard"
	managedNetworkCheck   managedProblem = "network"
	managedServiceCheck   managedProblem = "service"
	managedSnapshotCheck  managedProblem = "backup"
	managedAccessCheck    managedProblem = "permissions"
	managedExpiredCheck   managedProblem = "expired"
	managedStoreCheck     managedProblem = "store"
	managedRollbackCheck  managedProblem = "recovery"
	managedCompanionCheck managedProblem = "desktop"
	managedSilentCheck    managedProblem = "silent"
	managedStartingCheck  managedProblem = "starting"
	managedConflictCheck  managedProblem = "conflict"
	managedSignInCheck    managedProblem = "login"
)

// Never format OS errors or a raw subprocess reply in a customer message.
func managedIssue(err error) managedProblem {
	var reason managedProblem
	if !errors.As(err, &reason) {
		switch {
		case errors.Is(err, errIdentity):
			reason = managedNetworkCheck
		case errors.Is(err, errDesktop), errors.Is(err, errDesktopBusy), errors.Is(err, errDesktopSession):
			reason = managedCompanionCheck
		case errors.Is(err, errGuardConfig), errors.Is(err, errGuardBusy):
			reason = managedGuardCheck
		case errors.Is(err, errPackage), errors.Is(err, errPair):
			reason = managedImageCheck
		default:
			reason = managedRecordCheck
		}
	}
	return reason
}

func managedAdvice(err error) (string, string) {
	reason := managedIssue(err)
	switch reason {
	case managedProductCheck:
		return "UPD01", "安装登记与组件路径不一致。请保留现有文件，核对是否有其他安装正在进行。"
	case managedImageCheck:
		return "UPD02", "无法核实整套程序、版本或签名。请使用完整安装包，保留现有目录和备份。"
	case managedServiceCheck:
		return "UPD03", "请先确认 Windows Full 服务正在运行，且启动类型为自动，再重新检查。"
	case managedNetworkCheck:
		return "UPD04", "请确认本机已连接，节点密钥有效，网络地址和设置稳定后重新检查。"
	case managedLoginCheck:
		return "UPD05", "请在客户端设置中启用无人值守，保持连接后重新检查。"
	case managedGuardCheck:
		return "UPD06", "无法确认恢复服务已就绪。请在独立控制台核实服务，勿手动删除或改名。"
	case managedSnapshotCheck:
		return "UPD07", "未能核实受保护的备份。请检查磁盘空间、备份完整性和访问权限。"
	case managedStoreCheck:
		return "UPD08", "无法核对本机状态或交接记录。请保留现有登录和备份，勿复制或重置状态。"
	case managedAccessCheck:
		return "UPD09", "无法访问受保护的恢复目录。请使用本机管理员权限，保留原有权限设置。"
	case managedBusyCheck:
		return "UPD10", "另一次更新或恢复尚未结束。请先在原窗口完成操作，再重新检查。"
	case managedExpiredCheck:
		return "UPD11", "试用已超时或服务已重新启动。请在独立控制台核对回退结果。"
	case managedRollbackCheck:
		return "UPD12", "尚未核实旧版恢复运行。请使用独立控制台检查 VPN、服务及恢复记录。"
	case managedCompanionCheck:
		if notice, ok := desktopAdvice(err); ok {
			return "UPD13", notice.detail()
		}
		return "UPD13", "桌面组件不完整或正在使用。请先完成文件传输，保留原有文件和备份。"
	case managedTrialCheck:
		return "UPD14", "存在尚未确认的更新。可返回原窗口确认业务，或在此恢复旧版 Full。"
	case managedSilentCheck:
		return "UPD16", "启动时连续 12 秒没有收到有效响应。"
	case managedStartingCheck:
		return "UPD17", "网络服务在 60 秒内未能就绪。"
	case managedConflictCheck:
		return "UPD18", "启动时设备身份、网络或地址与更新前不一致。"
	case managedSignInCheck:
		return "UPD19", "网络服务要求重新登录或批准设备，已停止更新。请保留原有登录。"
	default:
		return "UPD15", "无法核实当前安装和恢复记录。请保留程序和备份，查看诊断日志。"
	}
}

func hasMaintenance(payload fs.FS) bool {
	if payload == nil {
		return false
	}
	fi, e := fs.Stat(payload, "Maintenance/"+release.Signature)
	return e == nil && fi.Mode().IsRegular() && fi.Size() == 64
}

func managedPending(ctx context.Context, p windowsfull.TrialPaths) string {
	return windowsfull.TrialLocation(ctx, filepath.Join(p.MaintenanceVault(), windowsfull.MaintenancePending), false)
}

// Always select the installed kind from MSI. A missing/damaged registration
// may block an upgrade but can never force a clean install over an old one.
func managedRoute(payload fs.FS) (windowsfull.ManagedKind, bool) {
	if !hasMaintenance(payload) {
		return "", false
	}
	owner, clean := registration(release.WindowsOwnerProduct), registration(windowsfull.CleanProduct)
	switch {
	case owner == productInstalled && clean == productMissing:
		return windowsfull.ManagedOwner, true
	case owner == productMissing && clean == productInstalled:
		return windowsfull.ManagedClean, true
	case owner == productMissing && clean == productMissing:
		return "", false
	default:
		return "", true
	}
}

// A pending update belongs to its original guard. Only an existing read
// or recovery can select the preceding operator. Never use it for a trial.
func maintenanceSlot(p windowsfull.TrialPaths, action, old, current string, configured windowsfull.TrialPaths) (windowsfull.TrialPaths, error) {
	switch action {
	case "managed-check", "managed-start", "managed-confirm", "managed-rollback":
		return p.Maintenance(), nil
	case "managed-current", "managed-recover":
		if configured != (windowsfull.TrialPaths{}) {
			if action == "managed-recover" && (configured == p.Maintenance() && current == "present" ||
				configured == p.CollectorMaintenance() && old == "present") {
				return configured, nil
			}
			break
		}
		if current == "missing" && old == "present" {
			return p.CollectorMaintenance(), nil
		}
		if current == "present" && (old == "missing" || action == "managed-current") {
			return p.Maintenance(), nil
		}
	}
	return windowsfull.TrialPaths{}, managedGuardCheck
}

func (k Keys) pinMaintenance(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, l *windowsfull.TrialLock, action string) (windowsfull.TrialPaths, error) {
	var configured windowsfull.TrialPaths
	if action == "managed-recover" && !windowsfull.GuardAbsent(windowsfull.MaintenanceService) {
		err := withGuardService(ctx, windowsfull.MaintenanceService, false, func(s *mgr.Service) error {
			cfg, e := s.Config()
			actions, a := s.RecoveryActions()
			if e == nil && a == nil {
				for _, slot := range []windowsfull.TrialPaths{p.Maintenance(), p.CollectorMaintenance()} {
					if windowsfull.ReliableRecovery(cfg, actions, slot.Recovery) {
						configured = slot
						return nil
					}
				}
			}
			return managedGuardCheck
		})
		if err != nil {
			return configured, managedGuardCheck
		}
	}
	slot, err := maintenanceSlot(p, action,
		windowsfull.TrialLocation(ctx, filepath.Dir(p.CollectorMaintenance().Recovery), true),
		windowsfull.TrialLocation(ctx, filepath.Dir(p.Maintenance().Recovery), true), configured)
	if err != nil {
		return slot, err
	}
	dir := filepath.Dir(slot.Recovery)
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || !windowsfull.TrialDirectory(ctx, admin, dir, false) || l.VerifyMaintenance(ctx, dir, public(k.Migration)) != nil {
		return slot, managedGuardCheck
	}
	if slot == p.CollectorMaintenance() {
		if windowsfull.ManifestDigest(ctx, dir) != prior25hMaintenance || !matchesMaintenance(ctx, dir) {
			return slot, managedGuardCheck
		}
	} else if windowsfull.ManifestDigest(ctx, dir) != targetMaintenance || !samePart(ctx, payload, "Maintenance", dir) {
		return slot, managedGuardCheck
	}
	return slot, ctx.Err()
}

func (k Keys) checkOwned(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, i inspection, l *windowsfull.TrialLock, source string) (recordedRun, error) {
	if !i.convertedCandidate() || !release.RefreshSource(source) || k.baseRecovery(ctx, l, p, source) != nil {
		return recordedRun{}, managedRecordCheck
	}
	if (p.UsesCollectorRecovery() || p.UsesRefreshRecovery()) && k.pinRefreshGuard(ctx, payload, p, l) != nil {
		return recordedRun{}, managedGuardCheck
	}
	if _, err := confirmedGuardian(ctx, p); err != nil {
		return recordedRun{}, managedGuardCheck
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || l.PinRecoveryVault(ctx, p, admin) != nil {
		return recordedRun{}, managedAccessCheck
	}
	run := readRecordedRun(ctx, p)
	if !proofFiles(ctx, p, run) || l.PinCommittedBackups(ctx, p, admin, run.id) != nil {
		return recordedRun{}, managedSnapshotCheck
	}
	if windowsfull.TrialLocation(ctx, filepath.Join(p.Private, "core-update.pending"), false) != "missing" {
		return recordedRun{}, managedBusyCheck
	}
	return run, ctx.Err()
}

// Verify the source on both sides of staging. Only this app's service and
// registration are eligible. In particular the retained stock route still
// requires its original signed program and its own operator.
func (k Keys) managedSource(parent context.Context, payload fs.FS, kind windowsfull.ManagedKind) (before updateBaseline, err error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	if !k.Valid() || k.Installer == "" || k.Migration == "" || !hasMaintenance(payload) {
		return before, errPackage
	}
	p, i, err := inspect(ctx)
	before.p = p
	if err != nil {
		return before, err
	}
	switch managedPending(ctx, p) {
	case "present":
		var pin windowsfull.TrialLock
		if _, e := k.pinMaintenance(ctx, payload, p, &pin, "managed-recover"); errors.Join(e, pin.Close()) != nil {
			return before, managedGuardCheck
		}
		return before, managedTrialCheck
	case "missing":
	default:
		return before, managedRecordCheck
	}
	if !windowsfull.GuardAbsent(windowsfull.MaintenanceService) {
		return before, managedBusyCheck
	}
	if i.transferInProgress || kind == "" || !windowsfull.ManagedRegistration(ctx, p, kind, false) {
		return before, managedProductCheck
	}
	if !p.RunningFull(ctx) {
		return before, managedServiceCheck
	}
	if windowsfull.TrialLocation(ctx, p.RefreshBackup(), true) != "missing" || windowsfull.TrialLocation(ctx, filepath.Join(p.MaintenanceVault(), windowsfull.MaintenanceCommitted), false) != "missing" {
		return before, managedRecordCheck
	}
	var l windowsfull.TrialLock
	defer func() { err = errors.Join(err, l.Close()) }()
	switch kind {
	case windowsfull.ManagedOwner:
		if _, _, e := l.VerifyPreservedTrial(ctx, p, public(k.Migration)); e != nil || !l.ProtectedFull() {
			return before, managedImageCheck
		}
		before.image = windowsfull.ManifestDigest(ctx, p.FullDir)
		if before.run, err = k.checkOwned(ctx, payload, p, i, &l, before.image); err != nil {
			return before, err
		}
	case windowsfull.ManagedClean:
		if !cleanDesktopCandidate(i) || windowsfull.TrialLocation(ctx, filepath.Dir(p.QualitySlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.PathSlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.Release25dSlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.CollectorSlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.RefreshSlot().Recovery), true) != "missing" {
			return before, managedProductCheck
		}
		id, _, _, e := l.VerifyClean(ctx, p, windowsupdate.Clean)
		if e != nil || !windowsfull.CleanSource(id) {
			return before, managedImageCheck
		}
		before.image = id
		if e := p.VerifyPastClean(ctx, id); e != nil {
			return before, managedRecordCheck
		}
	default:
		return before, managedProductCheck
	}
	if _, before.sample, err = fullSample(ctx, p); err != nil {
		return before, err
	}
	dir := (desktopHost{paths: p}).directory()
	switch windowsfull.TrialLocation(ctx, dir, true) {
	case "present":
		files, ok := desktopPayload(payload)
		if !ok {
			return before, errPackage
		}
		if pinDesktop(ctx, dir, files) != nil {
			rev, e := previousDesktop(ctx, dir)
			if e != nil || windowsfull.TrialLocation(ctx, dir+".previous-"+rev, true) != "missing" {
				return before, managedCompanionCheck
			}
		}
	case "missing":
	default:
		return before, managedCompanionCheck
	}
	return before, ctx.Err()
}

// The original recovery service remains unchanged on a converted machine.
// Its signed pairing is with the archive, not with the newly active image.
// A target-only installation without a managed commit follows the existing
// clean or directly-converted path instead.
func (k Keys) managedDesktop(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, i inspection, kind windowsfull.ManagedKind, l *windowsfull.TrialLock) (desktopHost, error) {
	var none desktopHost
	if managedPending(ctx, p) != "missing" || !windowsfull.ManagedRegistration(ctx, p, kind, false) {
		return none, managedProductCheck
	}
	switch kind {
	case windowsfull.ManagedOwner:
		if !i.convertedCandidate() || k.pinRefreshFull(ctx, payload, p, l) != nil {
			return none, managedImageCheck
		}
	case windowsfull.ManagedClean:
		if !cleanDesktopCandidate(i) {
			return none, managedProductCheck
		}
		id, _, _, err := l.VerifyClean(ctx, p, windowsupdate.Clean)
		if err != nil || id != windowsupdate.Clean {
			return none, managedImageCheck
		}
	default:
		return none, managedProductCheck
	}
	if err := k.managedStep(ctx, payload, p, "managed-current", ""); err != nil {
		return none, err
	}
	if !p.RunningFull(ctx) {
		return none, managedServiceCheck
	}
	return desktopHost{paths: p, migrated: kind == windowsfull.ManagedOwner, independent: true}, ctx.Err()
}

func (k Keys) stageMaintenance(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths) (err error) {
	dst := filepath.Dir(p.Maintenance().Recovery)
	switch windowsfull.TrialLocation(ctx, dst, true) {
	case "missing":
		err = withStage(ctx, filepath.Dir(p.FullDir), func(stage string) error {
			dir := filepath.Join(stage, "Maintenance")
			src, e := fs.Sub(payload, "Maintenance")
			if e != nil || newDir(ctx, dir, false) != nil || CopyPart(ctx, src, dir) != nil {
				return errPackage
			}
			var l windowsfull.TrialLock
			if errors.Join(l.VerifyMaintenance(ctx, dir, public(k.Migration)), l.Close()) != nil || !samePart(ctx, payload, "Maintenance", dir) {
				return managedGuardCheck
			}
			return moveNew(dir, dst)
		})
		if err != nil {
			return err
		}
	case "present":
	default:
		return managedAccessCheck
	}
	var l windowsfull.TrialLock
	_, err = k.pinMaintenance(ctx, payload, p, &l, "managed-check")
	return errors.Join(err, l.Close())
}

func (k Keys) stageClean(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths) error {
	dst := p.RefreshNext()
	check := func(path string) error {
		var l windowsfull.TrialLock
		id, _, _, e := l.VerifyClean(ctx, windowsfull.TrialPaths{FullDir: path}, windowsupdate.Clean)
		if errors.Join(e, l.Close()) != nil || id != windowsupdate.Clean {
			return managedImageCheck
		}
		return ctx.Err()
	}
	switch windowsfull.TrialLocation(ctx, dst, true) {
	case "present":
		return check(dst)
	case "missing":
	default:
		return managedAccessCheck
	}
	return withStage(ctx, filepath.Dir(p.FullDir), func(stage string) error {
		signed, full := filepath.Join(stage, "Clean"), filepath.Join(stage, "Full")
		part, err := fs.Sub(payload, "Clean")
		if err != nil || newDir(ctx, signed, false) != nil || newDir(ctx, full, true) != nil || CopyPart(ctx, part, signed) != nil {
			return errPackage
		}
		if err = k.cleanUpdateImage(ctx, signed, stage, full); err != nil {
			return err
		}
		if err = check(full); err != nil {
			return err
		}
		return moveNew(full, dst)
	})
}

func (k Keys) prepareManaged(ctx context.Context, payload fs.FS, kind windowsfull.ManagedKind) (updateBaseline, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	before, err := k.managedSource(ctx, payload, kind)
	p := before.p
	if err != nil {
		return before, err
	}
	if err = k.stageMaintenance(ctx, payload, p); err != nil {
		return before, err
	}
	if kind == windowsfull.ManagedClean {
		err = k.stageClean(ctx, payload, p)
	} else {
		err = k.stageRefreshPart(ctx, payload, p, true)
		if err == nil {
			next := p
			next.FullDir = p.RefreshNext()
			var pin windowsfull.TrialLock
			err = errors.Join(k.pinRefreshFull(ctx, payload, next, &pin), pin.Close())
		}
	}
	if err != nil {
		return before, err
	}
	return before, k.managedStep(ctx, payload, p, "managed-check", "")
}

var updateID = regexp.MustCompile("^[0-9a-f]{32}$")

func managedArgs(action, id string) []string {
	switch action {
	case "managed-current", "managed-check":
		if id == "" {
			return []string{"windows", action}
		}
	case "managed-recover":
		if id == "" {
			return []string{"windows", action, "--recovery-console"}
		}
	case "managed-start", "managed-rollback":
		if updateID.MatchString(id) {
			return []string{"windows", action, id, "--recovery-console"}
		}
	case "managed-confirm":
		if updateID.MatchString(id) {
			return []string{"windows", action, id, "--business-verified"}
		}
	}
	return nil
}

func (k Keys) managedStep(parent context.Context, payload fs.FS, p windowsfull.TrialPaths, action, id string) (err error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	local, e := windowsfull.LocalTrialPaths()
	args := managedArgs(action, id)
	if e != nil || len(args) == 0 || local.Maintenance() != p.Maintenance() {
		return errChanged
	}
	if p, err = k.pinMaintenance(ctx, payload, local, &pins, action); err != nil {
		return err
	}
	child := exec.CommandContext(ctx, p.Recovery, args...)
	child.Dir = filepath.Dir(p.Recovery)
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return runUpdateOperator(ctx, child, action)
}
