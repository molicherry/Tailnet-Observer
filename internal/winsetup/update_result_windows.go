//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Neither stderr nor an arbitrary child message is a customer diagnostic.
// Require the matching command, exit status and exactly one complete record.
func runUpdateOperator(ctx context.Context, child *exec.Cmd, action string) error {
	var out statusBuffer
	defer clear(out.b[:])
	child.Stdout = &out
	err := child.Run()
	exit := 0
	if err != nil {
		var failure *exec.ExitError
		if !errors.As(err, &failure) {
			return managedRecordCheck
		}
		exit = failure.ExitCode()
	}
	if ctx.Err() != nil || out.n == len(out.b) {
		return managedRecordCheck
	}
	return updateResult(action, exit, out.b[:out.n])
}

func updateResult(action string, exit int, data []byte) error {
	var family string
	switch action {
	case "managed-check", "managed-start", "managed-confirm", "managed-rollback", "managed-current", "managed-recover":
		family = "managed "
	case "update-check", "update-start", "update-confirm", "update-rollback":
		family = "update "
	default:
		return managedRecordCheck
	}
	line, ok := strings.CutSuffix(string(data), "\n")
	if !ok {
		return managedRecordCheck
	}
	line = strings.TrimSuffix(line, "\r")
	if exit == 0 && line == action+" verified" {
		return nil
	}
	code, ok := strings.CutPrefix(line, family)
	if !ok || exit != 1 {
		return managedRecordCheck
	}
	switch reason := managedProblem(code); reason {
	case managedProductCheck, managedImageCheck, managedLoginCheck, managedBusyCheck, managedGuardCheck,
		managedNetworkCheck, managedServiceCheck, managedSnapshotCheck, managedAccessCheck, managedExpiredCheck,
		managedStoreCheck, managedRollbackCheck, managedSilentCheck, managedStartingCheck, managedConflictCheck, managedSignInCheck:
		return reason
	}
	return managedRecordCheck
}

// Retain only in memory while the wizard is open. A restart changes the
// process instance. It must not change the original installation or network.
type updateBaseline struct {
	p      windowsfull.TrialPaths
	run    recordedRun
	image  string
	sample localSample
}

func (before updateBaseline) sameInstallation(after updateBaseline, kind windowsfull.ManagedKind) bool {
	if before.p.FullDir == "" || before.p != after.p || before.image != after.image || before.run != after.run {
		return false
	}
	switch kind {
	case windowsfull.ManagedClean:
		return before.run == (recordedRun{}) && windowsfull.CleanSource(before.image)
	case "", windowsfull.ManagedOwner:
		return before.run.phase == "committed" && backupName.MatchString(before.run.id+".handoff") &&
			release.CanPreserveWindows(before.run.version) && release.RefreshSource(before.image)
	default:
		return false
	}
}

func (before updateBaseline) sameOriginal(after updateBaseline, kind windowsfull.ManagedKind, now time.Time) bool {
	return before.sameInstallation(after, kind) && networkPreserved(before.sample, after.sample, now)
}

// Reopening a prepared update is read-only. Verify the original receipt,
// signed images and live identity again, without issuing another rollback.
func (k Keys) verifyOriginalUpdate(parent context.Context, payload fs.FS, kind windowsfull.ManagedKind, before updateBaseline) (err error) {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	if kind == "" {
		var lock windowsfull.TrialLock
		defer func() { err = errors.Join(err, lock.Close()) }()
		after, e := k.checkRefresh(ctx, payload, &lock)
		if e != nil || !before.sameOriginal(after.updateBaseline, kind, time.Now()) {
			return managedRollbackCheck
		}
		return k.refreshStep(ctx, payload, before.p, "update-check")
	}
	if err = waitRetired(ctx); err != nil {
		return err
	}
	after, err := k.managedSource(ctx, payload, kind)
	if err != nil || !before.sameOriginal(after, kind, time.Now()) {
		return managedRollbackCheck
	}
	return k.managedStep(ctx, payload, before.p, "managed-check", "")
}

const unverifiedUpdate = "暂时无法确认旧版是否已恢复。请保留程序和备份，先不要重复安装、切换服务或重新登录。\r\n\r\n如 VPN 无法连接，请通过本机或独立控制台检查恢复服务。"

func (t *attemptTrace) updateFailure(code, note string) {
	if t != nil {
		t.add(stepFailed)
		(*t)[len(*t)-1].detail = code + "　" + note
	}
}

// Report what stopped the attempt separately from the later recheck. Advice
// for a failed preflight can be misleading once the old core is back online.
func updateExplanation(cause error) string {
	switch managedIssue(cause) {
	case managedProductCheck:
		return "安装登记与程序所在位置不一致。"
	case managedImageCheck:
		return "未能核实更新所需的文件、版本或签名。"
	case managedServiceCheck:
		return "未能确认网络服务按预期运行。"
	case managedNetworkCheck:
		return "更新时未能确认设备身份和网络设置保持一致。"
	case managedLoginCheck:
		return "更新时未能确认无人值守已开启。"
	case managedGuardCheck:
		return "更新时未能确认恢复服务已就绪。"
	case managedSnapshotCheck:
		return "未能核实更新前的备份。"
	case managedStoreCheck:
		return "未能核实设备状态或交接记录。"
	case managedAccessCheck:
		return "更新时无法访问受保护的恢复目录。"
	case managedBusyCheck:
		return "更新时有其他安装或恢复操作正在进行。"
	case managedExpiredCheck:
		return "试用已超时，或服务在试用期间重新启动。"
	case managedRollbackCheck:
		return "第一次恢复检查没有完成。"
	case managedCompanionCheck:
		return "更新时桌面客户端正在使用或文件不完整。"
	case managedTrialCheck:
		return "发现另一项未确认的更新。"
	case managedSilentCheck, managedStartingCheck, managedConflictCheck, managedSignInCheck:
		_, explanation := managedAdvice(cause)
		return explanation
	default:
		return "这次更新没有完成，未能核实具体原因。"
	}
}

func unknownUpdateResult(cause error, trace *attemptTrace) string {
	code, _ := managedAdvice(cause)
	explanation := updateExplanation(cause)
	if cause == errUpdateDeclined {
		explanation = "未收到保留新版的确认。"
	}
	trace.updateFailure(code, explanation+" 尚未核实原有 Full 已恢复。")
	return explanation + "\r\n\r\n" + unverifiedUpdate
}

func originalResult(cause error, trace *attemptTrace) setupSteps {
	s := setupSteps{page: originalOnlineStep}
	if cause == errUpdateDeclined {
		s.finding = "本次更新没有保留。原来的连接和设置已恢复。"
		return s
	}
	s.finding = updateExplanation(cause)
	if trace != nil {
		code, _ := managedAdvice(cause)
		trace.updateFailure(code, s.finding)
		trace.add(stepOriginalVerified)
	}
	if managedIssue(cause) == managedRollbackCheck {
		s.finding += "随后已确认原来的连接正常。"
	}
	return s
}

func offerOriginalResult(ctx context.Context, cause error, trace *attemptTrace, logNow func(context.Context) error) error {
	page := originalResult(cause, trace)
	for {
		choice, err := showSteps(ctx, page)
		if err != nil {
			return err
		}
		if choice != details {
			if cause == errUpdateDeclined {
				return nil
			}
			return ErrExplained
		}
		if err := logNow(ctx); err != nil {
			return err
		}
	}
}
