//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Control IDs in scripts/build-windows-setup/testdata/setup.rc.
const (
	setupDialogID = 101
	nextID        = 1
	cancelID      = 2
	headingID     = 201
	stepID        = 202
	descriptionID = 203
	bodyID        = 204
	footerID      = 205
	backID        = 210
	cleanID       = 211
	preserveID    = 212
	resumeID      = 213
	recheckID     = 214
	detailsID     = 215
)

var (
	ui             = windows.NewLazySystemDLL("user32.dll")
	dialogBox      = ui.NewProc("DialogBoxParamW")
	endDialog      = ui.NewProc("EndDialog")
	item           = ui.NewProc("GetDlgItem")
	setText        = ui.NewProc("SetWindowTextW")
	enableControl  = ui.NewProc("EnableWindow")
	showControl    = ui.NewProc("ShowWindow")
	sendControl    = ui.NewProc("SendMessageW")
	checkRadio     = ui.NewProc("CheckRadioButton")
	setTimer       = ui.NewProc("SetTimer")
	setFocus       = ui.NewProc("SetFocus")
	getDPI         = ui.NewProc("GetDpiForWindow")
	gdi            = windows.NewLazySystemDLL("gdi32.dll")
	createFont     = gdi.NewProc("CreateFontW")
	deleteObject   = gdi.NewProc("DeleteObject")
	moduleHandle   = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	setupProcedure = windows.NewCallback(dialogProcedure)
	activeDialog   atomic.Pointer[setupDialog]
	errDialog      = errors.New("could not present Windows setup")
)

type setupDialog struct {
	ctx      context.Context
	steps    setupSteps
	selected route
	font     uintptr
	err      error
}

type methodControl struct {
	id          uintptr
	action      route
	label, note string
}

var methods = [...]methodControl{
	{cleanID, clean, "全新安装(&I)", "首次使用，安装 Windows Full 后登录。无需先安装原版。"},
	{preserveID, preserve, "迁移现有 Tailscale(&M)", "保留原节点及配置，准备备份和独立恢复程序。"},
	{resumeID, resume, "继续或恢复已有迁移(&R)", "检查之前的迁移记录，按原有时限继续或回退。"},
}

func (m methodControl) caption(s setupSteps) string {
	if m.action == s.eligible {
		if m.action == preserve && s.prepared {
			return "继续迁移现有 Tailscale(&M)　·　可用"
		}
		return m.label + "　·　可用"
	}
	return m.label + "　·　查看条件"
}

func textControl(hwnd uintptr, text string) bool {
	p, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return false
	}
	ok, _, _ := setText.Call(hwnd, uintptr(unsafe.Pointer(p)))
	return ok != 0
}

func control(hwnd, id uintptr) uintptr {
	h, _, _ := item.Call(hwnd, id)
	return h
}

func setControl(hwnd, id uintptr, text string, visible, enabled bool) bool {
	h := control(hwnd, id)
	if h == 0 || !textControl(h, text) {
		return false
	}
	// EnableWindow and ShowWindow return previous state, not success flags.
	var enable, show uintptr
	if enabled {
		enable = 1
	}
	if visible {
		show = 5 // SW_SHOW
	}
	enableControl.Call(h, enable)
	showControl.Call(h, show)
	return true
}

