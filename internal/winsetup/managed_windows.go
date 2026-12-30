//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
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
)

// Message keys are a closed vocabulary, not formatted errors from the OS
// or subprocess. The same guidance appears on the page and in the report.
func managedAdvice(err error) (string, string) {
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
		}
	}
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

func (k Keys) pinMaintenance(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, l *windowsfull.TrialLock) error {
	dir := filepath.Dir(p.Maintenance().Recovery)
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || !windowsfull.TrialDirectory(ctx, admin, dir, false) || l.VerifyMaintenance(ctx, dir, public(k.Migration)) != nil || !samePart(ctx, payload, "Maintenance", dir) {
		return managedGuardCheck
	}
	return ctx.Err()
}

func (k Keys) checkOwned(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, i inspection, l *windowsfull.TrialLock, source string) error {
	if !i.convertedCandidate() || !release.RefreshSource(source) || k.baseRecovery(ctx, l, p, source) != nil {
		return managedRecordCheck
	}
	if p.UsesRefreshRecovery() && k.pinRefreshGuard(ctx, payload, p, l) != nil {
		return managedGuardCheck
	}
	if _, err := confirmedGuardian(ctx, p); err != nil {
		return managedGuardCheck
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || l.PinRecoveryVault(ctx, p, admin) != nil {
		return managedAccessCheck
	}
	run := readRecordedRun(ctx, p)
	if !proofFiles(ctx, p, run) || l.PinCommittedBackups(ctx, p, admin, run.id) != nil {
		return managedSnapshotCheck
	}
	if windowsfull.TrialLocation(ctx, filepath.Join(p.Private, "core-update.pending"), false) != "missing" {
		return managedBusyCheck
	}
	return ctx.Err()
}

// Verify the source on both sides of staging. Only this app's service and
// registration are eligible. In particular the retained stock route still
// requires its original signed program and its own operator.
func (k Keys) managedSource(parent context.Context, payload fs.FS, kind windowsfull.ManagedKind) (p windowsfull.TrialPaths, err error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	if !k.Valid() || k.Installer == "" || k.Migration == "" || !hasMaintenance(payload) {
		return p, errPackage
	}
	var i inspection
	p, i, err = inspect(ctx)
	if err != nil {
		return p, err
	}
	switch managedPending(ctx, p) {
	case "present":
		var pin windowsfull.TrialLock
		if e := errors.Join(k.pinMaintenance(ctx, payload, p, &pin), pin.Close()); e != nil {
			return p, managedGuardCheck
		}
		return p, managedTrialCheck
	case "missing":
	default:
		return p, managedRecordCheck
	}
	if !windowsfull.GuardAbsent(windowsfull.MaintenanceService) {
		return p, managedBusyCheck
	}
	if i.transferInProgress || kind == "" || !windowsfull.ManagedRegistration(ctx, p, kind, false) {
		return p, managedProductCheck
	}
	if !p.RunningFull(ctx) {
		return p, managedServiceCheck
	}
	if windowsfull.TrialLocation(ctx, p.RefreshBackup(), true) != "missing" || windowsfull.TrialLocation(ctx, filepath.Join(p.MaintenanceVault(), windowsfull.MaintenanceCommitted), false) != "missing" {
		return p, managedRecordCheck
	}
	var l windowsfull.TrialLock
	defer func() { err = errors.Join(err, l.Close()) }()
	switch kind {
	case windowsfull.ManagedOwner:
		if _, _, e := l.VerifyPreservedTrial(ctx, p, public(k.Migration)); e != nil || !l.ProtectedFull() {
			return p, managedImageCheck
		}
		if err = k.checkOwned(ctx, payload, p, i, &l, windowsfull.ManifestDigest(ctx, p.FullDir)); err != nil {
			return p, err
		}
	case windowsfull.ManagedClean:
		if !cleanDesktopCandidate(i) || windowsfull.TrialLocation(ctx, filepath.Dir(p.QualitySlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.PathSlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.Release25dSlot().Recovery), true) != "missing" ||
			windowsfull.TrialLocation(ctx, filepath.Dir(p.RefreshSlot().Recovery), true) != "missing" {
			return p, managedProductCheck
		}
		id, _, _, e := l.VerifyClean(ctx, p, windowsupdate.Clean)
		if e != nil || !windowsfull.CleanSource(id) {
			return p, managedImageCheck
		}
		if e := p.VerifyPastClean(ctx, id); e != nil {
			return p, managedRecordCheck
		}
	default:
		return p, managedProductCheck
	}
	if _, _, e := fullSample(ctx, p); e != nil {
		return p, e
	}
	dir := (desktopHost{paths: p}).directory()
	switch windowsfull.TrialLocation(ctx, dir, true) {
	case "present":
		files, ok := desktopPayload(payload)
		if !ok {
			return p, errPackage
		}
		if pinDesktop(ctx, dir, files) != nil {
			rev, e := previousDesktop(ctx, dir)
			if e != nil || windowsfull.TrialLocation(ctx, dir+".previous-"+rev, true) != "missing" {
				return p, managedCompanionCheck
			}
		}
	case "missing":
	default:
		return p, managedCompanionCheck
	}
	return p, ctx.Err()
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
	return errors.Join(k.pinMaintenance(ctx, payload, p, &l), l.Close())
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

func (k Keys) prepareManaged(ctx context.Context, payload fs.FS, kind windowsfull.ManagedKind) (windowsfull.TrialPaths, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	p, err := k.managedSource(ctx, payload, kind)
	if err != nil {
		return p, err
	}
	if err = k.stageMaintenance(ctx, payload, p); err != nil {
		return p, err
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
		return p, err
	}
	return p, k.managedStep(ctx, payload, p, "managed-check", "")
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
	p = local.Maintenance()
	if err = k.pinMaintenance(ctx, payload, p, &pins); err != nil {
		return err
	}
	child := exec.CommandContext(ctx, p.Recovery, args...)
	child.Dir = filepath.Dir(p.Recovery)
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out statusBuffer
	defer clear(out.b[:])
	child.Stdout = &out
	err = child.Run()
	result := strings.TrimSpace(string(out.b[:out.n]))
	if err != nil || ctx.Err() != nil || result != action+" verified" {
		if code, ok := strings.CutPrefix(result, "managed "); ok {
			switch reason := managedProblem(code); reason {
			case managedRecordCheck, managedProductCheck, managedImageCheck, managedLoginCheck, managedBusyCheck, managedGuardCheck, managedNetworkCheck, managedServiceCheck, managedSnapshotCheck, managedAccessCheck, managedExpiredCheck, managedStoreCheck, managedRollbackCheck:
				return reason
			}
		}
		return managedRecordCheck
	}
	return nil
}
