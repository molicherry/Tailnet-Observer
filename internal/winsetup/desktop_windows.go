//go:build windows && amd64

package winsetup

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"golang.org/x/sys/windows"
)

const desktopExe = "Observer-Desktop.exe"

var (
	errDesktop = errors.New("cannot verify desktop installation")
	// ErrOpenDesktop is an exit instruction to the original, unelevated
	// launcher. No path, profile, user data or command crosses UAC.
	ErrOpenDesktop = errors.New("open the verified desktop enrollment page")
	ErrClientOnly  = errors.New("open the verified desktop without enrollment")
)

func desktopPayload(payload fs.FS) (fs.FS, bool) {
	if payload == nil {
		return nil, false
	}
	stat, err := fs.Stat(payload, "Desktop")
	if err != nil || !stat.IsDir() {
		return nil, false
	}
	part, err := fs.Sub(payload, "Desktop")
	return part, err == nil
}

type desktopHost struct {
	paths       windowsfull.TrialPaths
	migrated    bool
	independent bool
}

func (h desktopHost) directory() string {
	return filepath.Join(filepath.Dir(h.paths.FullDir), windowsfull.DesktopDirectory)
}

// Only clean service and driver hashes are needed. The signed MSI input
// and its component manifest were authenticated at build time and the
// complete customer file is re-verified before entering this flow.
func cleanDesktopFiles(payload fs.FS) (core, driver [32]byte, err error) {
	var inventory struct {
		Components []struct {
			Type, Name string
			Hashes     []struct{ Alg, Content string }
		}
	}
	data, err := fs.ReadFile(payload, "Clean/"+windowsfull.InstallerInventory)
	if err != nil || len(data) > 2<<20 || json.Unmarshal(data, &inventory) != nil {
		return core, driver, errPackage
	}
	for _, f := range inventory.Components {
		var dest *[32]byte
		switch f.Name {
		case "tailscaled.exe":
			dest = &core
		case "wintun.dll":
			dest = &driver
		default:
			continue
		}
		if f.Type != "file" || *dest != [32]byte{} || len(f.Hashes) != 1 || f.Hashes[0].Alg != "SHA-256" {
			return core, driver, errPackage
		}
		digest, err := hex.DecodeString(f.Hashes[0].Content)
		if err != nil || len(digest) != 32 {
			return core, driver, errPackage
		}
		copy(dest[:], digest)
		if *dest == [32]byte{} {
			return core, driver, errPackage
		}
	}
	if core == [32]byte{} || driver == [32]byte{} {
		return core, driver, errPackage
	}
	return core, driver, nil
}

func cleanDesktopCandidate(i inspection) bool {
	return i.ownership == productMissing && !i.transferInProgress &&
		i.stock.Workstation != i.stock.ServerX64 && i.stock.Destination == "present" &&
		i.stock.Service == "running" && i.stock.Layout == "other" && i.evidence == undetermined &&
		i.noGuard && i.recovery == "missing" && i.supplement == "missing" && i.private == "missing"
}

func (i inspection) convertedCandidate() bool {
	return i.ownership == productInstalled && !i.transferInProgress && i.originalUnavailable &&
		i.stock.Workstation != i.stock.ServerX64 && i.stock.Destination == "present" &&
		i.stock.Service == "running" && i.stock.Layout == "other" && i.evidence == journalPresent &&
		i.recovery == "present" && i.private == "present" && !i.noGuard
}

