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
	for _, tc := range []struct {
		action   route
		prepared bool
	}{
		{clean, false}, {preserve, false}, {preserve, true}, {resume, false}, {blocked, false},
	} {
		r := tc.action
		observations := observed(r)
		if tc.prepared {
			observations.stock.Workstation, observations.stock.ServerX64 = true, false
			observations.private, observations.recovery, observations.stock.Destination = "present", "present", "present"
			observations.noGuard, observations.evidence = false, preparedOnly
		}
		for _, preview := range []bool{false, true} {
			name := string(r)
			if tc.prepared {
				name = "prepared"
			}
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
				d := setupDialog{ctx: t.Context(), steps: newSetupSteps(report(observations, nil), preview, "")}
				defer func() {
					if ok, _, err := destroy.Call(hwnd); ok == 0 {
						t.Error(err)
					}
					if d.accent != 0 {
						if ok, _, err := deleteObject.Call(d.accent); ok == 0 {
							t.Error(err)
						}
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
				if !preview && r == clean {
					for _, s := range []setupSteps{
						{page: desktopStep, eligible: configure, installed: true},
						{page: desktopStep, eligible: configure},
						{page: desktopStep, eligible: configure, migrated: true},
					} {
						d.steps = s
						if !d.render(hwnd) {
							t.Fatal("desktop")
						}
						check(headingID, true, true, "Windows Full 已在运行")
						label := "安装并打开客户端(&O)"
						if s.installed {
							label = "打开客户端(&O)"
						}
						check(nextID, true, true, label)
						check(cancelID, true, true, "关闭")
						check(moreID, true, true, "更多选项(&V)")
						check(detailsID, false, false, "诊断日志(&D)")
						check(backID, false, false, "迁移与恢复(&R)")
						check(recheckID, false, false, "重新检查(&T)")
						for _, id := range []uintptr{detailsID, backID, recheckID, independentID, trayID} {
							click(id, false)
							if d.selected != "" {
								t.Fatal("hidden control activated", id)
							}
						}
						def, _, _ := sendControl.Call(hwnd, 0x400, 0, 0) // DM_GETDEFID
						if def&0xffff != cancelID {
							t.Fatal("default action must skip")
						}
						click(nextID, true)
						if d.selected != desktopOnly {
							t.Fatal("open client must not request enrollment")
						}
						d.selected = ""
						click(preserveID, false)
						click(cancelID, true)
						if d.selected != "" {
							t.Fatal("skip started setup")
						}
						click(moreID, false)
						check(moreID, true, true, "收起选项(&V)")
						check(nextID, true, true, label)
						check(detailsID, true, true, "诊断日志(&D)")
						check(backID, s.migrated, s.migrated, "迁移与恢复(&R)")
						check(recheckID, true, true, "监控同步(&M)")
						click(backID, s.migrated)
						if s.migrated != (d.selected == resume) {
							t.Fatal("recovery entry")
						}
						d.selected = ""
						click(detailsID, true)
						if d.selected != details {
							t.Fatal("diagnostics")
						}
						d.selected = ""
						click(recheckID, true)
						if d.selected != configure {
							t.Fatal("configuration")
						}
						d.selected = ""
					}
					d.steps = newSetupSteps(report(observations, nil), preview, "")
					if !d.render(hwnd) {
						t.Fatal("return")
					}
				}
				check(backID, true, false, "< 上一步(&B)")
				check(headingID, true, true, "欢迎使用 Windows Full 安装向导")
				checkLog := func() {
					t.Helper()
					check(detailsID, !preview, !preview, "诊断日志(&D)")
					click(detailsID, !preview)
					if !preview && d.selected != details || preview && d.selected != "" {
						t.Fatal("log button enabled an installation action")
					}
					d.selected = ""
				}
				checkLog()
				style, _, _ := ui.NewProc("GetWindowLongW").Call(control(hwnd, nextID), ^uintptr(15))
				if style&0x4000 == 0 { // BS_NOTIFY
					t.Fatal("double clicks on Next must be distinct from confirmation")
				}
				click(nextID, false)
				check(bodyID, false, true, "")
				click(recheckID, true)
				if d.selected != recheck {
					t.Fatal("recheck did not return a fresh inspection")
				}
				d.selected = ""
				check(recheckID, true, true, "重新检查(&T)")
				checkLog()
				check(footerID, true, true, d.steps.text().footer)
				check(nextID, true, r == blocked, d.steps.text().next)
				if tc.prepared {
					check(preserveID, true, true, "继续迁移现有 Tailscale(&M)　·　可用")
					check(resumeID, true, true, "继续或恢复已有迁移(&R)　·　查看条件")
					for _, other := range []uintptr{resumeID, cleanID} {
						click(preserveID, false)
						check(nextID, true, true, "下一步(&N) >")
						click(other, false)
						check(nextID, true, false, "下一步(&N) >")
						click(nextID, false)
						if d.steps.page != methodStep || d.selected != "" || d.steps.chosen != "" {
							t.Fatal("viewing another method preserved migration consent")
						}
					}
				}
				for _, m := range methods {
					check(m.id, true, true, m.caption(d.steps))
					check(m.id+10, true, true, m.note)
					if m.action != r {
						click(m.id, false)
						if d.steps.chosen != "" || d.steps.viewing != m.action {
							t.Fatal("ineligible method became executable or uninspectable")
						}
						check(nextID, true, r == blocked, d.steps.text().next)
						check(footerID, true, true, d.steps.text().footer)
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
				checkLog()
				click(recheckID, false)
				if d.selected != "" || d.steps.page != reviewStep {
					t.Fatal("a hidden method control changed approval")
				}
				check(bodyID, true, true, d.steps.text().body)
				check(nextID, true, true, d.steps.text().next)
				if tc.prepared && !preview {
					check(headingID, true, true, "继续准备迁移")
					check(nextID, true, true, "检查并继续(&M)")
				}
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
	t.Run("focus", func(t *testing.T) { testFreshMethodFocus(t, module) })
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
			if d.accent != 0 {
				if ok, _, err := deleteObject.Call(d.accent); ok == 0 {
					t.Error(err)
				}
			}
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

// Run the actual modal procedure through WM_INITDIALOG. With a no-op
// procedure, SetFocus on an automatic radio button can send BN_CLICKED
// without exercising our handler. No install or service actions are wired.
func testFreshMethodFocus(t *testing.T, module windows.Handle) {
	for _, tc := range []struct {
		name     string
		action   route
		prepared bool
	}{
		{"clean", clean, false}, {"migrate", preserve, false}, {"prepared", preserve, true}, {"recovery", resume, false},
	} {
		for _, returning := range []bool{false, true} {
			name := tc.name + "-welcome"
			if returning {
				name = tc.name + "-recheck"
			}
			t.Run(name, func(t *testing.T) {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				s := newSetupSteps(Report{Action: tc.action, Prepared: tc.prepared}, false, "")
				if returning {
					s.page = methodStep
				}
				d := setupDialog{ctx: t.Context(), steps: s}
				if !activeDialog.CompareAndSwap(nil, &d) {
					t.Fatal("dialog already active")
				}
				defer activeDialog.Store(nil)
				fresh, chosen := false, false
				proc := windows.NewCallback(func(h, msg, wp, lp uintptr) uintptr {
					v := dialogProcedure(h, msg, wp, lp)
					if msg != 0x110 || d.err != nil {
						return v
					}
					defer sendControl.Call(h, 0x111, cancelID, control(h, cancelID))
					click := func(id uintptr) { sendControl.Call(h, 0x111, id, control(h, id)) }
					if !returning {
						click(nextID)
					}
					enabled := func() bool { on, _, _ := ui.NewProc("IsWindowEnabled").Call(control(h, nextID)); return on != 0 }
					fresh = d.steps.page == methodStep && d.steps.viewing == "" && d.steps.chosen == "" && !enabled()
					for _, m := range methods {
						checked, _, _ := ui.NewProc("IsDlgButtonChecked").Call(h, m.id)
						if checked != 0 {
							fresh = false
						}
					}
					if !fresh {
						return v
					}
					click(nextID)
					if d.steps.page != methodStep {
						fresh = false
						return v
					}
					for _, m := range methods {
						if m.action != tc.action {
							continue
						}
						click(m.id)
						checked, _, _ := ui.NewProc("IsDlgButtonChecked").Call(h, m.id)
						chosen = checked == 1 && d.steps.chosen == tc.action && enabled()
						click(nextID)
						chosen = chosen && d.steps.page == reviewStep && d.selected == ""
					}
					return v
				})
				result, _, _ := dialogBox.Call(uintptr(module), setupDialogID, 0, proc, 0)
				if d.accent != 0 {
					if ok, _, err := deleteObject.Call(d.accent); ok == 0 {
						t.Error(err)
					}
				}
				if d.font != 0 {
					if ok, _, err := deleteObject.Call(d.font); ok == 0 {
						t.Error(err)
					}
				}
				if result != 1 || d.err != nil || !fresh || !chosen || d.selected != "" {
					t.Fatal("unexpected method activation", fresh, chosen, d.err)
				}
			})
		}
	}
}
