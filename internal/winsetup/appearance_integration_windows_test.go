//go:build windows && amd64 && integration && observer_setup_ui

package winsetup

import (
	"flag"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var screenDir = flag.String("setup-screens", "", "optional empty directory for rendered synthetic, hidden setup pages")

// Ask the test's own modeless dialog to paint into a private bitmap. No
// screen, desktop, applications or real machine findings are captured.
func renderPage(t *testing.T, hwnd uintptr, name string) {
	t.Helper()
	var r box
	if ok, _, _ := ui.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 ||
		r.right < 480 || r.bottom < 270 || r.right > 4096 || r.bottom > 4096 {
		t.Fatal("bad window geometry", r)
	}
	if *screenDir == "" {
		return
	}
	dc, _, _ := gdi.NewProc("CreateCompatibleDC").Call(0)
	if dc == 0 {
		t.Fatal("no private DC")
	}
	defer gdi.NewProc("DeleteDC").Call(dc)
	var data *byte
	bmi := [11]int32{40, r.right, -r.bottom, 32<<16 | 1}
	bitmap, _, _ := gdi.NewProc("CreateDIBSection").Call(dc, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&data)), 0, 0)
	if bitmap == 0 || data == nil {
		t.Fatal("bitmap")
	}
	defer deleteObject.Call(bitmap)
	old, _, _ := selectObject.Call(dc, bitmap)
	defer selectObject.Call(dc, old)
	// WM_PRINT on a hidden top-level window adds the nonclient offset to
	// children even when the caller requests only the client area.
	sendControl.Call(hwnd, 0x14, dc, 0)
	for _, id := range []uintptr{sidebarID, headingID, stepID, descriptionID, bodyID, cleanID, preserveID, resumeID,
		221, 222, 223, 231, 232, 233, 241, 242, 243, consentID, footerID, independentID, trayID, recheckID, detailsID, backID, moreID, nextID, cancelID,
		logTitleID, logHintID, logBodyID, logMessageID, logRefreshID, logCopyID} {
		child := control(hwnd, id)
		if child == 0 {
			continue
		}
		style, _, _ := ui.NewProc("GetWindowLongW").Call(child, ^uintptr(15))
		if style&0x10000000 == 0 {
			continue
		}
		var rect box
		ui.NewProc("GetWindowRect").Call(child, uintptr(unsafe.Pointer(&rect)))
		ui.NewProc("MapWindowPoints").Call(0, hwnd, uintptr(unsafe.Pointer(&rect)), 2)
		if rect.left < 0 || rect.right > r.right || rect.top < 0 || rect.bottom > r.bottom {
			t.Fatal("control outside dialog", id)
		}
		saved, _, _ := gdi.NewProc("SaveDC").Call(dc)
		gdi.NewProc("SetViewportOrgEx").Call(dc, uintptr(rect.left), uintptr(rect.top), 0)
		gdi.NewProc("IntersectClipRect").Call(dc, 0, 0, uintptr(rect.right-rect.left), uintptr(rect.bottom-rect.top))
		sendControl.Call(child, 0x317, dc, 0x0c)
		gdi.NewProc("RestoreDC").Call(dc, saved)
	}
	gdi.NewProc("GdiFlush").Call()
	buf := unsafe.Slice(data, int(r.right*r.bottom)*4)
	img := image.NewRGBA(image.Rect(0, 0, int(r.right), int(r.bottom)))
	for i := 0; i < len(buf); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = buf[i+2], buf[i+1], buf[i], 255
	}
	f, e := os.OpenFile(filepath.Join(*screenDir, name+".png"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		t.Fatal(e)
	}
	if err := png.Encode(f, img); f.Close() != nil || err != nil {
		t.Fatal("write preview", err)
	}
}

