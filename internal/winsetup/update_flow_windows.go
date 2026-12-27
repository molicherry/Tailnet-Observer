//go:build windows && amd64

package winsetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"io/fs"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Keep validation, permission to take down the network, and the decision to
// keep the replacement separate. Neither a successful check nor dismissing
// the setup window constitutes permission to commit.
type updateSession struct {
	origin                            updateOrigin
	ask                               func(context.Context, setupSteps) (route, error)
	stage, switchCore, keep, rollback func(context.Context) error
}

var errUpdateDeclined = errors.New("Full update rolled back at user request")
var errUpdateStopped = errors.New("Full update stopped before switch")

func (s updateSession) execute(ctx context.Context) error {
	if err := s.stage(ctx); err != nil {
		return errors.Join(errUpdateStopped, err)
	}
	choice, err := s.ask(ctx, setupSteps{origin: s.origin, page: updateSwitchStep, eligible: switchUpdate})
	if err != nil || choice != switchUpdate {
		return err
	}
	// The operator starts the authoritative boot-bound window later. Starting
	// the display timer first conservatively includes the switching time.
	deadline := time.Now().Add(15 * time.Minute)
	if err = s.switchCore(ctx); err != nil {
		return err
	}
	choice, err = s.ask(ctx, setupSteps{origin: s.origin, page: updateKeepStep, eligible: keepUpdate, deadline: deadline})
	if err == nil && choice == keepUpdate && time.Now().Before(deadline) && ctx.Err() == nil {
		if err = s.keep(ctx); err == nil {
			return nil
		}
	}
	// Never infer rollback from a missing confirmation. If the command replies
	// late or a second window finished first, ask the watchdog and re-attest.
	rollback, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer stop()
	if e := s.rollback(rollback); e != nil {
		return errors.Join(managedRollbackCheck, e, err)
	}
	return errors.Join(errUpdateDeclined, err)
}

