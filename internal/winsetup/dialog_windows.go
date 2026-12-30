//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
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
	independentID = 216
	trayID        = 217
	consentID     = 218
	moreID        = 219
	sidebarID     = 220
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
	accent   uintptr
	contrast bool
	work     func() error
	progress <-chan error
	started  time.Time
	elapsed  int
	workErr  error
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

func dialogFont(hwnd uintptr, points int32) uintptr {
	dpi := uintptr(96)
	if getDPI.Find() == nil {
		if n, _, _ := getDPI.Call(hwnd); n > 0 {
			dpi = n
		}
	}
	face, err := windows.UTF16PtrFromString("Microsoft YaHei UI")
	if err != nil {
		return 0
	}
	// A font failure only affects emphasis. The resource's dialog font
	// remains valid on every supported Windows version.
	h := -int32(uintptr(points) * dpi / 72)
	font, _, _ := createFont.Call(uintptr(h), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	return font
}

func (d *setupDialog) headingFont(hwnd uintptr) {
	d.font = dialogFont(hwnd, 15)
	if d.font != 0 {
		sendControl.Call(control(hwnd, headingID), 0x30, d.font, 1) // WM_SETFONT
	}
	d.accent = dialogFont(hwnd, 10)
	if d.accent != 0 {
		for _, id := range []uintptr{231, 232, 233, cleanID, preserveID, resumeID} {
			sendControl.Call(control(hwnd, id), 0x30, d.accent, 1)
		}
	}
}

func (d *setupDialog) render(hwnd uintptr) bool {
	s := d.steps
	p := s.text()
	pick := s.page == methodStep
	done := s.page == completeStep || s.page == originalOnlineStep
	back, cancel := "< 上一步(&B)", "取消"
	working := s.page == progressStep
	showBack := !done && !working && s.page != ownershipStep && s.page != problemStep
	if s.page == recommendStep {
		back, showBack = "安装条件(&B)", s.expanded && s.moreAvailable()
	}
	if s.updatePage() {
		showBack = false
		done = s.page == updateStep && !s.updateAllowed() && (s.preview || s.eligible != blocked)
		if s.page == updateKeepStep {
			cancel = "回退旧版(&R)"
		}
	}
	if s.page == desktopStep {
		back, cancel, showBack = "迁移与恢复(&R)", "关闭", s.expanded && s.canReviewConversion()
	}
	if s.page == desktopRetryStep {
		cancel, showBack = "稍后再试(&S)", false
	}
	ready := !pick || s.eligible == blocked || s.chosen == s.eligible
	alternate := "重新检查(&T)"
	independent := "转为独立安装(&I)"
	showIndependent := s.expanded && (s.canReviewConversion() || s.canReviewBundle())
	if s.canReviewBundle() {
		independent = "检查原版登记(&I)"
	}
	configureClient := s.page == desktopStep && s.moreAvailable() && s.expanded
	if configureClient {
		alternate = "监控同步(&M)"
	}
	if s.page == ownershipStep {
		ready = !s.availableConversion() || s.acknowledged
	}
	if s.page == reviewStep && s.canCombine() {
		ready, alternate = s.acknowledged, "仅迁移(&K)"
	}
	if s.updatePage() {
		ready = done || s.page == updateStep && s.eligible == blocked || s.updateAllowed() && (!s.needsConsent() || s.acknowledged)
	}
	review := pick || configureClient || s.page == reviewStep && s.canCombine() ||
		s.page == updateUndoStep
	tray := configureClient && s.installed && !s.updating
	showLog := s.canCheck() && (!s.moreAvailable() || s.expanded)
	more := "更多选项(&V)"
	if s.expanded {
		more = "收起选项(&V)"
	}
	panels := s.panels()
	for j := 0; j < 3; j++ {
		var entry setupPanel
		if j < len(panels) {
			entry = panels[j]
		}
		if !setControl(hwnd, uintptr(231+j), entry.title, j < len(panels), true) ||
			!setControl(hwnd, uintptr(241+j), entry.note, j < len(panels), true) {
			return false
		}
	}
	if !positionControls(hwnd, s) ||
		!textControl(hwnd, p.title) ||
		!setControl(hwnd, headingID, p.heading, true, true) ||
		!setControl(hwnd, stepID, p.step, p.step != "", true) ||
		!setControl(hwnd, descriptionID, p.description, true, true) ||
		!setControl(hwnd, bodyID, p.body, !pick && len(panels) == 0, true) ||
		!setControl(hwnd, footerID, p.footer, true, true) ||
		!setControl(hwnd, recheckID, alternate, review, review) ||
		!setControl(hwnd, detailsID, "诊断日志(&D)", showLog, showLog) ||
		!setControl(hwnd, moreID, more, s.moreAvailable(), s.moreAvailable()) ||
		!setControl(hwnd, backID, back, showBack, s.page != welcomeStep && showBack) ||
		!setControl(hwnd, independentID, independent, showIndependent, showIndependent) ||
		!setControl(hwnd, trayID, "登录时启动(&T)", tray, tray) ||
		!setControl(hwnd, consentID, s.consentText(), s.needsConsent(), s.needsConsent()) ||
		!setControl(hwnd, nextID, p.next, !working, ready && !working) ||
		!setControl(hwnd, cancelID, cancel, !done && !working && (s.page != ownershipStep || s.availableConversion()), !done && !working) {
		return false
	}
	invalidateWindow.Call(hwnd, 0, 1)
	invalidateWindow.Call(control(hwnd, sidebarID), 0, 1)
	if s.needsConsent() {
		checked := uintptr(0)
		if s.acknowledged {
			checked = 1
		}
		sendControl.Call(control(hwnd, consentID), 0xf1, checked, 0) // BM_SETCHECK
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
		if pick && s.viewing == "" {
			// A previous visit to More options may have left a checked radio
			// in the dialog resource. Clear it with the underlying selection.
			sendControl.Call(control(hwnd, m.id), 0xf1, 0, 0) // BM_SETCHECK
		}
		if pick && s.viewing == m.action {
			focus = m.id
		}
	}
	// Enter after Next must never double as permission to install.
	defaultID := uintptr(nextID)
	if (s.page == recommendStep || s.page == reviewStep || s.page == desktopStep || s.page == desktopRetryStep || s.needsConsent() || s.updateAllowed()) && !s.preview {
		focus = cancelID
		defaultID = cancelID
	}
	if s.expanded && s.moreAvailable() {
		focus = moreID
	}
	sendControl.Call(hwnd, 0x401, defaultID, 0) // DM_SETDEFID
	setFocus.Call(control(hwnd, focus))
	return true
}

func (d *setupDialog) handle(hwnd, id uintptr) (close bool) {
	if d.steps.page == progressStep {
		return false
	}
	switch id {
	case moreID:
		if !d.steps.moreAvailable() {
			return false
		}
		d.steps.expanded = !d.steps.expanded
	case consentID:
		if d.steps.needsConsent() {
			checked, _, _ := sendControl.Call(control(hwnd, consentID), 0xf0, 0, 0)
			d.steps.acknowledged = checked == 1
			if d.steps.page == recommendStep {
				if !textControl(control(hwnd, nextID), d.steps.text().next) {
					d.err = errDialog
					return true
				}
			} else {
				enableControl.Call(control(hwnd, nextID), checked&1)
			}
		}
		return false
	case independentID:
		if !d.steps.expanded {
			return false
		}
		if d.steps.canReviewBundle() {
			d.selected = checkBundleShell
			return true
		}
		if d.steps.canReviewConversion() {
			d.selected = checkOwnership
			return true
		}
		return false
	case trayID:
		if d.steps.expanded && d.steps.page == desktopStep && d.steps.eligible == configure && d.steps.installed &&
			!d.steps.updating && !d.steps.preview {
			d.selected = traySettings
			return true
		}
		return false
	case cancelID:
		return true
	case recheckID:
		if d.steps.page == reviewStep && d.steps.canCombine() {
			d.selected = preserve
			return true
		}
		if d.steps.page == desktopStep && d.steps.expanded && d.steps.moreAvailable() {
			d.selected = configure
			return true
		}
		if d.steps.page != methodStep && d.steps.page != updateUndoStep {
			return false
		}
		d.selected = recheck
		return true
	case detailsID:
		if !d.steps.canCheck() || d.steps.moreAvailable() && !d.steps.expanded {
			return false
		}
		d.selected = details
		return true
	case backID:
		if d.steps.page == recommendStep {
			if !d.steps.expanded || !d.steps.moreAvailable() {
				return false
			}
			d.steps.expanded, d.steps.acknowledged = false, false
			d.steps.page = methodStep
			break
		}
		if d.steps.page == desktopStep {
			if d.steps.expanded && d.steps.canReviewConversion() {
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
				invalidateWindow.Call(hwnd, 0, 1)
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

func dialogProcedure(hwnd, msg, wparam, lparam uintptr) uintptr {
	d := activeDialog.Load()
	if d == nil {
		return 0
	}
	if reply, handled := d.draw(hwnd, msg, wparam, lparam); handled {
		return reply
	}
	switch msg {
	case 0x110: // WM_INITDIALOG
		d.contrast = highContrast()
		setSetupIcon(hwnd)
		if d.steps.page == progressStep {
			if menu, _, _ := ui.NewProc("GetSystemMenu").Call(hwnd, 0); menu != 0 {
				ui.NewProc("EnableMenuItem").Call(menu, 0xf060, 1)
			}
		}
		d.headingFont(hwnd)
		timer, _, _ := setTimer.Call(hwnd, 1, 500, 0)
		if timer != 0 && d.render(hwnd) {
			if d.steps.page == progressStep && d.work != nil {
				finish := make(chan error, 1)
				d.progress = finish
				d.started = time.Now()
				go func(run func() error) { finish <- run() }(d.work)
			}
			return 0 // focus explicitly assigned
		}
		d.err = errDialog
	case 0x111: // WM_COMMAND
		// BS_NOTIFY on Next gives a double-click its own notification.
		// Accept BN_CLICKED only, never BN_DOUBLECLICKED or focus changes.
		if wparam>>16 != 0 {
			return 0
		}
		if d.progress != nil || d.ctx.Err() == nil && !d.handle(hwnd, wparam&0xffff) {
			return 1
		}
	case 0x113: // WM_TIMER
		if d.steps.page == updateKeepStep {
			remaining := time.Until(d.steps.deadline)
			if remaining <= 0 {
				break
			}
			seconds := int(remaining / time.Second)
			if seconds != d.elapsed {
				d.elapsed = seconds
				if !textControl(control(hwnd, stepID), remainingLabel(remaining)) {
					d.err = errDialog
					break
				}
			}
		}
		if d.progress != nil {
			select {
			case d.workErr = <-d.progress:
				d.progress = nil
			default:
				// Only update the timer label. Never redraw the full page,
				// report an invented percentage, or end the worker early.
				seconds := int(time.Since(d.started) / time.Second)
				if seconds != d.elapsed && !d.started.IsZero() {
					d.elapsed = seconds
					if !textControl(control(hwnd, stepID), fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)) {
						d.err = errDialog
					}
				}
				return 0
			}
		} else if d.ctx.Err() == nil {
			return 0
		}
	case 0x10: // WM_CLOSE
		if d.progress != nil {
			return 1
		}
	default:
		return 0
	}
	if ok, _, _ := endDialog.Call(hwnd, 1); ok == 0 {
		d.err = errDialog
	}
	return 1
}

func showSteps(ctx context.Context, steps setupSteps) (route, error) {
	return presentSetup(&setupDialog{ctx: ctx, steps: steps})
}

// Start work only once a responsive, read-only progress window exists.
// Never abandon an active service transaction on window teardown.
func showProgress(ctx context.Context, heading, message string, run func() error) error {
	d := &setupDialog{ctx: ctx, steps: setupSteps{page: progressStep, completed: heading, finding: message}, work: run}
	_, err := presentSetup(d)
	if d.progress != nil {
		d.workErr = <-d.progress
	}
	return errors.Join(err, d.workErr)
}

func presentSetup(d *setupDialog) (route, error) {
	ctx := d.ctx
	if err := ctx.Err(); err != nil {
		return "", err
	}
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
	if d.accent != 0 {
		if ok, _, _ := deleteObject.Call(d.accent); ok == 0 {
			d.err = errDialog
		}
	}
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
// recovery. The recommendation is a read-only plan.
func ShowPreview(ctx context.Context) error {
	_, err := showSteps(ctx, recommendedSteps(Preview(ctx), true, ""))
	return err
}
