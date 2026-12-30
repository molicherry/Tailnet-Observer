//go:build windows && amd64

package winsetup

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

func ownershipStage(p windowsfull.TrialPaths) string {
	return filepath.Join(filepath.Dir(p.FullDir), release.WindowsOwnerStage)
}

func hasOwnershipMSI(payload fs.FS) bool {
	if payload == nil {
		return false
	}
	entries, e := fs.ReadDir(payload, "Ownership")
	if e != nil || len(entries) != 1 || entries[0].Name() != release.WindowsOwnerMSI || !entries[0].Type().IsRegular() {
		return false
	}
	info, err := entries[0].Info()
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 2<<20
}

func noService(ctx context.Context) (absent bool) {
	if ctx.Err() != nil {
		return false
	}
	manager, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		return false
	}
	defer func() {
		if windows.CloseServiceHandle(manager) != nil {
			absent = false
		}
	}()
	service, e := windows.UTF16PtrFromString("Tailscale")
	if e != nil {
		return false
	}
	h, e := windows.OpenService(manager, service, windows.SERVICE_QUERY_STATUS)
	if e == nil {
		if windows.CloseServiceHandle(h) != nil {
			return false
		}
		return false
	}
	return errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST)
}

func waitOwnership(parent context.Context, limit time.Duration, check func(context.Context) bool) error {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	for ctx.Err() == nil {
		if check(ctx) && ctx.Err() == nil {
			return nil
		}
		select {
		case <-time.After(450 * time.Millisecond):
		case <-ctx.Done():
			return errIdentity
		}
	}
	return errIdentity
}

func (proof ownershipEvidence) unchangedStore(ctx context.Context) error {
	p := proof.host.paths
	if readRecordedRun(ctx, p) != proof.run || !proofFiles(ctx, p, proof.run) || proof.checkStore(ctx) != nil {
		return errHandoff
	}
	if state, e := confirmedGuardian(ctx, p); e != nil || state != proof.guard {
		return errHandoff
	}
	return ctx.Err()
}

func (proof ownershipEvidence) beforeRemoval(ctx context.Context) error {
	p := proof.host.paths
	if err := proof.unchangedStore(ctx); err != nil {
		return err
	}
	if err := stockRegistered(ctx, p, proof.run.version); err != nil {
		return err
	}
	if err := stockClientIdle(ctx, p); err != nil {
		return err
	}
	id, sample, e := fullSample(ctx, p)
	if e != nil || id != proof.owner || !networkPreserved(proof.sample, sample, time.Now()) {
		return errIdentity
	}
	return ctx.Err()
}

func (proof ownershipEvidence) checkGap(ctx context.Context) error {
	p := proof.host.paths
	if waitOwnership(ctx, 10*time.Second, noService) != nil {
		return errOwnership
	}
	if !p.StockFilesAbsent(ctx, proof.run.version) {
		return errProduct
	}
	return proof.unchangedStore(ctx)
}

func (proof ownershipEvidence) verifyLive(ctx context.Context) error {
	p := proof.host.paths
	if err := proof.unchangedStore(ctx); err != nil {
		return err
	}
	return waitOwnership(ctx, 55*time.Second, func(c context.Context) bool {
		_, sample, e := fullSample(c, p)
		return e == nil && networkPreserved(proof.sample, sample, time.Now())
	})
}

func (proof ownershipEvidence) reconcile(ctx context.Context, committing bool) error {
	p := proof.host.paths
	if committing {
		if !ownerRegistered(ctx, p) {
			return errProduct
		}
	} else if err := stockRegistered(ctx, p, proof.run.version); err != nil {
		return err
	}
	return proof.verifyLive(ctx)
}

// The MSI marker exists only during one explicitly requested conversion.
// Never reuse an existing stage, follow a replacement, or recursively
// remove anything in this fixed location. A crash requires inspection.
func withOwnerMarker(ctx context.Context, p windowsfull.TrialPaths, run func() error) (err error) {
	marker := ownershipStage(p)
	if newDir(ctx, marker, false) != nil {
		return errOwnerStage
	}
	created, e := directoryID(marker)
	if e != nil {
		return errOwnerStage
	}
	defer func() {
		after, e := directoryID(marker)
		if e != nil || !os.SameFile(created, after) || os.Remove(marker) != nil {
			err = errors.Join(err, errOwnerStage)
		}
	}()
	return run()
}

