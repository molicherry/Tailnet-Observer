//go:build windows && integration && observer_setup_ui

package main

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Exercise the actual Win32 resource, notifications, validation, and native
// value extraction without showing a modal dialog or touching a live profile.
func TestEnrollmentNativeDialog(t *testing.T) {
	for _, tc := range []struct {
		name         string
		setup, retry bool
	}{
		{"first-run", true, false}, {"existing", false, false}, {"retry", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := &enrollmentDialog{ctx: ctx, renewable: tc.retry}
			if !activeEnrollment.CompareAndSwap(nil, d) {
				t.Fatal("busy")
			}
			defer activeEnrollment.Store(nil)
			instance, _, _ := getModule.Call(0)
			res := enrollmentTemplate(tc.setup, tc.retry)
			win, _, e := user32.NewProc("CreateDialogIndirectParamW").Call(instance, uintptr(unsafe.Pointer(&res[0])), 0, enrollProcedure, 0)
			runtime.KeepAlive(res)
			if win == 0 {
				t.Fatalf("dialog creation: %v", e)
			}
			defer func() {
				if ok, _, _ := user32.NewProc("DestroyWindow").Call(win); ok == 0 {
					t.Error("dialog cleanup")
				}
			}()
			field := func(id uintptr) uintptr { h, _, _ := enrollGetItem.Call(win, id); return h }
			visible := func(id uintptr) bool {
				style, _, _ := user32.NewProc("GetWindowLongW").Call(field(id), ^uintptr(15))
				return style&0x10000000 != 0
			}
			fill := func(id uintptr, v string) {
				t.Helper()
				p, err := windows.UTF16PtrFromString(v)
				if err != nil {
					t.Fatal(err)
				}
				if ok, _, _ := enrollSetText.Call(win, id, uintptr(unsafe.Pointer(p))); ok == 0 {
					t.Fatalf("set field %d", id)
				}
			}
			for _, id := range []uintptr{1, 2, enrollAddress, enrollHint, enrollPin, enrollPinText} {
				if field(id) == 0 {
					t.Fatalf("missing control %d", id)
				}
			}
			if (field(enrollRenew) != 0) != tc.retry || strings.Contains(enrollmentText(win, 2), "稍后") != tc.setup || visible(enrollPin) || visible(enrollPinText) || d.submit(win) {
				t.Fatal("invalid initial form state")
			}
			fill(enrollAddress, "https://observer.example.org/")
			if !visible(enrollPin) || !visible(enrollPinText) || d.submit(win) {
				t.Fatal("missing pin permitted")
			}
			fill(enrollPin, "192.0.2.105")
			if d.submit(win) || !strings.Contains(enrollmentText(win, enrollHint), "检查地址") {
				t.Fatal("public pin permitted")
			}
			fill(enrollPin, "100.64.0.2")
			if !d.submit(win) || d.result.Domain != "observer.example.org" || d.result.Renew {
				t.Fatal("private HTTPS")
			}
			fill(enrollAddress, "http://100.64.0.2:8080/")
			if visible(enrollPin) || visible(enrollPinText) || enrollmentText(win, enrollPin) != "" {
				t.Fatal("stale pin")
			}
			if tc.retry {
				user32.NewProc("CheckDlgButton").Call(win, enrollRenew, 1)
			}
			if !d.submit(win) || d.result.IP.String() != "100.64.0.2" || d.result.Domain != "" || d.result.Renew != tc.retry {
				t.Fatal("private HTTP")
			}
			fill(enrollAddress, "100.64.0.2"+strings.Repeat(" ", 500)+"/unexpected")
			if d.submit(win) {
				t.Fatal("truncated address accepted")
			}
			fill(enrollAddress, "100.64.0.2")
			cancel()
			if d.submit(win) {
				t.Fatal("accepted after cancellation")
			}
		})
	}
}
