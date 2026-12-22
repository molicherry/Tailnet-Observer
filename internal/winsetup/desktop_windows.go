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

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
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
	paths    windowsfull.TrialPaths
	migrated bool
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
	return i.stock.Workstation != i.stock.ServerX64 && i.stock.Destination == "present" &&
		i.stock.Service == "running" && i.stock.Layout == "other" && i.evidence == undetermined &&
		i.noGuard && i.recovery == "missing" && i.supplement == "missing" && i.private == "missing"
}

// A zero exit status from a recovery wizard may also mean cancellation
// or rollback. Read the authenticated operator's actual record and verify
// the running process before presenting any registration option.
func (k Keys) desktopHost(parent context.Context, payload fs.FS, lock *windowsfull.TrialLock) (desktopHost, error) {
	var none desktopHost
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	p, i, err := inspect(ctx)
	if err != nil || lock == nil || !k.Valid() || i.stock.Destination != "present" || !p.RunningFull(ctx) {
		return none, errDesktop
	}
	host := desktopHost{paths: p}
	switch {
	case i.evidence == journalPresent && i.choice() == resume && k.Migration != "":
		kind, err := k.operator(ctx, lock, p, i, payload)
		if err != nil || !k.matchFull(ctx, lock, p, payload, kind) || recordedPhase(ctx, p) != phases["committed"] {
			return none, errDesktop
		}
		host.migrated = true
	case cleanDesktopCandidate(i) && k.Installer != "":
		core, driver, err := cleanDesktopFiles(payload)
		if err != nil || lock.PinCleanDesktopHost(ctx, p.FullDir, core, driver) != nil {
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
		for _, revision := range []string{"21h", "22b"} {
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
	if err != nil || !ok || actual != expected || publishDesktop(ctx, actual.directory(), files) != nil ||
		lock.PinDesktop(ctx, actual.directory(), files) != nil || !actual.paths.RunningFull(ctx) {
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

func desktopProblem() error {
	_, err := Dialog("桌面客户端未准备完成。请从托盘退出旧版 Tailnet Observer Desktop，再运行本安装包。系统 VPN 无需停止。若仍失败，请保留桌面目录、原版和恢复记录，核对安装诊断。", windows.MB_ICONWARNING)
	return errors.Join(ErrExplained, err)
}

// An existing installation gets an explicit choice, separate from the
// recovery wizard. A completed new install already includes its desktop.
func (k Keys) offerDesktop(ctx context.Context, payload fs.FS, h desktopHost, fresh bool, log func(context.Context) error) (again bool, err error) {
	if fresh && k.installDesktop(ctx, payload, h) != nil {
		return false, desktopProblem()
	}
	for ctx.Err() == nil {
		choice, err := showSteps(ctx, setupSteps{page: desktopStep, eligible: configure, migrated: h.migrated && !fresh, installed: fresh})
		if err != nil {
			return false, err
		}
		switch choice {
		case "":
			return false, nil
		case details:
			if err := log(ctx); err != nil {
				return false, err
			}
		case resume:
			return h.migrated && !fresh, nil
		case configure, desktopOnly:
			if !fresh && k.installDesktop(ctx, payload, h) != nil {
				return false, desktopProblem()
			}
			files, ok := desktopPayload(payload)
			if !ok {
				return false, desktopProblem()
			}
			if e := offerLoginTray(ctx, h, files, !fresh && choice == desktopOnly); e != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if _, warn := Dialog("未能核对登录启动项。请检查 Windows 启动应用和已有的托盘快捷方式，保留原版及备份。仍可用开始菜单打开 Tailnet Observer，系统 VPN 不受影响。", windows.MB_ICONWARNING); warn != nil {
					return false, warn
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
// can show a dialog but cannot submit it or change any network setting.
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
