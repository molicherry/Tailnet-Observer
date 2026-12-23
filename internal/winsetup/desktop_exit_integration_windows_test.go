//go:build windows && amd64 && integration && observer_setup_ui

package winsetup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type fixtureClass struct {
	Size, Style                   uint32
	Proc                          uintptr
	ExtraClass, ExtraWindow       int32
	Instance, Icon, Cursor, Brush uintptr
	Menu, Name                    *uint16
	SmallIcon                     uintptr
}

// Own both test windows in a child, exactly as in the desktop/tray pair.
// The test never looks up a real installation or signals a real user app.
func TestExitWindowHelper(t *testing.T) {
	mode := os.Getenv("OBSERVER_EXIT_WINDOW_FIXTURE")
	if mode == "" {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var main, tray uintptr
	quit := ui.NewProc("PostQuitMessage")
	destroy := ui.NewProc("DestroyWindow")
	def := ui.NewProc("DefWindowProcW")
	proc := windows.NewCallback(func(hwnd, msg, w, l uintptr) uintptr {
		switch msg {
		case 0x10:
			if hwnd == tray {
				destroy.Call(hwnd)
				tray = 0
				fmt.Println("TRAY")
			} else if hwnd == main {
				if tray != 0 {
					fmt.Println("WRONG ORDER")
				}
				fmt.Println("MAIN")
				if mode != "timeout" {
					quit.Call(0)
				}
			}
			return 0
		case 0x8001: // fixture shutdown
			quit.Call(0)
			return 0
		}
		v, _, _ := def.Call(hwnd, msg, w, l)
		return v
	})
	module, _, _ := moduleHandle.Call(0)
	classes := map[string]uintptr{}
	add := func(name string) uintptr {
		class, e := windows.UTF16PtrFromString(name)
		if e != nil {
			t.Fatal(e)
		}
		c := fixtureClass{Instance: module, Proc: proc, Name: class}
		c.Size = uint32(unsafe.Sizeof(c))
		atom := classes[name]
		if atom == 0 {
			atom, _, e = ui.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&c)))
			if atom == 0 {
				t.Fatal(e)
			}
			classes[name] = atom
		}
		hwnd, _, e := ui.NewProc("CreateWindowExW").Call(0x80, atom, 0, 0x80000000, 0, 0, 1, 1, 0, 0, module, 0)
		if hwnd == 0 {
			t.Fatal(e)
		}
		return hwnd
	}
	main = add(clientWindowClass)
	if mode != "main" {
		tray = add(clientTrayClass)
	}
	if mode == "disabled" {
		enableControl.Call(main, 0)
	}
	if mode == "duplicate" {
		add(clientTrayClass)
	}
	fmt.Printf("READY %d\n", main)
	for {
		var m struct {
			hwnd    uintptr
			id      uint32
			w, l    uintptr
			time    uint32
			x, y    int32
			private uint32
		}
		ok, _, _ := ui.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ok) <= 0 {
			break
		}
		ui.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
	if tray != 0 {
		destroy.Call(tray)
	}
	destroy.Call(main)
}

func TestCloseOnlyVerifiedWindowPair(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		exit       bool
	}{
		{"tray", "TRAY MAIN", true}, {"main", "MAIN", true},
		{"disabled", "", false}, {"duplicate", "", false},
		{"timeout", "TRAY MAIN", false}, {"canceled", "", false}, {"mismatch", "", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			self, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			cmd := exec.CommandContext(ctx, self, "-test.run=^TestExitWindowHelper$")
			cmd.Env = append(os.Environ(), "OBSERVER_EXIT_WINDOW_FIXTURE="+tc.mode)
			stdout, e := cmd.StdoutPipe()
			if e != nil {
				t.Fatal(e)
			}
			if e := cmd.Start(); e != nil {
				t.Fatal(e)
			}
			finished := false
			defer func() {
				if !finished {
					cancel()
					if err := cmd.Wait(); err != nil {
						t.Log("child stopped after test failure")
					}
				}
			}()
			sc := bufio.NewScanner(stdout)
			var hwnd uintptr
			if !sc.Scan() {
				t.Fatal("helper ended")
			}
			if _, e := fmt.Sscanf(sc.Text(), "READY %d", &hwnd); e != nil || hwnd == 0 {
				t.Fatal("helper not ready", sc.Text())
			}
			id := uint32(cmd.Process.Pid)
			h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, id)
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if err := windows.CloseHandle(h); err != nil {
					t.Error(err)
				}
			}()
			step, stop := context.WithTimeout(ctx, 4*time.Second)
			defer stop()
			switch tc.mode {
			case "canceled":
				stop()
			case "timeout":
				var short context.CancelFunc
				step, short = context.WithTimeout(ctx, 550*time.Millisecond)
				defer short()
			}
			if tc.mode == "mismatch" {
				e = askWindowToClose(step, windows.HWND(hwnd), windows.GetCurrentProcessId(), clientWindowClass, h)
			} else {
				e = requestClientExit(step, id, h)
			}
			if tc.exit != (e == nil) || e != nil && !errors.Is(e, errDesktopBusy) {
				t.Fatalf("unverified exit result: %v", e)
			}
			if !tc.exit {
				var current uint32
				if _, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &current); err != nil || current != id || !isLiveClient(h) {
					t.Fatal("busy fixture was closed")
				}
				closeMessage.Call(hwnd, 0x8001, 0, 0)
			}
			var events []string
			for sc.Scan() {
				if sc.Text() != "PASS" {
					events = append(events, sc.Text())
				}
			}
			finished = true
			if err := cmd.Wait(); err != nil || sc.Err() != nil || strings.Join(events, " ") != tc.want {
				t.Fatal("exit sequence", err, sc.Err(), events)
			}
		})
	}
}