// A zero exit status from a recovery wizard may also mean cancellation
// or rollback. Read the authenticated operator's actual record and verify
// the running process before presenting any registration option.
func (k Keys) desktopHost(parent context.Context, payload fs.FS, lock *windowsfull.TrialLock) (desktopHost, error) {
	var none desktopHost
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	p, i, err := inspect(ctx)
	if err != nil || lock == nil || !k.Valid() || i.stock.Destination != "present" || !p.RunningFull(ctx) ||
		i.transferInProgress || i.ownership == productUncertain {
		return none, errDesktop
	}
	host := desktopHost{paths: p}
	if kind, managed := managedRoute(payload); managed {
		if kind == "" || managedPending(ctx, p) != "missing" {
			return none, managedRecordCheck
		}
		switch windowsfull.TrialLocation(ctx, filepath.Join(p.MaintenanceVault(), windowsfull.MaintenanceCommitted), false) {
		case "present":
			return k.managedDesktop(ctx, payload, p, i, kind, lock)
		case "missing":
		default:
			return none, managedRecordCheck
		}
		if kind == windowsfull.ManagedOwner && !samePart(ctx, payload, "Full", p.FullDir) {
			return none, managedImageCheck
		}
		if kind == windowsfull.ManagedClean {
			if !cleanDesktopCandidate(i) || !windowsfull.ManagedRegistration(ctx, p, kind, false) {
				return none, managedProductCheck
			}
			id, _, _, e := lock.VerifyClean(ctx, p, windowsupdate.Clean)
			if e != nil || id != windowsupdate.Clean || !p.RunningFull(ctx) {
				return none, managedImageCheck
			}
			host.independent = true
			return host, ctx.Err()
		}
	}
	switch {
	case i.evidence == journalPresent && (i.choice() == resume || i.ownership == productInstalled) && k.Migration != "":
		if i.ownership == productInstalled {
			if !i.convertedCandidate() || !ownerRegistered(ctx, p) {
				return none, errProduct
			}
			host.independent = true
		}
		kind, err := k.operator(ctx, lock, p, i, payload)
		if err != nil || !k.matchFull(ctx, lock, p, payload, kind) || recordedPhase(ctx, p) != phases["committed"] {
			return none, errDesktop
		}
		host.migrated = true
	case i.ownership == productMissing && cleanDesktopCandidate(i) && k.Installer != "":
		host.independent = true
		record, err := fs.ReadFile(payload, "Clean/BUILD.txt")
		if err != nil {
			return none, errDesktop
		}
		toolchain := release.WindowsBuildToolchain(record, release.WindowsDevelopment)
		core, driver, err := cleanDesktopFiles(payload)
		if err != nil || lock.PinCleanDesktopHost(ctx, p.FullDir, core, driver, toolchain) != nil {
			return none, errDesktop
		}
	default:
		return none, errDesktop
	}
	if !p.RunningFull(ctx) || ctx.Err() != nil {
		return none, errDesktop
	}
	return host, nil
}

func (k Keys) verifiedHost(ctx context.Context, payload fs.FS) (h desktopHost, err error) {
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	return k.desktopHost(ctx, payload, &lock)
}

func pinDesktop(ctx context.Context, dir string, files fs.FS) (err error) {
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	return lock.PinDesktop(ctx, dir, files)
}

// Reuse a matching protected sibling, or archive a verified prior
// release before replacing the complete directory. Never merge.
func publishDesktop(ctx context.Context, dir string, files fs.FS) error {
	switch windowsfull.TrialLocation(ctx, dir, true) {
	case "present":
		if pinDesktop(ctx, dir, files) == nil {
			return nil
		}
		return updateDesktop(ctx, dir, files)
	case "missing":
		for _, revision := range archiveRevisions() {
			archive := dir + ".previous-" + revision
			switch windowsfull.TrialLocation(ctx, archive, true) {
			case "missing":
			case "present":
				if found, err := previousDesktop(ctx, archive); err != nil || found != revision {
					return errDesktop
				}
			default:
				return errDesktop
			}
		}
		if windowsfull.TrialLocation(ctx, dir+".unverified", true) != "missing" {
			return errDesktop
		}
	default:
		return errDesktop
	}
	return withStage(ctx, filepath.Dir(dir), func(stage string) error {
		src := filepath.Join(stage, "Desktop")
		if newDir(ctx, src, true) != nil || CopyPart(ctx, files, src) != nil || pinDesktop(ctx, src, files) != nil || ctx.Err() != nil {
			return errDesktop
		}
		if moveNew(src, dir) != nil {
			return errDesktop
		}
		return pinDesktop(ctx, dir, files)
	})
}

func (k Keys) installDesktop(parent context.Context, payload fs.FS, expected desktopHost) (err error) {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	actual, err := k.desktopHost(ctx, payload, &lock)
	files, ok := desktopPayload(payload)
	if err != nil || !ok || actual != expected {
		return errDesktop
	}
	if e := publishDesktop(ctx, actual.directory(), files); e != nil {
		return e
	}
	if lock.PinDesktop(ctx, actual.directory(), files) != nil || !actual.paths.RunningFull(ctx) {
		return errDesktop
	}
	if linkErr := desktopShortcut(ctx, filepath.Join(actual.directory(), desktopExe)); linkErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// The verified files are ready. A restricted Start Menu should
		// not prevent the unelevated parent from opening the native form.
		_, warnErr := Dialog("已安装桌面组件，但未能创建开始菜单快捷方式。以后可在程序文件夹的 Tailnet Observer Desktop 目录中打开 Observer-Desktop.exe。", windows.MB_ICONWARNING)
		return warnErr
	}
	return ctx.Err()
}

func desktopProblem(cause error) error {
	if errors.Is(cause, ErrExplained) {
		return cause
	}
	message := "桌面客户端未准备完成。请保留原有程序和备份，重新打开安装包检查。无需停止系统 VPN。"
	if notice, ok := desktopAdvice(cause); ok {
		message = notice.detail() + "无需停止系统 VPN。"
	}
	_, err := Dialog(message, windows.MB_ICONWARNING)
	return errors.Join(ErrExplained, err)
}