func (k Keys) adoptVerified(parent context.Context, payload fs.FS, proof ownershipEvidence, choice route) (result ownershipResult, err error) {
	if choice != takeOwnership || !windows.GetCurrentProcessToken().IsElevated() || !hasOwnershipMSI(payload) || !proof.host.migrated || proof.host.independent {
		return noOwnershipChange, errOwnership
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	if err := checkOwnershipReboot(ctx); err != nil {
		return noOwnershipChange, err
	}
	p := proof.host.paths
	local, e := windowsfull.LocalTrialPaths()
	if e != nil || local.RecoverySlot(p.UsesUpdatedRecovery()) != p && local.QualitySlot() != p && local.PathSlot() != p && local.Release25dSlot() != p && local.CollectorSlot() != p && local.RefreshSlot() != p {
		return noOwnershipChange, errChanged
	}
	admin, e := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if e != nil {
		return noOwnershipChange, errHandoff
	}
	wizard, e := lockRecoveryFor(ctx, p, admin, "wizard.lock", journalPresent)
	if e != nil {
		return noOwnershipChange, errGuardBusy
	}
	defer func() { err = errors.Join(err, wizard.Close()) }()
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	now, e := k.ownershipProof(ctx, payload, proof.host, &lock)
	if e != nil || !proof.unchanged(now) {
		return noOwnershipChange, errors.Join(errChanged, e)
	}
	part, e := fs.Sub(payload, "Ownership")
	if e != nil {
		return noOwnershipChange, errPackage
	}
	err = withStage(ctx, filepath.Dir(p.FullDir), func(dir string) (failure error) {
		var pin windowsfull.TrialLock
		defer func() { failure = errors.Join(failure, pin.Close()) }()
		if CopyPart(ctx, part, dir) != nil || pin.PinOwnershipPackage(ctx, dir, admin) != nil {
			return errPackage
		}
		path := filepath.Join(dir, release.WindowsOwnerMSI)
		want, e1 := fs.ReadFile(part, release.WindowsOwnerMSI)
		got, e2 := os.ReadFile(path)
		if e1 != nil || e2 != nil || !bytes.Equal(got, want) {
			return errPackage
		}
		t := msiTransaction{path: path, original: proof.run.version}
		return withOwnerMarker(ctx, p, func() error {
			restore := rollbackService{proof: proof}
			f := ownershipFlow{
				before: func(c context.Context) error {
					if !windowsfull.TrialDirectory(c, admin, ownershipStage(p), false) {
						return errOwnerStage
					}
					return c.Err()
				},
				start: t.start, owned: t.owned, check: restore.capture,
				remove: t.remove, vacant: proof.checkGap, adopt: t.adopt,
				verify: proof.verifyLive, end: t.end, close: t.close, resume: restore.resume, reconcile: proof.reconcile,
			}
			var transactionErr error
			result, transactionErr = f.transfer(ctx, choice)
			if result == ownershipCommitted && transactionErr == nil {
				result, transactionErr = proof.finish(ctx, result)
			}
			return transactionErr
		})
	})
	return result, err
}

func ownershipAdvice(err error) string {
	switch {
	case errors.Is(err, errOwnerReboot):
		return "OWN12   Windows 有待重启处理的文件。请保存工作，正常重启后重新检查。不要手动清除系统标记。"
	case errors.Is(err, errOwnerRebootCheck):
		return "OWN13   无法核实 Windows 待重启状态。请检查系统权限和更新状态，保留原安装。"
	case errors.Is(err, errOwnerRestart):
		return "OWN11   安装已回退，未能确认原有 Full 服务恢复运行。请在独立控制台核对服务、节点和连接，勿重复卸载。"
	case errors.Is(err, errOwnerReceipt):
		return "OWN10   未能将本次确认和已提交的迁移记录对应起来。未执行原版卸载。"
	case errors.Is(err, errOwnerStage):
		return "OWN01   发现未清理的转换目录，或无法验证目录权限。请核对上次安装结果。"
	case errors.Is(err, errManaged):
		return "OWN02   请核对原版安装来源和系统策略。无法排除其他用户或管理策略接管，或系统不允许安装回滚。"
	case errors.Is(err, errProduct):
		return "OWN03   未能核实安装登记、原版文件或签名。支持官方 x64 1.106.6 独立 MSI 和 1.104.7 EXE 捆绑包。"
	case errors.Is(err, errBundleCheck):
		return "OWN08   无法核实官方安装包、缓存、签名或安装依赖。请保留现有程序，勿自行删除安装记录。"
	case errors.Is(err, errBundlePending):
		return "OWN09   独立 Full 已运行，官方安装包尚未确认卸载完成。请保留备份并通过安装包复查。"
	case errors.Is(err, errHandoff):
		return "OWN04   请核对已确认的迁移记录、两份备份、恢复服务和当前身份文件。仅适用于保留身份的迁移。"
	case errors.Is(err, errIdentity):
		return "OWN05   无法确认节点身份、网络地址或策略。请先核对连接和无人值守设置，再检查是否启用了额外网络服务。"
	case errors.Is(err, errOwnerBusy):
		return "OWN06   有其他用户或无法确认归属的官方客户端正在运行。请在该会话结束后重试。"
	}
	if detail := problemMessage(err); detail != "" {
		return detail
	}
	return "OWN07   未能核对安装事务和服务归属。请在独立控制台查看诊断日志及 Windows Installer 事件。"
}

func (k Keys) convertInstallation(ctx context.Context, payload fs.FS, h desktopHost) (desktopHost, error) {
	var proof ownershipEvidence
	e := showProgress(ctx, "正在检查独立安装条件", "正在检查原版安装来源、恢复材料和本机网络状态。检查期间不会切换 VPN。", func() error {
		if e := checkOwnershipReboot(ctx); e != nil {
			return e
		}
		var err error
		proof, err = k.reviewOwnership(ctx, payload, h)
		return err
	})
	page := setupSteps{page: ownershipStep, eligible: takeOwnership, migrated: h.migrated, independent: h.independent, canAdopt: e == nil}
	if e != nil {
		page.finding = customerText(ownershipAdvice(e))
	}
	choice, err := showSteps(ctx, page)
	if err != nil || choice == "" {
		return h, err
	}
	if !page.availableConversion() || choice != takeOwnership {
		return h, errOwnership
	}
	return k.completeConversion(ctx, payload, proof)
}

func (k Keys) completeConversion(ctx context.Context, payload fs.FS, proof ownershipEvidence) (desktopHost, error) {
	h := proof.host
	var result ownershipResult
	err := showProgress(ctx, "正在转为独立安装", "正在交接网络服务并卸载原版。完成后会再次检查节点、分配地址和网络策略。\r\n\r\n请勿手动启动、停止或卸载任何 VPN 程序。", func() error {
		var failure error
		result, failure = k.adoptVerified(ctx, payload, proof, takeOwnership)
		return failure
	})
	if result == ownershipCommitted && err == nil {
		next, e := k.verifiedHost(ctx, payload)
		if e == nil && next.migrated && next.independent && next.paths == h.paths {
			_, e = Dialog("独立安装已完成。已核对网络服务、节点身份、地址和策略。请确认常用业务和远程连接。原有备份仍保留。", windows.MB_ICONINFORMATION)
			return next, e
		}
		result = ownershipUncertain
	}
	message := "未能确认最终状态。请通过独立控制台检查服务和网络，需要时使用系统快照。请勿再次卸载、转换或重新登录。"
	if result == ownershipRolledBack {
		message = "转换未完成。已核实原安装登记和 Full 连接恢复。请检查远程连接与常用业务。"
	} else if result == ownershipBundlePending {
		message = "已核实独立服务、身份和连接。请勿手动卸载原版或重新迁移。"
	} else if result == noOwnershipChange {
		message = "未执行转换。已保留原有程序和备份。"
	}
	_, warn := Dialog(message+"\n\n"+ownershipAdvice(err), windows.MB_ICONWARNING)
	return h, errors.Join(ErrExplained, warn)
}
