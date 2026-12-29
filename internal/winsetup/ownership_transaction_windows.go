//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"runtime"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

type ownershipResult uint8

const (
	noOwnershipChange ownershipResult = iota
	ownershipRolledBack
	ownershipUncertain
	ownershipCommitted
	ownershipBundlePending
)

// Off-thread work holds the wizard and file locks. Never autoconvert on a
// retry. A lost commit receipt is not permission to roll back a second time.
type ownershipFlow struct {
	before    func(context.Context) error
	start     func() error
	owned     func() bool
	check     func(context.Context) error
	remove    func() error
	vacant    func(context.Context) error
	adopt     func() error
	verify    func(context.Context) error
	end       func(bool) error
	close     func() error
	resume    func(context.Context) error
	reconcile func(context.Context, bool) error
}

func (f ownershipFlow) transfer(ctx context.Context, action route) (result ownershipResult, err error) {
	if action != takeOwnership || ctx.Err() != nil {
		return noOwnershipChange, errChanged
	}
	if e := f.before(ctx); e != nil {
		return noOwnershipChange, e
	}
	if e := ctx.Err(); e != nil {
		return noOwnershipChange, e
	}
	if e := f.start(); e != nil {
		return noOwnershipChange, e
	}
	// From here the system transaction needs exactly one decision. Any
	// failure before the final commit request means rollback while owned.
	committing := false
	removing := false
	defer func() {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer done()
		var decisionErr error
		if !committing {
			if f.owned() {
				decisionErr = f.end(false)
			} else {
				decisionErr = errOwnership
			}
		}
		closeErr := f.close()
		// MSI rollback can recreate the service without starting it. Never
		// start on a lost decision, before removal, or after requesting commit.
		var resumeErr error
		if removing && !committing && decisionErr == nil && closeErr == nil {
			resumeErr = f.resume(cleanup)
		}
		last := f.reconcile(cleanup, committing)
		err = errors.Join(err, decisionErr, closeErr, resumeErr, last)
		if last != nil || resumeErr != nil || closeErr != nil || decisionErr != nil || committing && err != nil {
			result = ownershipUncertain
		} else if !committing {
			result = ownershipRolledBack
		} else {
			result = ownershipCommitted
		}
	}()
	for _, operation := range []func(context.Context) error{
		f.check, func(context.Context) error {
			removing = true
			return f.remove()
		}, f.vacant,
		func(context.Context) error { return f.adopt() }, f.verify,
	} {
		if e := ctx.Err(); e != nil {
			return ownershipUncertain, e
		}
		if !f.owned() {
			return ownershipUncertain, errOwnership
		}
		if e := operation(ctx); e != nil {
			return ownershipUncertain, e
		}
	}
	if ctx.Err() != nil || !f.owned() {
		return ownershipUncertain, errOwnership
	}
	committing = true
	return ownershipUncertain, f.end(true)
}

type msiTransaction struct {
	previousUI uintptr
	handle     uint32
	lost       windows.Handle
	path       string
	original   string
	finished   bool
}

var (
	beginMSI    = ownerMSI.NewProc("MsiBeginTransactionW")
	endMSI      = ownerMSI.NewProc("MsiEndTransaction")
	selectMSIUI = ownerMSI.NewProc("MsiSetInternalUI")
	removeMSI   = ownerMSI.NewProc("MsiConfigureProductExW")
	adoptMSI    = ownerMSI.NewProc("MsiInstallProductW")
	closeMSI    = ownerMSI.NewProc("MsiCloseHandle")
)

func installerResult(rc uintptr) error {
	if rc == 0 {
		return nil
	}
	// Includes 3010 and 1641. A restart request cannot be counted as
	// same-identity operation verified within an interactive transaction.
	return installerExit(rc)
}

func (t *msiTransaction) start() error {
	for _, p := range []*windows.LazyProc{beginMSI, endMSI, selectMSIUI, removeMSI, adoptMSI, closeMSI} {
		if p.Find() != nil {
			return errOwnership
		}
	}
	label, e := windows.UTF16PtrFromString("Tailnet Observer Full ownership")
	if code, _ := release.WindowsStockProduct(t.original); code == "" || e != nil || t.path == "" || t.handle != 0 || t.finished {
		return errOwnership
	}
	// Installer handles belong to the creating thread. Keep the same
	// goroutine pinned through rollback/commit, verification and release.
	runtime.LockOSThread()
	t.previousUI, _, _ = selectMSIUI.Call(2, 0)
	if t.previousUI == 0 {
		runtime.UnlockOSThread()
		return errOwnership
	}
	rc, _, _ := beginMSI.Call(uintptr(unsafe.Pointer(label)), 0, uintptr(unsafe.Pointer(&t.handle)), uintptr(unsafe.Pointer(&t.lost)))
	if rc != 0 {
		return errors.Join(installerResult(rc), t.close())
	}
	return nil
}

func (t *msiTransaction) owned() bool {
	if t.finished || t.handle == 0 || t.lost == 0 {
		return false
	}
	wait, e := windows.WaitForSingleObject(t.lost, 0)
	if e != nil || wait != uint32(windows.WAIT_TIMEOUT) {
		// Never sample a signaled auto-reset event twice and infer ownership.
		t.finished = true
		return false
	}
	return true
}

const installerSettings = "REBOOT=ReallySuppress MSIRESTARTMANAGERCONTROL=DisableShutdown"

func (t *msiTransaction) remove() error {
	code, _ := release.WindowsStockProduct(t.original)
	if code == "" {
		return errProduct
	}
	id, e1 := windows.UTF16PtrFromString(code)
	settings, e2 := windows.UTF16PtrFromString(installerSettings)
	if e1 != nil || e2 != nil || !t.owned() {
		return errOwnership
	}
	// INSTALLSTATE_ABSENT, not a command line or an ARP uninstall string.
	rc, _, _ := removeMSI.Call(uintptr(unsafe.Pointer(id)), 0, 2, uintptr(unsafe.Pointer(settings)))
	return installerResult(rc)
}

func (t *msiTransaction) adopt() error {
	path, e1 := windows.UTF16PtrFromString(t.path)
	settings, e2 := windows.UTF16PtrFromString(installerSettings)
	if e1 != nil || e2 != nil || !t.owned() {
		return errOwnership
	}
	rc, _, _ := adoptMSI.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(settings)))
	return installerResult(rc)
}

func (t *msiTransaction) end(commit bool) error {
	if !t.owned() {
		return errOwnership
	}
	var decision uintptr // MSITRANSACTIONSTATE_ROLLBACK
	if commit {
		decision = 1
	}
	t.finished = true
	rc, _, _ := endMSI.Call(decision)
	if rc == 0 {
		// A successful MsiEndTransaction consumes the MSIHANDLE. The
		// change-of-owner event is a distinct Win32 handle we still own.
		t.handle = 0
	}
	return installerResult(rc)
}

func (t *msiTransaction) close() (err error) {
	defer runtime.UnlockOSThread()
	if t.handle != 0 {
		rc, _, _ := closeMSI.Call(uintptr(t.handle))
		err = installerResult(rc)
		t.handle = 0
	}
	if t.lost != 0 {
		err = errors.Join(err, windows.CloseHandle(t.lost))
		t.lost = 0
	}
	if previous, _, _ := selectMSIUI.Call(t.previousUI, 0); previous != 2 {
		err = errors.Join(err, errOwnership)
	}
	return err
}