func (h desktopHost) maintenance(ctx context.Context, files fs.FS, fresh bool) setupSteps {
	s := setupSteps{page: desktopStep, eligible: configure, migrated: h.migrated, independent: h.independent}
	s.residualBundle = h.migrated && h.independent && !bundleAbsent()
	s.installed = fresh || pinDesktop(ctx, h.directory(), files) == nil
	if !s.installed {
		_, e := previousDesktop(ctx, h.directory())
		s.updating = e == nil
	}
	return s
}

func (k Keys) setupClient(ctx context.Context, payload fs.FS, h desktopHost, log func(context.Context) error, trace *attemptTrace) error {
	return withDesktopRetry(ctx, trace, func() error {
		return showProgress(ctx, "正在准备桌面客户端", "正在核对新版和当前用户。旧版退出后会等待桌面与采集器文件释放，托盘图标可能先消失。\r\n\r\n本次操作不停止系统 VPN，不修改登录身份。", func() error {
			return k.installDesktop(ctx, payload, h)
		})
	}, showSteps, log)
}

// Reviewing an earlier trial (even one that is now committed) is not
// authorization to install, replace or launch the desktop automatically.
func includesDesktopInstall(completed route) bool {
	return completed == clean || completed == preserve
}

// Fresh installs and updates never silently change a machine-wide login
// preference. Editing the tray is a separate, explicit maintenance action.
func (k Keys) offerDesktop(ctx context.Context, payload fs.FS, h desktopHost, completed route, adoption migrationOwnership, log func(context.Context) error, trace *attemptTrace) (again bool, err error) {
	fresh := includesDesktopInstall(completed)
	files, ok := desktopPayload(payload)
	if !ok {
		return false, desktopProblem(errDesktop)
	}
	if fresh {
		if e := k.setupClient(ctx, payload, h, log, trace); e != nil {
			return false, desktopProblem(e)
		}
		if adoption.requested() {
			h, err = k.afterMigration(ctx, payload, h, adoption)
			if err != nil {
				return false, err
			}
		}
		// Only a newly completed installation promised to open the client.
		// The original, unelevated process re-pins the desktop before launch.
		// Never treat opening the VPN client as permission to start monitoring.
		if ctx.Err() == nil && !(h.migrated && h.independent && !bundleAbsent()) {
			return false, ErrClientOnly
		}
	}
	for ctx.Err() == nil {
		s := h.maintenance(ctx, files, fresh)
		choice, err := showSteps(ctx, s)
		if err != nil {
			return false, err
		}
		switch choice {
		case "":
			return false, nil
		case details:
			if e := log(ctx); e != nil {
				return false, e
			}
		case resume:
			return h.migrated && !h.independent, nil
		case traySettings:
			host, e := k.verifiedHost(ctx, payload)
			if e != nil || host != h || !s.installed {
				return false, desktopProblem(errDesktop)
			}
			if e := offerLoginTray(ctx, h, files, true); e != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if _, warn := Dialog("未能核对登录启动项。请检查 Windows 启动应用与已有的托盘快捷方式。系统 VPN 不受影响。", windows.MB_ICONWARNING); warn != nil {
					return false, warn
				}
			}
		case checkBundleShell:
			if !s.canReviewBundle() {
				return false, errDesktop
			}
			if e := k.offerBundleReview(ctx, payload, h); e != nil {
				return false, e
			}
		case checkOwnership:
			if !s.canReviewConversion() {
				return false, errDesktop
			}
			// The read-only review returns to this page on cancellation.
			next, e := k.convertInstallation(ctx, payload, h)
			if e != nil {
				return false, e
			}
			h = next
		case configure, desktopOnly:
			if !fresh {
				if e := k.setupClient(ctx, payload, h, log, trace); e != nil {
					return false, desktopProblem(e)
				}
			}
			if choice == desktopOnly {
				return false, ErrClientOnly
			}
			return false, ErrOpenDesktop
		default:
			return false, errDesktop
		}
	}
	return false, ctx.Err()
}

// Only the original interactive user starts the desktop. The fixed option
// can navigate to sync, but cannot submit it or change any network setting.
func openDesktop(ctx context.Context, payload fs.FS, enroll bool) (err error) {
	if windows.GetCurrentProcessToken().IsElevated() {
		return errDesktop
	}
	p, err := windowsfull.LocalTrialPaths()
	if err != nil {
		return errDesktop
	}
	dir := (desktopHost{paths: p}).directory()
	files, ok := desktopPayload(payload)
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if !ok || lock.PinDesktop(ctx, dir, files) != nil || ctx.Err() != nil {
		return errDesktop
	}
	path := filepath.Join(dir, desktopExe)
	cmd := exec.Command(path)
	if enroll {
		cmd.Args = append(cmd.Args, "--setup-monitor")
	}
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		return errDesktop
	}
	return cmd.Process.Release()
}
