//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

const (
	installPrompt = "全新安装 Windows Full\n\n安装驱动和系统服务。此入口仅适用于没有原版客户端和历史状态的系统。请确认有独立控制台、可还原快照和维护窗口。\n\n继续安装吗？"
	migratePrompt = "检测到已运行的 Tailscale\n\n将部署经过验签的 Windows Full 和独立恢复程序，保留原版。迁移前会再次检查并征求确认。请先保存工作。\n\n准备迁移吗？"
)

type flow struct {
	inspect func(context.Context) (windowsfull.TrialPaths, inspection, error)
	ask     func(string) (bool, error)
	install func(context.Context, windowsfull.TrialPaths, route) error
	wizard  func(context.Context, windowsfull.TrialPaths) error
}

type notAvailable struct{ report Report }

func (e notAvailable) Error() string { return "Windows setup requirements not met" }

func (e notAvailable) explain() string {
	switch e.report.Action {
	case clean:
		return "未发现原版客户端。此安装程序不含全新安装组件，请使用经独立验签的完整安装包。"
	case preserve, resume:
		return "检测到原版或恢复目录。此安装程序不含对应的迁移组件。请使用配套的已签名程序，保留原版和备份。"
	default:
		return e.report.Message()
	}
}

// The dedicated migration child uses exit 4 only after showing its own
// redacted result. Preserve the failure without a second, generic dialog.
var ErrExplained = errors.New("Windows wizard displayed the problem")

func (f flow) start(ctx context.Context, keys Keys) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, i, err := f.inspect(ctx)
	if err != nil {
		return err
	}
	action := i.choice()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !keys.supports(action) {
		return notAvailable{report(i, nil)}
	}
	if action == resume {
		return f.wizard(ctx, p)
	}
	msg := migratePrompt
	if action == clean {
		msg = installPrompt
	}
	ok, err := f.ask(msg)
	if err != nil || !ok {
		return err
	}
	// Do not silently change operations if the installation changed while
	// the user was deciding. The MSI and trial also repeat their own checks.
	next, after, err := f.inspect(ctx)
	if err != nil || ctx.Err() != nil || p != next || i != after {
		return errPackage
	}
	if err := f.install(ctx, p, action); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if action == preserve {
		return f.wizard(ctx, p)
	}
	return nil
}

func (k Keys) wizard(ctx context.Context, p windowsfull.TrialPaths, payload fs.FS) (err error) {
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	dir := filepath.Dir(p.Recovery)
	if lock.VerifyWizard(ctx, dir, public(k.Migration)) != nil || !samePart(ctx, payload, "Recovery", dir) {
		return errPackage
	}
	args := []string{"windows", "wizard"}
	// Do not start or keep a different Full build. Missing or damaged
	// candidate files should not disable an authentic recovery operator.
	if _, _, e := lock.VerifyPreservedTrial(ctx, p, public(k.Migration)); e != nil || !samePart(ctx, payload, "Full", p.FullDir) {
		args = append(args, "--restore-only")
	}
	// No operator decisions, credentials or identifiers on the command line.
	child := exec.CommandContext(ctx, p.Recovery, args...)
	child.Dir = dir
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	err = child.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 4 {
		return ErrExplained
	}
	return err
}

func (k Keys) clean(ctx context.Context, root string) (err error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "Clean")
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := lock.VerifyInstaller(ctx, dir, public(k.Installer)); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(sys, "msiexec.exe"), "/i", filepath.Join(dir, windowsfull.InstallerName), "/passive", "/norestart")
	cmd.Dir = dir
	message := "Windows Installer 已完成。请打开 Windows Full 登录并验证连接。"
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 3010 {
			return err
		}
		message = "Windows Installer 报告需要重启。请保存工作，在维护窗口自行重启并验证连接。"
	}
	_, err = Dialog(message, windows.MB_ICONINFORMATION)
	return err
}

func (k Keys) install(parent context.Context, p windowsfull.TrialPaths, action route, payload fs.FS) error {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	return withStage(ctx, filepath.Dir(p.FullDir), func(stage string) error {
		if err := stageFiles(ctx, payload, stage, action, k, newDir); err != nil {
			return err
		}
		next, i, err := inspect(ctx)
		if err != nil || next != p || i.choice() != action {
			return errPackage
		}
		if action == clean {
			// Let the Windows Installer service finish its own transaction.
			return k.clean(parent, stage)
		}
		return publish(ctx, stage, p, newDir)
	})
}

// Run is called only by the requireAdministrator launcher. All signers are
// pinned at build time. Verify the outer release as well as the inner kits.
func Run(ctx context.Context, payload fs.FS, keys Keys) (err error) {
	if !keys.Valid() || !windows.GetCurrentProcessToken().IsElevated() {
		return errPackage
	}
	exe, err := os.Executable()
	if err != nil || filepath.Base(exe) != windowsfull.SetupName {
		return errPackage
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if lock.VerifySetup(ctx, filepath.Dir(exe), public(keys.Setup)) != nil {
		return errPackage
	}
	f := flow{
		inspect: inspect,
		ask: func(message string) (bool, error) {
			value, err := Dialog(message, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING)
			return value == 6, err
		},
		install: func(c context.Context, p windowsfull.TrialPaths, r route) error {
			return keys.install(c, p, r, payload)
		},
		wizard: func(c context.Context, p windowsfull.TrialPaths) error { return keys.wizard(c, p, payload) },
	}
	err = f.start(ctx, keys)
	var unavailable notAvailable
	if errors.As(err, &unavailable) {
		if _, e := Dialog(unavailable.explain(), windows.MB_ICONWARNING); e == nil {
			return ErrExplained
		} else {
			return errors.Join(err, e)
		}
	}
	return err
}
