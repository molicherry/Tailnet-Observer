//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"syscall"
	"unsafe"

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
		return 0, errPackage
	}
	defer windows.CoUninitialize()
	verb, e1 := windows.UTF16PtrFromString("runas")
	file, e2 := windows.UTF16PtrFromString(path)
	args, e3 := windows.UTF16PtrFromString(installOption)
	sys, e4 := windows.GetSystemDirectory()
	dir, e5 := windows.UTF16PtrFromString(sys)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || ctx.Err() != nil {
		return 0, errPackage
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
		return 0, errPackage
	}
	if s.process == 0 {
		return 0, errPackage
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(s.process)) }()
	// Cancellation must not terminate an in-flight MSI or recovery wizard.
	for ctx.Err() == nil {
		state, err := windows.WaitForSingleObject(s.process, 250)
		if err != nil {
			return 0, errPackage
		}
		if state == uint32(windows.WAIT_TIMEOUT) {
			continue
		}
		if state != windows.WAIT_OBJECT_0 || windows.GetExitCodeProcess(s.process, &code) != nil {
			return 0, errPackage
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
	child := len(os.Args) == 2 && os.Args[1] == installOption
	if !keys.Valid() || (len(os.Args) != 1 && !child) || child && !elevated {
		return errPackage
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
		return errPackage
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if lock.VerifySetupFile(ctx, exe, public(keys.Setup)) != nil {
		return errPackage
	}
	result, err := runElevated(ctx, exe)
	if err != nil || ctx.Err() != nil {
		return errPackage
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
		return errPackage
	}
}

func manualDesktop() error {
	_, err := Dialog("已安装桌面客户端。请用日常 Windows 账号打开 Tailnet Observer Desktop。若开始菜单里找不到，请在程序文件夹的同名目录中打开 Observer-Desktop.exe。需要上报时再点击“配置监控”。", windows.MB_ICONINFORMATION)
	return err
}
