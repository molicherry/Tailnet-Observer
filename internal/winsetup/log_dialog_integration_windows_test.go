//go:build windows && amd64 && integration && observer_setup_ui

package winsetup

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Intercept only the test dialog's own edit control. Never send WM_COPY
// to the default handler or read, modify or restore the desktop clipboard.
func checkCopySelection(hwnd uintptr, expected string) bool {
	edit := control(hwnd, logBodyID)
	if edit == 0 {
		return false
	}
	cc := windows.NewLazySystemDLL("comctl32.dll")
	install := cc.NewProc("SetWindowSubclass")
	remove := cc.NewProc("RemoveWindowSubclass")
	next := cc.NewProc("DefSubclassProc")
	if install.Find() != nil || remove.Find() != nil || next.Find() != nil {
		return false
	}
	var copies int
	var selected bool
	sub := windows.NewCallback(func(window, msg, wp, lp, _, _ uintptr) uintptr {
		if msg == 0x301 { // WM_COPY
			copies++
			selection, _, _ := sendControl.Call(window, 0xb0, 0, 0) // EM_GETSEL
			length, _, _ := ui.NewProc("GetWindowTextLengthW").Call(window)
			selected = length > 0 && length < 65535 && selection == length<<16
			return 0
		}
		result, _, _ := next.Call(window, msg, wp, lp)
		return result
	})
	if installed, _, _ := install.Call(edit, sub, 1, 0); installed == 0 {
		return false
	}
	sendControl.Call(hwnd, 0x111, logCopyID, control(hwnd, logCopyID))
	removed, _, _ := remove.Call(edit, sub, 1)
	var buf [8192]uint16
	ui.NewProc("GetWindowTextW").Call(edit, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return removed != 0 && copies == 1 && selected && windows.UTF16ToString(buf[:]) == expected
}

// Exercise the distributed dialog resource without executing its entry
// point, touching the user's clipboard, or calling a system service.
func TestDiagnosticResource(t *testing.T) {
	if !filepath.IsAbs(*resourcePath) {
		t.Fatal("expected resource input")
	}
	module, err := windows.LoadLibraryEx(*resourcePath, 0, windows.LOAD_LIBRARY_AS_DATAFILE_EXCLUSIVE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.FreeLibrary(module); err != nil {
			t.Error(err)
		}
	}()
	for _, which := range []string{"refresh", "close", "cancel", "parent"} {
		t.Run(which, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			defer activateDialogTheme(t)()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			var calls atomic.Int32
			var report diagnosticLog
			state := localFixture(t, "1.106.6-1-tabcdef012-gdefabc123")
			report.live(state, state, "1.106.6", time.Now())
			snapshot := report.view(time.Now())
			release := make(chan struct{})
			seen := make(chan struct{}, 2)
			d := logWindow{ctx: ctx, read: func(c context.Context) diagnosticView {
				n := calls.Add(1)
				select {
				case <-release:
				case <-c.Done():
				}
				seen <- struct{}{}
				if n == 2 {
					return diagnosticView{"第二次检查", "新结果"}
				}
				return snapshot
			}}
			if !activeLog.CompareAndSwap(nil, &d) {
				t.Fatal("log already active")
			}
			defer activeLog.Store(nil)
			enabled := func(hwnd, id uintptr) bool {
				r, _, _ := ui.NewProc("IsWindowEnabled").Call(control(hwnd, id))
				return r != 0
			}
			read := func(hwnd, id uintptr) string {
				var buf [8192]uint16
				ui.NewProc("GetWindowTextW").Call(control(hwnd, id), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
				return windows.UTF16ToString(buf[:])
			}
			ok := false
			init := windows.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
				result := logWindowProc(hwnd, msg, wp, lp)
				if msg != 0x110 || d.err != nil {
					return result
				}
				defer func() {
					if !ok {
						sendControl.Call(hwnd, 0x10, 0, 0)
					}
				}()
				style, _, _ := ui.NewProc("GetWindowLongW").Call(control(hwnd, logBodyID), ^uintptr(15))
				if style&0x800 == 0 || style&0x200000 == 0 || style&4 == 0 || enabled(hwnd, logCopyID) || enabled(hwnd, logRefreshID) || !enabled(hwnd, cancelID) || control(hwnd, preserveID) != 0 {
					return result
				}
				click := func(id uintptr) { sendControl.Call(hwnd, 0x111, id, control(hwnd, id)) }
				click(logRefreshID)
				click(logCopyID) // disabled, must not touch clipboard
				if which == "refresh" {
					close(release)
					wait := func() bool {
						for d.waiting != nil && ctx.Err() == nil {
							sendControl.Call(hwnd, 0x113, 1, 0)
							runtime.Gosched()
						}
						return ctx.Err() == nil && d.waiting == nil && d.err == nil
					}
					if !wait() || !enabled(hwnd, logCopyID) || !enabled(hwnd, logRefreshID) || read(hwnd, logBodyID) != snapshot.text || !strings.Contains(read(hwnd, logTitleID), "VER02") {
						return result
					}
					renderPage(t, hwnd, "diagnostics")
					if !checkCopySelection(hwnd, snapshot.text) {
						return result
					}
					click(logRefreshID)
					if !wait() || read(hwnd, logBodyID) != "新结果" || calls.Load() != 2 {
						return result
					}
					if !checkCopySelection(hwnd, "新结果") {
						return result
					}
				}
				ok = true
				switch which {
				case "parent":
					cancel()
					sendControl.Call(hwnd, 0x113, 1, 0)
				case "cancel":
					click(cancelID)
				default:
					sendControl.Call(hwnd, 0x10, 0, 0)
				}
				return result
			})
			ret, _, _ := dialogBox.Call(uintptr(module), logDialogID, 0, init, 0)
			cancel()
			if d.waiting != nil {
				select {
				case <-d.waiting:
				case <-time.After(time.Second):
					t.Fatal("reader did not cancel")
				}
			}
			if ret != 1 || !ok || d.err != nil || int(calls.Load()) != len(seen) || which != "refresh" && calls.Load() != 1 {
				t.Fatal("diagnostic window", ret, ok, d.err, calls.Load(), len(seen))
			}
		})
	}
}
