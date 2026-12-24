//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

const (
	// Only the same verified EXE can be requested via runas. It repeats
	// signature and admin checks independently before the first action.
	installOption = "--install"
	DesktopExit   = 14
	ClientExit    = 15
)

var (
	errLaunchName   = errors.New("unexpected setup filename")
	errLaunchFile   = errors.New("cannot pin setup file")
	errLaunchArgs   = errors.New("unexpected setup arguments")
	errLaunchAdmin  = errors.New("could not start elevated setup")
	errLaunchResult = errors.New("cannot confirm elevated setup result")
)

// LaunchGuidance is also used before the wizard is available. Never show
// the raw path, OS error, invocation or unverified file contents here.
func LaunchGuidance(err error) string {
	switch {
	case errors.Is(err, errDialog):
		// A joined operation error cannot establish what has already changed.
		return "START03　无法显示安装窗口。\n\n请在交互式 Windows 桌面核对安装状态。保留原版程序、恢复记录和备份。"
	case errors.Is(err, errLaunchName):
		return "PKG01　安装包文件名已改变。\n\n请将可信的完整安装包单独保存到本机新文件夹，保留原名 " + windowsfull.SetupName + "。不要覆盖已有文件。"
	case errors.Is(err, errLaunchFile), errors.Is(err, release.ErrSetupRead):
		return "PKG02　无法安全读取安装包。\n\n请等复制完成，把完整安装包放在本机固定磁盘的普通文件夹中。请勿从共享位置、链接或未下载的云文件启动。"
	case errors.Is(err, release.ErrSetupMetadata):
		return "PKG03　未找到完整的内置发行清单。\n\n可能打开了构建中间文件，或文件复制不完整。请从发布方获取已签发的单文件安装包。更改管理员权限无法解决此问题。"
	case errors.Is(err, release.ErrInvalid), errors.Is(err, errPackage):
		return "PKG04　安装包签名或内容未通过验证。\n\n请停止使用这份文件，从可信发布渠道重新获取完整安装包并核对 SHA-256。"
	case errors.Is(err, errLaunchArgs):
		return "START01　无法识别启动参数。\n\n请直接双击原始安装包，无需添加命令行参数。"
	case errors.Is(err, errLaunchAdmin):
		return "START02　Windows 未能启动管理员安装进程。\n\n请使用日常 Windows 账号双击安装包并按系统提示授权。若受系统策略限制，请联系管理员。"
	default:
		return "START04　无法确认安装结果。\n\n请保留原版程序、恢复记录和备份。重新打开完整安装包查看诊断日志，核对当前状态后再操作。"
	}
}

func launchMode(args []string, elevated bool) (bool, error) {
	if len(args) == 1 {
		return false, nil
	}
	if len(args) != 2 || args[1] != installOption {
		return false, errLaunchArgs
	}
	if !elevated {
		return false, errLaunchAdmin
	}
	return true, nil
}

// Both the original process and the UAC child hold their own verified
// file handle. A failed check never falls back to an adjacent manifest.
func pinLauncher(ctx context.Context, lock *windowsfull.TrialLock, path string, keys Keys) error {
	if path == "" {
		return errLaunchFile
	}
	if filepath.Base(path) != windowsfull.SetupName {
		return errLaunchName
	}
	err := lock.VerifySetupFile(ctx, path, public(keys.Setup))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !errors.Is(err, release.ErrInvalid) {
		return errLaunchFile
	}
	return err
}

type shellExecution struct {
	size, mask                 uint32
	owner                      windows.HWND
	verb, file, arguments, dir *uint16
	show                       int32
	instance                   windows.Handle
	item                       uintptr
	class                      *uint16
	classKey                   windows.Handle
	hotkey                     uint32
	icon, process              windows.Handle
}

func shellApartment() error {
	// COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE. S_FALSE still
	// requires a matching CoUninitialize call.
	err := windows.CoInitializeEx(0, 2|4)
	if err != nil && !errors.Is(err, syscall.Errno(1)) {
		return errPackage
	}
	return nil
}

func runElevated(ctx context.Context, path string) (code uint32, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if shellApartment() != nil {
		return 0, errLaunchAdmin
	}
	defer windows.CoUninitialize()
	verb, e1 := windows.UTF16PtrFromString("runas")
	file, e2 := windows.UTF16PtrFromString(path)
	args, e3 := windows.UTF16PtrFromString(installOption)
	sys, e4 := windows.GetSystemDirectory()
	dir, e5 := windows.UTF16PtrFromString(sys)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || ctx.Err() != nil {
		return 0, errLaunchAdmin
	}
	// SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC | SEE_MASK_FLAG_NO_UI
	s := shellExecution{mask: 0x40 | 0x100 | 0x400, verb: verb, file: file, arguments: args, dir: dir, show: windows.SW_SHOWNORMAL}
	s.size = uint32(unsafe.Sizeof(s))
	open := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	ok, _, e := open.Call(uintptr(unsafe.Pointer(&s)))
	if ok == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) {
			return 0, nil
		}
		return 0, errLaunchAdmin
	}
	if s.process == 0 {
		return 0, errLaunchResult
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(s.process)) }()
	// Cancellation must not terminate an in-flight MSI or recovery wizard.
	for ctx.Err() == nil {
		state, err := windows.WaitForSingleObject(s.process, 250)
		if err != nil {
			return 0, errLaunchResult
		}
		if state == uint32(windows.WAIT_TIMEOUT) {
			continue
		}
		if state != windows.WAIT_OBJECT_0 || windows.GetExitCodeProcess(s.process, &code) != nil {
			return 0, errLaunchResult
		}
		return code, nil
	}
	return 0, ctx.Err()
}

// Launch runs the installation in a UAC child and returns to the original
// Windows account for the native enrollment step. The only cross-process
// result is a fixed exit code. Never launch a WebView in the admin process.
func Launch(ctx context.Context, payload fs.FS, keys Keys) (err error) {
	elevated := windows.GetCurrentProcessToken().IsElevated()
	if !keys.Valid() {
		return errPackage
	}
	if len(os.Args) == 2 && os.Args[1] == "--check-full-update" || len(os.Args) == 3 && os.Args[1] == "--stage-full-update" && os.Args[2] == "--recovery-console" {
		if !elevated || keys.stageFromConsole(ctx, payload, len(os.Args) == 3) != nil {
			return ErrExplained
		}
		return nil
	}
	child, err := launchMode(os.Args, elevated)
	if err != nil {
		return err
	}
	if elevated {
		err := Run(ctx, payload, keys)
		if (!errors.Is(err, ErrOpenDesktop) && !errors.Is(err, ErrClientOnly)) || child {
			return err
		}
		return manualDesktop()
	}
	exe, err := os.Executable()
	if err != nil {
		return errLaunchFile
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := pinLauncher(ctx, &lock, exe, keys); err != nil {
		return err
	}
	result, err := runElevated(ctx, exe)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch result {
	case 0:
		return nil
	case 1, 4:
		return ErrExplained
	case DesktopExit, ClientExit:
		if openDesktop(ctx, payload, result == DesktopExit) != nil {
			return manualDesktop()
		}
		return nil
	default:
		return errLaunchResult
	}
}

func manualDesktop() error {
	_, err := Dialog("已安装桌面客户端。请用日常 Windows 账号打开 Tailnet Observer Desktop。若开始菜单里找不到，请在程序文件夹的同名目录中打开 Observer-Desktop.exe。需要上报时再点击“配置监控”。", windows.MB_ICONINFORMATION)
	return err
}