// A stand-alone MSI can have a shortcut into Full itself. The integrated
// installer uses a separate Desktop directory. Refuse ambiguous sessions
// and never target another copy by process name alone.
func (k Keys) closeUpdateClient(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths, origin updateOrigin) error {
	local, err := windowsfull.LocalTrialPaths()
	if err != nil || local.FullDir != p.FullDir || !p.RunningFull(ctx) {
		return checkFullHost
	}
	companion := (desktopHost{paths: p}).directory()
	location := windowsfull.TrialLocation(ctx, companion, true)
	if location != "missing" && location != "present" {
		return errDesktop
	}
	if idleDesktop(p.FullDir) != nil {
		if location == "present" && idleDesktop(companion) != nil {
			return errDesktopBusy
		}
		wait, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		var pins windowsfull.TrialLock
		if !k.pinBundledClient(wait, p, origin, &pins) {
			return errors.Join(checkOldDesktop, pins.Close())
		}
		if !p.RunningFull(wait) {
			return errors.Join(checkFullHost, pins.Close())
		}
		if err := errors.Join(exitDesktopProcess(wait, p.FullDir), pins.Close()); err != nil {
			return err
		}
		if err := waitDesktopIdle(wait, p.FullDir); err != nil {
			return err
		}
	}
	if err := closeCompanion(ctx, payload, p); err != nil {
		return err
	}
	if err := idleDesktop(p.FullDir); err != nil {
		return err
	}
	if location == "present" {
		if err := idleDesktop(companion); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (k Keys) pinBundledClient(ctx context.Context, p windowsfull.TrialPaths, origin updateOrigin, pins *windowsfull.TrialLock) bool {
	if !k.Valid() || pins == nil {
		return false
	}
	switch origin {
	case cleanUpdate:
		id, _, _, err := pins.VerifyClean(ctx, p, windowsupdate.Clean)
		return err == nil && windowsfull.CleanSource(id)
	case retainedUpdate, convertedUpdate:
		if k.Migration == "" {
			return false
		}
		_, _, err := pins.VerifyPreservedTrial(ctx, p, public(k.Migration))
		return err == nil && pins.ProtectedFull() && release.RefreshSource(windowsfull.ManifestDigest(ctx, p.FullDir))
	default:
		return false
	}
}

func closeCompanion(ctx context.Context, payload fs.FS, p windowsfull.TrialPaths) error {
	dir := (desktopHost{paths: p}).directory()
	if windowsfull.TrialLocation(ctx, dir, true) == "missing" {
		return nil
	}
	if rev, err := previousDesktop(ctx, dir); err == nil {
		if idleDesktop(dir) == nil {
			return nil
		}
		return closePriorDesktop(ctx, dir, rev)
	}
	// A desktop-only update may already have installed this exact release.
	// Authorize normal exit only while the signed directory is pinned.
	files, ok := desktopPayload(payload)
	if !ok || pinDesktop(ctx, dir, files) != nil {
		return errDesktop
	}
	if idleDesktop(dir) == nil {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var l windowsfull.TrialLock
	if l.PinDesktop(wait, dir, files) != nil {
		return errors.Join(checkOldDesktop, l.Close())
	}
	if !p.RunningFull(wait) {
		return errors.Join(checkFullHost, l.Close())
	}
	if err := errors.Join(exitDesktopProcess(wait, dir), l.Close()); err != nil {
		return err
	}
	return waitDesktopIdle(wait, dir)
}

func waitRetired(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if windowsfull.GuardAbsent(windowsfull.MaintenanceService) {
			return nil
		}
		select {
		case <-ctx.Done():
			return managedGuardCheck
		case <-tick.C:
		}
	}
}

func (k Keys) offerUpdate(ctx context.Context, payload fs.FS, origin updateOrigin, kind windowsfull.ManagedKind, logNow func(context.Context) error, trace *attemptTrace) error {
	var p windowsfull.TrialPaths
	managed := origin != retainedUpdate
	var problem error
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errChanged
	}
	id := hex.EncodeToString(nonce[:])
	for {
		page := setupSteps{origin: origin, page: updateStep, eligible: prepareUpdate}
		if problem == nil && managed {
			p, problem = k.managedSource(ctx, payload, kind)
		}
		if errors.Is(problem, managedTrialCheck) && kind != "" {
			page.page, page.eligible = updateUndoStep, undoUpdate
		} else if problem != nil {
			code, advice := managedAdvice(problem)
			page.eligible, page.finding = blocked, code+"　"+advice
		}
		choice, err := showSteps(ctx, page)
		if err != nil {
			return err
		}
		switch choice {
		case details:
			if err = logNow(ctx); err != nil {
				return err
			}
			continue
		case recheck:
			// The other window may have committed or finished a rollback.
			// Drop our nonce, source and consent. Route from a fresh inspection.
			return errRecheck
		case undoUpdate:
			if !managed || page.page != updateUndoStep {
				return errChanged
			}
			err = showProgress(ctx, "正在恢复旧版 Full", "正在核对上次更新的记录和备份。请勿手动切换服务。", func() error {
				if e := k.managedStep(ctx, payload, p, "managed-recover", ""); e != nil {
					return e
				}
				return waitRetired(ctx)
			})
			if err != nil {
				return refreshWarning()
			}
			return restoredNotice()
		case prepareUpdate:
			if problem != nil || !page.updateAllowed() {
				return errChanged
			}
		default:
			return nil
		}
		break
	}
	call := func(c context.Context, verb string) error {
		if !managed {
			return k.refreshStep(c, payload, p, "update-"+verb)
		}
		err := k.managedStep(c, payload, p, "managed-"+verb, id)
		if verb != "start" && err == nil {
			return waitRetired(c)
		}
		return err
	}
	completed := false
	session := updateSession{
		origin: origin, ask: showSteps,
		stage: func(c context.Context) error {
			return showProgress(c, "正在准备更新", "核对程序签名、服务、设备身份和恢复材料。\r\n\r\n网络服务仍在运行，请稍候。", func() error {
				var err error
				if managed {
					p, err = k.prepareManaged(c, payload, kind)
					return err
				}
				p, err = k.prepareRefresh(c, payload)
				if err != nil {
					return err
				}
				return k.refreshStep(c, payload, p, "update-check")
			})
		},
		switchCore: func(c context.Context) error {
			return showProgress(c, "正在更新网络核心", "正在请求旧客户端退出、保护当前状态并验证新版连接。\r\n\r\n请勿手动停止服务或重新登录。", func() error {
				if err := k.closeUpdateClient(c, payload, p, origin); err != nil {
					return errors.Join(errUpdateStopped, err)
				}
				return call(c, "start")
			})
		},
		keep: func(c context.Context) error {
			err := showProgress(c, "正在确认更新", "再次核实设备身份、地址和网络设置，保存本次确认。", func() error { return call(c, "confirm") })
			completed = err == nil
			return err
		},
		rollback: func(c context.Context) error {
			return showProgress(c, "正在恢复旧版 Full", "保留当前设备身份，恢复旧版程序并核对连接。", func() error {
				if err := call(c, "rollback"); err != nil {
					// A timeout or reboot may have already reverted the trial.
					if !managed || waitRetired(c) != nil {
						return err
					}
					if _, e := k.managedSource(c, payload, kind); e != nil {
						return err
					}
				}
				return nil
			})
		},
	}
	err := session.execute(ctx)
	if errors.Is(err, errUpdateDeclined) {
		return restoredNotice()
	}
	if err != nil {
		if trace != nil {
			trace.add(stepFailed)
			code, note := managedAdvice(err)
			(*trace)[len(*trace)-1].detail = code + "　" + note
		}
		if errors.Is(err, errUpdateStopped) {
			if !managed {
				_, e := Dialog(refreshPreparationWarning(err), windows.MB_ICONWARNING)
				return errors.Join(e, logNow(ctx))
			}
			return logNow(ctx)
		}
		if managed && trace != nil {
			if e := logNow(ctx); e != nil {
				return e
			}
			if waitRetired(ctx) == nil {
				if live, e := k.managedSource(ctx, payload, kind); e == nil && live == p {
					_, notice := Dialog("此次更新未完成，已核对原有 Full 正在运行，设备身份和设置可读取。请根据诊断日志处理后重试。", windows.MB_ICONINFORMATION)
					return errors.Join(ErrExplained, notice)
				}
			}
		}
		return refreshWarning()
	}
	if !completed {
		return nil
	}
	h, err := k.verifiedHost(ctx, payload)
	if err != nil || h.paths != p || managed != h.independent || !managed && !h.migrated {
		return refreshWarning()
	}
	if e := k.setupClient(ctx, payload, h, logNow, trace); e != nil {
		if errors.Is(e, ErrExplained) {
			return e
		}
		_, warn := Dialog("新版网络核心已保留，桌面客户端更新尚未完成。请保留原有文件，重新打开安装包即可重试桌面更新，无需再次切换 VPN。", windows.MB_ICONWARNING)
		return errors.Join(ErrExplained, warn)
	}
	choice, err := showSteps(ctx, setupSteps{origin: origin, page: updateDoneStep, eligible: desktopOnly})
	if err == nil && choice == desktopOnly {
		return ErrClientOnly
	}
	return err
}

func restoredNotice() error {
	_, e := Dialog("已核对旧版 Full 恢复运行。原有桌面组件和监控配置保留，可从开始菜单重新打开。", windows.MB_ICONINFORMATION)
	return e
}