func (d *setupDialog) headingFont(hwnd uintptr) {
	dpi := uintptr(96)
	if getDPI.Find() == nil {
		if n, _, _ := getDPI.Call(hwnd); n > 0 {
			dpi = n
		}
	}
	face, err := windows.UTF16PtrFromString("Microsoft YaHei UI")
	if err != nil {
		return
	}
	// A font failure only affects emphasis. The resource's dialog font
	// remains valid on every supported Windows version.
	h := -int32(13 * dpi / 72)
	d.font, _, _ = createFont.Call(uintptr(h), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	if d.font != 0 {
		sendControl.Call(control(hwnd, headingID), 0x30, d.font, 1) // WM_SETFONT
	}
}

func (d *setupDialog) render(hwnd uintptr) bool {
	s := d.steps
	p := s.text()
	pick := s.page == methodStep
	done := s.page == completeStep
	back, cancel := "< 上一步(&B)", "取消"
	showBack := !done
	if s.page == desktopStep {
		back, cancel, showBack = "迁移与恢复(&R)", "跳过(&S)", s.migrated
	}
	ready := !pick || s.eligible == blocked || s.chosen == s.eligible
	alternate := "重新检查(&T)"
	openClient := s.page == desktopStep && s.eligible == configure && !s.preview
	if openClient {
		alternate = "打开客户端(&O)"
	}
	if !textControl(hwnd, p.title) ||
		!setControl(hwnd, headingID, p.heading, true, true) ||
		!setControl(hwnd, stepID, p.step, !done, true) ||
		!setControl(hwnd, descriptionID, p.description, true, true) ||
		!setControl(hwnd, bodyID, p.body, !pick, true) ||
		!setControl(hwnd, footerID, p.footer, true, true) ||
		!setControl(hwnd, recheckID, alternate, pick || openClient, pick || openClient) ||
		!setControl(hwnd, detailsID, "诊断日志(&D)", s.canCheck(), s.canCheck()) ||
		!setControl(hwnd, backID, back, showBack, s.page != welcomeStep && showBack) ||
		!setControl(hwnd, nextID, p.next, true, ready) ||
		!setControl(hwnd, cancelID, cancel, !done, !done) {
		return false
	}
	focus := uintptr(nextID)
	if pick {
		// Focusing an unchecked BS_AUTORADIOBUTTON can synchronously
		// deliver BN_CLICKED. Keep focus off every method until the user
		// makes a choice, including after a fresh diagnostic inspection.
		focus = recheckID
	}
	for _, m := range methods {
		if !setControl(hwnd, m.id, m.caption(s), pick, pick) ||
			!setControl(hwnd, m.id+10, m.note, pick, true) {
			return false
		}
		if pick && s.viewing == m.action {
			focus = m.id
		}
	}
	// Enter after Next must never double as permission to install.
	defaultID := uintptr(nextID)
	if (s.page == reviewStep || s.page == desktopStep) && !s.preview {
		focus = cancelID
		defaultID = cancelID
	}
	sendControl.Call(hwnd, 0x401, defaultID, 0) // DM_SETDEFID
	setFocus.Call(control(hwnd, focus))
	return true
}

func (d *setupDialog) handle(hwnd, id uintptr) (close bool) {
	switch id {
	case cancelID:
		return true
	case recheckID:
		if d.steps.page == desktopStep && d.steps.eligible == configure && !d.steps.preview {
			d.selected = desktopOnly
			return true
		}
		if d.steps.page != methodStep {
			return false
		}
		d.selected = recheck
		return true
	case detailsID:
		if !d.steps.canCheck() {
			return false
		}
		d.selected = details
		return true
	case backID:
		if d.steps.page == desktopStep {
			if d.steps.migrated && !d.steps.preview {
				d.selected = resume
				return true
			}
			return false
		}
		d.steps.back()
	case nextID:
		d.selected, close = d.steps.next()
		if close {
			return true
		}
	default:
		for _, m := range methods {
			if id == m.id && d.steps.page == methodStep {
				d.steps.choose(m.action)
				ok, _, _ := checkRadio.Call(hwnd, cleanID, resumeID, id)
				page := d.steps.text()
				if ok == 0 || !setControl(hwnd, footerID, page.footer, true, true) ||
					!setControl(hwnd, nextID, page.next, true, d.steps.eligible == blocked || d.steps.chosen != "") {
					d.err = errDialog
					return true
				}
				return false
			}
		}
		return false
	}
	if !d.render(hwnd) {
		d.err = errDialog
		return true
	}
	return false
}

// Use the executable's group icon only. The shared handles belong to the
// process. A missing image in an offline dialog test never changes setup.
func setSetupIcon(hwnd uintptr) {
	instance, _, _ := moduleHandle.Call(0)
	if instance == 0 {
		return
	}
	for kind, index := range []uintptr{49, 11} { // SM_CXSMICON, SM_CXICON
		size, _, _ := ui.NewProc("GetSystemMetrics").Call(index)
		h, _, _ := ui.NewProc("LoadImageW").Call(instance, 3, 1, size, size, 0x8000)
		if h != 0 {
			sendControl.Call(hwnd, 0x80, uintptr(kind), h)
		}
	}
}

func dialogProcedure(hwnd, msg, wparam, _ uintptr) uintptr {
	d := activeDialog.Load()
	if d == nil {
		return 0
	}
	switch msg {
	case 0x110: // WM_INITDIALOG
		setSetupIcon(hwnd)
		d.headingFont(hwnd)
		timer, _, _ := setTimer.Call(hwnd, 1, 500, 0)
		if timer != 0 && d.render(hwnd) {
			return 0 // focus explicitly assigned
		}
		d.err = errDialog
	case 0x111: // WM_COMMAND
		// BS_NOTIFY on Next gives a double-click its own notification.
		// Accept BN_CLICKED only, never BN_DOUBLECLICKED or focus changes.
		if wparam>>16 != 0 {
			return 0
		}
		if d.ctx.Err() == nil && !d.handle(hwnd, wparam&0xffff) {
			return 1
		}
	case 0x113: // WM_TIMER
		if d.ctx.Err() == nil {
			return 0
		}
	case 0x10: // WM_CLOSE
	default:
		return 0
	}
	if ok, _, _ := endDialog.Call(hwnd, 1); ok == 0 {
		d.err = errDialog
	}
	return 1
}

func showSteps(ctx context.Context, steps setupSteps) (route, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	d := &setupDialog{ctx: ctx, steps: steps}
	if !activeDialog.CompareAndSwap(nil, d) {
		return "", errDialog
	}
	defer activeDialog.Store(nil)
	instance, _, _ := moduleHandle.Call(0)
	if instance == 0 {
		return "", errDialog
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, _ := dialogBox.Call(instance, setupDialogID, 0, setupProcedure, 0)
	if d.font != 0 {
		if ok, _, _ := deleteObject.Call(d.font); ok == 0 {
			d.err = errDialog
		}
	}
	if result != 1 || d.err != nil || ctx.Err() != nil {
		return "", errors.Join(errDialog, ctx.Err())
	}
	return d.selected, nil
}

// ShowPreview has no payload, installation callback or ability to launch
// recovery. The same three pages display only a read-only plan.
func ShowPreview(ctx context.Context) error {
	for repeat := false; ; repeat = true {
		steps := newSetupSteps(Preview(ctx), true, "")
		if repeat {
			steps.page = methodStep
		}
		choice, err := showSteps(ctx, steps)
		if err != nil || choice != recheck {
			return err
		}
	}
}