func TestMaintenanceViews(t *testing.T) {
	if !filepath.IsAbs(*resourcePath) || (*screenDir != "" && !filepath.IsAbs(*screenDir)) {
		t.Fatal("provide absolute paths")
	}
	module, err := windows.LoadLibraryEx(*resourcePath, 0, windows.LOAD_LIBRARY_AS_DATAFILE_EXCLUSIVE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e := windows.FreeLibrary(module); e != nil {
			t.Error(e)
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer activateDialogTheme(t)()
	d := setupDialog{ctx: t.Context()}
	if !activeDialog.CompareAndSwap(nil, &d) {
		t.Fatal("dialog already running")
	}
	defer activeDialog.Store(nil)
	hwnd, _, e := ui.NewProc("CreateDialogParamW").Call(uintptr(module), setupDialogID, 0, setupProcedure, 0)
	if hwnd == 0 {
		t.Fatal(e)
	}
	defer func() {
		if ok, _, _ := ui.NewProc("DestroyWindow").Call(hwnd); ok == 0 {
			t.Error("DestroyWindow")
		}
		if d.accent != 0 {
			deleteObject.Call(d.accent)
		}
		if d.font != 0 {
			deleteObject.Call(d.font)
		}
	}()
	s := newSetupSteps(Report{Action: preserve, Original: "1.106.6"}, false, "")
	shot := func(name string, s setupSteps) {
		t.Helper()
		d.steps = s
		if !d.render(hwnd) {
			t.Fatal("render", name)
		}
		if s.page == methodStep && s.viewing == preserve {
			if d.handle(hwnd, preserveID) {
				t.Fatal("unexpected close")
			}
		}
		renderPage(t, hwnd, name)
	}
	for _, action := range []route{clean, preserve, resume, blocked} {
		guided := recommendedSteps(Report{Action: action, Original: "1.106.6"}, false, "")
		guided.canAdopt = action == preserve
		shot("guided-"+string(action), guided)
		if guided.moreAvailable() {
			guided.expanded = true
			shot("advanced-"+string(action), guided)
		}
	}
	shot("problem", setupSteps{page: problemStep, finding: "请先保存工作，正常重启电脑，然后重新检查。"})
	shot("welcome", s)
	s.page = methodStep
	if !s.choose(preserve) {
		t.Fatal("choose")
	}
	shot("method", s)
	s.page = reviewStep
	shot("migration", s)
	s.canAdopt = true
	shot("migrate-independent", s)
	if d.handle(hwnd, nextID) || d.steps.acknowledged {
		t.Fatal("combined migration without consent")
	}
	if !d.handle(hwnd, recheckID) || d.selected != preserve {
		t.Fatal("missing retain-original route")
	}
	sendControl.Call(control(hwnd, consentID), 0xf1, 1, 0)
	if d.handle(hwnd, consentID) || !d.steps.acknowledged ||
		!d.handle(hwnd, nextID) || d.selected != preserveAndAdopt {
		t.Fatal("lost explicit combined route")
	}
	s = setupSteps{page: desktopStep, eligible: configure, migrated: true, updating: true}
	shot("update", s)
	if d.handle(hwnd, independentID) || d.handle(hwnd, moreID) {
		t.Fatal("hidden conversion or disclosure returned an action")
	}
	if !d.handle(hwnd, independentID) || d.selected != checkOwnership {
		t.Fatal("must only request review")
	}
	for _, reason := range []error{desktopWindow, desktopExiting, desktopAgent, errDesktopSession, duplicateClients(3), otherSession, checkOwner} {
		n, ok := desktopAdvice(reason)
		if !ok {
			t.Fatal("missing desktop guidance")
		}
		shot("pause-"+n.code, setupSteps{page: desktopRetryStep, notice: n})
		def, _, _ := sendControl.Call(hwnd, 0x400, 0, 0)
		if def&0xffff != cancelID || d.handle(hwnd, recheckID) || d.handle(hwnd, independentID) || d.handle(hwnd, trayID) {
			t.Fatal("paused desktop must not default to retry, enrollment or migration")
		}
		if !d.handle(hwnd, detailsID) || d.selected != details || !d.handle(hwnd, nextID) || d.selected != recheck {
			t.Fatal("missing diagnostic or retry route")
		}
	}
	s.updating = false
	s.installed = true
	shot("maintenance", s)
	if d.handle(hwnd, trayID) || d.handle(hwnd, moreID) {
		t.Fatal("hidden tray settings or disclosure returned an action")
	}
	s.expanded = true
	shot("maintenance-expanded", s)
	if !d.handle(hwnd, trayID) || d.selected != traySettings {
		t.Fatal("login tray")
	}
	s.independent = true
	shot("independent", s)
	if d.handle(hwnd, independentID) || d.handle(hwnd, backID) {
		t.Fatal("independent cannot invoke old operator")
	}
	s.residualBundle = true
	shot("independent-shell", s)
	if !d.handle(hwnd, independentID) || d.selected != checkBundleShell || d.handle(hwnd, backID) || d.steps.canReviewConversion() {
		t.Fatal("residual shell must not reenter migration or ownership transfer")
	}
	s = setupSteps{page: ownershipStep, eligible: takeOwnership, migrated: true, canAdopt: true}
	shot("review", s)
	if d.handle(hwnd, nextID) || d.steps.acknowledged {
		t.Fatal("accepted without consent")
	}
	sendControl.Call(control(hwnd, consentID), 0xf1, 1, 0)
	if d.handle(hwnd, consentID) || !d.steps.acknowledged {
		t.Fatal("explicit consent")
	}
	if !d.handle(hwnd, nextID) || d.selected != takeOwnership {
		t.Fatal("missing action")
	}
	s.canAdopt = false
	s.finding = "未找到匹配的原版安装记录。"
	shot("unavailable", s)
	if !d.handle(hwnd, nextID) || d.selected != "" {
		t.Fatal("failed check cannot allow adoption")
	}
	shot("progress", setupSteps{page: progressStep, completed: "正在更新桌面客户端", finding: "正在备份旧版并检查新版文件。系统 VPN 保持连接。"})
	shot("full-owner", setupSteps{page: updateStep, origin: convertedUpdate, eligible: prepareUpdate})
	if !d.handle(hwnd, detailsID) || d.selected != details {
		t.Fatal("diagnostics inaccessible")
	}
	shot("full-clean", setupSteps{page: updateStep, origin: cleanUpdate, eligible: prepareUpdate})
	if !d.handle(hwnd, nextID) || d.selected != prepareUpdate {
		t.Fatal("no clean upgrade")
	}
	shot("full-denied", setupSteps{page: updateStep, origin: convertedUpdate, eligible: blocked, finding: "UPD05　请在客户端设置中启用无人值守，保持连接后重新检查。"})
	if !d.handle(hwnd, nextID) || d.selected != recheck || d.steps.text().body != "请在客户端设置中启用无人值守，保持连接后重新检查。" {
		t.Fatal("blocked updates can only recheck and should explain the next step")
	}
	for _, p := range []struct {
		name   string
		page   setupStep
		action route
	}{
		{"full-switch", updateSwitchStep, switchUpdate}, {"full-keep", updateKeepStep, keepUpdate}, {"full-recover", updateUndoStep, undoUpdate},
	} {
		shot(p.name, setupSteps{page: p.page, origin: convertedUpdate, eligible: p.action, deadline: time.Now().Add(14 * time.Minute)})
		if d.handle(hwnd, nextID) || d.steps.acknowledged {
			t.Fatal("accepted without checking", p.name)
		}
		sendControl.Call(control(hwnd, consentID), 0xf1, 1, 0)
		if d.handle(hwnd, consentID) || !d.steps.acknowledged || !d.handle(hwnd, nextID) || d.selected != p.action {
			t.Fatal("consent not applied", p.name)
		}
	}
	shot("full-restart", completedInstall(true))
	d.contrast = true
	shot("contrast", setupSteps{page: desktopStep, eligible: configure, migrated: true, updating: true})
}

// Mirror the production common-controls manifest in the Go test process.
// Do not execute the setup image or load its entry point.
func activateDialogTheme(t *testing.T) func() {
	t.Helper()
	source, err := windows.UTF16PtrFromString(*resourcePath)
	if err != nil {
		t.Fatal(err)
	}
	var act struct {
		cb, flags  uint32
		source     *uint16
		arch, lang uint16
		dir        *uint16
		resource   uintptr
		name       *uint16
		module     uintptr
	}
	act.cb = uint32(unsafe.Sizeof(act))
	act.flags = 8
	act.source = source
	act.resource = 1
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	h, _, e := kernel.NewProc("CreateActCtxW").Call(uintptr(unsafe.Pointer(&act)))
	if h == ^uintptr(0) {
		t.Fatal("create manifest context", e)
	}
	var cookie uintptr
	if ok, _, e := kernel.NewProc("ActivateActCtx").Call(h, uintptr(unsafe.Pointer(&cookie))); ok == 0 {
		kernel.NewProc("ReleaseActCtx").Call(h)
		t.Fatal(e)
	}
	return func() {
		if ok, _, _ := kernel.NewProc("DeactivateActCtx").Call(0, cookie); ok == 0 {
			t.Error("activation context")
		}
		kernel.NewProc("ReleaseActCtx").Call(h)
	}
}
