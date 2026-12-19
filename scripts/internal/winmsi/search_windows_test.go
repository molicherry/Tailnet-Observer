//go:build integration && (msisearchfixture || (msireadback && msihostlab && !msiprepare))

package winmsi

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func evalHostCondition(ctx context.Context, session handle, expression string, want bool, label string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(expression)
	if err != nil {
		return err
	}
	result, _, _ := installer.NewProc("MsiEvaluateConditionW").Call(uintptr(session), uintptr(unsafe.Pointer(p)))
	if result > 1 {
		return fmt.Errorf("%s: no definite MSI condition result (%d)", label, result)
	}
	if (result == 1) != want {
		return fmt.Errorf("%s: condition returned %t, want %t", label, result == 1, want)
	}
	return nil
}

// Model a fresh install with a restricted session. Windows Installer rejects
// system-changing actions on this handle. Do not run this test in parallel:
// the UI level belongs to the test process, not just its current thread.
func runAppSearch(ctx context.Context, path string, verify func(db, session handle) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, windows.Errno(1)) {
		return fmt.Errorf("initialize COM: %w", err)
	}
	defer windows.CoUninitialize()
	db, err := open(path, false)
	if err != nil {
		return err
	}
	defer db.close(&err)
	const noUI, ignoreMachineState = 2, 1
	setUI := installer.NewProc("MsiSetInternalUI")
	old, _, _ := setUI.Call(noUI, 0)
	if old == 0 {
		return errors.New("could not select noninteractive Installer UI")
	}
	defer func() {
		if previous, _, _ := setUI.Call(old, 0); previous != noUI {
			err = errors.Join(err, errors.New("unexpected Installer UI state"))
		}
	}()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var session handle
	code, _, _ := installer.NewProc("MsiOpenPackageExW").Call(uintptr(unsafe.Pointer(name)), ignoreMachineState, uintptr(unsafe.Pointer(&session)))
	if err := check(code, "open condition session"); err != nil {
		return err
	}
	defer session.close(&err)
	// Only standard directory resolution and read-only searches. No action
	// names from a package or flag are ever passed to MsiDoActionW.
	for _, name := range []string{"CostInitialize", "FileCost", "CostFinalize", "AppSearch"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "AppSearch" {
			if err := evalHostCondition(ctx, session, supplied, false, "empty search inputs"); err != nil {
				return err
			}
		}
		action, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return err
		}
		result, _, _ := installer.NewProc("MsiDoActionW").Call(uintptr(session), uintptr(unsafe.Pointer(action)))
		if err := check(result, name); err != nil {
			return err
		}
	}
	return verify(db, session)
}
