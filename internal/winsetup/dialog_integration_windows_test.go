//go:build windows && amd64 && integration && observer_setup_ui

package winsetup

import (
	"context"
	"flag"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var resourcePath = flag.String("setup-resource", "", "absolute path to the locally built setup or preview")

// Load only the compiled dialog template, never the program. A hidden
// modeless instance uses our real controls and a synthetic machine report.
func TestSetupDialogResource(t *testing.T) {
	if !filepath.IsAbs(*resourcePath) {
		t.Fatal("provide -setup-resource")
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
	create := ui.NewProc("CreateDialogParamW")
	destroy := ui.NewProc("DestroyWindow")
	proc := windows.NewCallback(func(_, _, _, _ uintptr) uintptr { return 0 })
	for _, r := range []route{clean, preserve, resume, blocked} {
		for _, preview := range []bool{false, true} {
			name := string(r)
			if preview {
				name += "-preview"
			}
			t.Run(name, func(t *testing.T) {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				hwnd, _, err := create.Call(uintptr(module), setupDialogID, 0, proc, 0)
				if hwnd == 0 {
					t.Fatal(err)
				}
				d := setupDialog{ctx: t.Context(), steps: newSetupSteps(report(observed(r), nil), preview, "")}
				defer func() {
					if ok, _, err := destroy.Call(hwnd); ok == 0 {
						t.Error(err)
					}
					if d.font != 0 {
						if ok, _, err := deleteObject.Call(d.font); ok == 0 {
							t.Error(err)
						}
					}
				}()
				d.headingFont(hwnd)
				if !d.render(hwnd) {
					t.Fatal("welcome")
				}
				check := func(id uintptr, visible, enabled bool, label string) {
					t.Helper()
					h := control(hwnd, id)
					var text [512]uint16
					ui.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
					style, _, _ := ui.NewProc("GetWindowLongW").Call(h, ^uintptr(15)) // GWL_STYLE
					on, _, _ := ui.NewProc("IsWindowEnabled").Call(h)
					if h == 0 || (style&0x10000000 != 0) != visible || (on != 0) != enabled || windows.UTF16ToString(text[:]) != label {
						t.Fatalf("wrong control %d on page %d: style=%x enabled=%d text=%q", id, d.steps.page, style, on, windows.UTF16ToString(text[:]))
					}
				}
				click := func(id uintptr, close bool) {
					t.Helper()
					if d.handle(hwnd, id) != close || d.err != nil {
						t.Fatal("unexpected transition", id, d.steps.page, d.err)
					}
				}
				check(backID, true, false, "< 上一步(&B)")
				check(headingID, true, true, "欢迎使用 Windows Full 安装向导")
				style, _, _ := ui.NewProc("GetWindowLongW").Call(control(hwnd, nextID), ^uintptr(15))
				if style&0x4000 == 0 { // BS_NOTIFY
					t.Fatal("double clicks on Next must be distinct from confirmation")
				}
				click(nextID, false)
				check(bodyID, false, true, "")
				check(footerID, true, true, d.steps.text().footer)
				check(nextID, true, r == blocked, d.steps.text().next)
				for _, m := range methods {
					check(m.id, true, r == m.action, m.label)
					check(m.id+10, true, true, m.note)
					if m.action != r {
						click(m.id, false)
						if d.steps.chosen != "" {
							t.Fatal("disabled method selected")
						}
					}
				}
				if r == blocked {
					click(nextID, true)
					if d.selected != "" {
						t.Fatal("blocked route allowed")
					}
					return
				}
				for _, m := range methods {
					if r == m.action {
						click(m.id, false)
						if checked, _, _ := ui.NewProc("IsDlgButtonChecked").Call(hwnd, m.id); checked != 1 {
							t.Fatal("radio not checked")
						}
					}
				}
				check(nextID, true, true, "下一步(&N) >")
				click(nextID, false)
				check(bodyID, true, true, d.steps.text().body)
				check(nextID, true, true, d.steps.text().next)
				if !preview {
					def, _, _ := sendControl.Call(hwnd, 0x400, 0, 0) // DM_GETDEFID
					if def&0xffff != cancelID {
						t.Fatal("review must not default to install", def)
					}
				}
				click(backID, false)
				check(nextID, true, true, "下一步(&N) >")
				click(nextID, false)
				click(cancelID, true)
				if d.selected != "" {
					t.Fatal("cancel should not install")
				}
				click(nextID, true)
				if preview && d.selected != "" || !preview && d.selected != r {
					t.Fatal("wrong final action", d.selected)
				}
			})
		}
	}
	t.Run("modal", func(t *testing.T) { testHiddenModal(t, module) })
}

// Drive the actual window procedure while Windows is initializing the
// modal dialog, before it can become visible. No installer is attached.
func testHiddenModal(t *testing.T, module windows.Handle) {
	for _, end := range []string{"finish", "preview", "close", "cancel", "timeout"} {
		t.Run(end, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := setupDialog{ctx: ctx, steps: newSetupSteps(report(observed(clean), nil), end == "preview", "")}
			if !activeDialog.CompareAndSwap(nil, &d) {
				t.Fatal("dialog in use")
			}
			defer activeDialog.Store(nil)
			var reviewed bool
			init := windows.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
				result := dialogProcedure(hwnd, msg, wp, lp)
				if msg != 0x110 || d.err != nil { // WM_INITDIALOG
					return result
				}
				click := func(id, notification uintptr) {
					sendControl.Call(hwnd, 0x111, id|(notification<<16), control(hwnd, id))
				}
				click(nextID, 0)
				click(cleanID, 0)
				click(nextID, 0)
				click(nextID, 5) // BN_DOUBLECLICKED cannot authorize installation
				reviewed = d.steps.page == reviewStep && d.selected == ""
				switch end {
				case "close":
					sendControl.Call(hwnd, 0x10, 0, 0)
				case "cancel":
					click(cancelID, 0)
				case "timeout":
					cancel()
					sendControl.Call(hwnd, 0x113, 1, 0)
				default:
					click(nextID, 0)
				}
				// A failure to close must not leave a test window on screen.
				cancel()
				return result
			})
			n, _, _ := dialogBox.Call(uintptr(module), setupDialogID, 0, init, 0)
			if d.font != 0 {
				if ok, _, err := deleteObject.Call(d.font); ok == 0 {
					t.Error(err)
				}
			}
			want := route("")
			if end == "finish" {
				want = clean
			}
			if n != 1 || d.err != nil || !reviewed || d.selected != want {
				t.Fatal("modal decision", n, d.err, reviewed, d.selected)
			}
		})
	}
}
