//go:build windows && integration && observer_setup_ui

package main

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Use a hidden, modeless dialog made from the production template. The only
// copy destination in these tests is an in-memory function.
func makeLocalDialog(t *testing.T, b []uint16, proc uintptr) uintptr {
	t.Helper()
	return makeDialogIn(t, b, proc, 0)
}

func makeDialogIn(t *testing.T, b []uint16, proc, parent uintptr) uintptr {
	t.Helper()
	instance, _, _ := getModule.Call(0)
	h, _, e := user32.NewProc("CreateDialogIndirectParamW").Call(instance, uintptr(unsafe.Pointer(&b[0])), parent, proc, 0)
	runtime.KeepAlive(b)
	if h == 0 {
		t.Fatalf("create synthetic dialog: %v", e)
	}
	t.Cleanup(func() {
		if ok, _, _ := freeWindow.Call(h); ok == 0 {
			t.Error("window cleanup")
		}
	})
	return h
}

func TestDeviceDirectoryNative(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	devices := make([]deviceLine, 36)
	for i := range devices {
		devices[i] = deviceLine{id: fmt.Sprintf("node-%d", i), name: fmt.Sprintf("studio-%02d", i+1), state: "在线", addresses: fmt.Sprintf("100.64.0.%d    fd7a:115c:a1e0::%x", i+1, i+1)}
	}
	devices[0].state = "本机"
	for i, v := range []string{"aurora", "book-air", "lab-server", "office-nas", "pixel", "desktop", "studio", "linux-dev"} {
		devices[i].name = v
	}
	devices[3].state = "离线"
	devices[5].state = "密钥过期"
	devices[1].activePath, devices[2].activePath = "direct_ipv4", "peer_relay"
	devices[4].activePath, devices[6].activePath = "derp", "unknown"
	devices[34].name, devices[35].name = "shared", "shared"
	devices[34].state = "离线"
	copied := ""
	d := &deviceDirectory{ctx: t.Context(), devices: devices, copying: func(_ uintptr, ip string) bool { copied = ip; return true }}
	if !activeDirectory.CompareAndSwap(nil, d) {
		t.Fatal("busy")
	}
	t.Cleanup(func() { activeDirectory.Store(nil) })
	parent := makeLocalDialog(t, newTemplate("Synthetic directory host"), 0)
	h := makeDialogIn(t, directoryTemplate(), directoryProc, parent)
	if ancestor, _, _ := user32.NewProc("GetAncestor").Call(h, 2); ancestor != parent || !d.initialized {
		t.Fatal("directory must be a real child of the main window")
	}
	layout := func(w, height int) {
		t.Helper()
		widthPx, heightPx := d.skin.px(w), d.skin.px(height)
		if ok, _, _ := positionWindow.Call(h, 0, 0, 0, uintptr(widthPx), uintptr(heightPx), 0x50); ok == 0 || !d.layout(widthPx, heightPx) {
			t.Fatal("invalid inline layout", w, height)
		}
	}
	layout(740, 568)
	list := child(h, devicesRows)
	for _, size := range [][2]int{{740, 568}, {290, 184}, {340, 310}, {584, 332}, {585, 360}, {639, 260}, {640, 310}, {851, 470}, {740, 568}} {
		layout(size[0], size[1])
		var edge bounds
		if ok, _, _ := user32.NewProc("GetWindowRect").Call(child(h, devicesFilter+5), uintptr(unsafe.Pointer(&edge))); ok == 0 {
			t.Fatal("missing activity filter")
		}
		var corner = point{X: edge.r, Y: edge.b}
		if ok, _, _ := user32.NewProc("ScreenToClient").Call(h, uintptr(unsafe.Pointer(&corner))); ok == 0 || corner.X > d.skin.px(size[0])+1 || corner.Y > d.skin.px(size[1]) {
			t.Fatal("filter outside client rectangle", size)
		}
		var area bounds
		row, _, _ := nativeSend.Call(list, 0x1a1, 0, 0) // LB_GETITEMHEIGHT
		if ok, _, _ := clientBounds.Call(list, uintptr(unsafe.Pointer(&area))); ok == 0 || int32(row) < d.skin.px(52) || area.b < int32(row) || area.b%int32(row) != 0 {
			t.Fatalf("partial row at %v, list %v, row %d, dpi %d", size, area, int32(row), d.skin.dpi)
		}
		page := int(area.b) / int(row)
		var scroll struct {
			size, mask uint32
			min, max   int32
			page       uint32
			pos, track int32
		}
		scroll.size, scroll.mask = uint32(unsafe.Sizeof(scroll)), 7
		if ok, _, _ := user32.NewProc("GetScrollInfo").Call(list, 1, uintptr(unsafe.Pointer(&scroll))); ok == 0 ||
			int(scroll.page) != page || int(scroll.max)+1 != len(devices) || scroll.min != 0 {
			t.Fatalf("wrong initial scroll range at %v, page=%d range=%d..%d, want page=%d count=%d", size, scroll.page, scroll.min, scroll.max, page, len(devices))
		}
		nativeSend.Call(list, 0x115, 7, 0) // WM_VSCROLL, SB_BOTTOM
		if top, _, _ := nativeSend.Call(list, 0x18e, 0, 0); int(top)+page != len(devices) {
			t.Fatalf("cannot reach last peer at %v", size)
		}
		nativeSend.Call(list, 0x115, 6, 0) // WM_VSCROLL, SB_TOP
	}
	check := func(want, selected int) {
		t.Helper()
		n, _, _ := nativeSend.Call(list, 0x18b, 0, 0) // LB_GETCOUNT
		if int(n) != want || d.pick() != selected {
			t.Fatalf("count %d selection %d, want %d and %d", n, d.pick(), want, selected)
		}
	}
	click := func(id uintptr) { nativeSend.Call(h, wmCommand, id, child(h, id)) }
	fill := func(v string) {
		if !setCaption(h, devicesQuery, v) {
			t.Fatal("filter input")
		}
	}
	check(36, 0)
	nativePreview(t, h, "devices")
	click(devicesFilter + 5)
	check(4, 1)
	fill("DERP")
	check(1, 4)
	fill("路径未确认")
	check(1, 6)
	fill("")
	click(devicesFilter)
	fill("ShArEd")
	check(2, 34)
	nativeSend.Call(list, listSelect, 1, 0)
	nativeSend.Call(h, wmCommand, devicesRows|1<<16, list)
	check(2, 35)
	if copied != "" {
		t.Fatal("copied on select")
	}
	click(devicesIPv4)
	if copied != "100.64.0.36" || !strings.Contains(enrollmentText(h, devicesInfo), "已复制 IPv4") {
		t.Fatal("copy wrong duplicate")
	}
	click(devicesIPv6)
	if copied != "fd7a:115c:a1e0::24" {
		t.Fatal("wrong address family")
	}
	click(devicesFilter + 3)
	check(1, 34)
	if strings.Contains(enrollmentText(h, devicesInfo), "已复制") {
		t.Fatal("stale success")
	}
	fill("absent")
	check(0, -1)
	nativePreview(t, h, "devices-empty")
	copied = ""
	click(devicesIPv4)
	if copied != "" {
		t.Fatal("copied hidden row")
	}
	fill("")
	check(2, 3)
	click(devicesFilter + 4)
	check(1, 5)
	fill("FD7A:")
	check(1, 5)
	click(devicesFilter + 1)
	check(1, 0)
	d.copying = func(uintptr, string) bool { return false }
	click(devicesIPv4)
	if !strings.Contains(enrollmentText(h, devicesInfo), "复制失败") {
		t.Fatal("failure not shown")
	}
	click(devicesFilter)
	fill("100.64.0.36")
	check(1, 35)
	nativePreview(t, h, "devices-search")
	fill("")
	check(36, 35)
	click(devicesFilter + 2)
	check(32, 35)
	// A status change can reorder the list without touching the user's
	// search, scroll position or selection. A removed peer must not leave a
	// same-name peer implicitly selected for copying.
	click(devicesFilter)
	nativeSend.Call(list, listTop, 11, 0)
	before, anchor := d.anchors()
	refresh := func(rows []deviceLine) {
		t.Helper()
		selected, top := d.anchors()
		d.devices = rows
		if !d.populate(selected, top, false) {
			t.Fatal("refresh")
		}
	}
	change := slices.Clone(devices)
	change[34], change[35] = change[35], change[34]
	change[11], change[12] = change[12], change[11]
	refresh(change)
	check(36, 34)
	if name, top := d.anchors(); name != before || top != anchor || top != "node-11" {
		t.Fatal("selection/scroll lost")
	}
	d.copying = func(h uintptr, ip string) bool {
		if h != parent {
			t.Fatal("wrong root")
		}
		copied = ip
		return true
	}
	p := &devicePanel{ctx: t.Context(), parent: parent}
	p.hwnd.Store(h)
	d.panel = p
	copied = ""
	p.view.Store(&directoryFrame{rows: devices, until: time.Now().Add(time.Minute)})
	click(devicesIPv4)
	if copied != "" {
		t.Fatal("copied from stale frame")
	}
	p.view.Store(&directoryFrame{rows: change, until: time.Now().Add(-time.Second)})
	click(devicesIPv4)
	if copied != "" {
		t.Fatal("copied from expired frame")
	}
	p.view.Store(&directoryFrame{rows: change, until: time.Now().Add(time.Minute)})
	click(devicesIPv4)
	if copied != "100.64.0.36" {
		t.Fatal("copied different same-name device")
	}
	copied = ""
	refresh(slices.Delete(slices.Clone(change), 34, 35))
	check(35, -1)
	refresh(devices)
	check(36, -1)
	click(devicesIPv4)
	if copied != "" {
		t.Fatal("implicit selection after disappearance")
	}
	d.panel = nil
	fill("100.64.0.36")
	check(1, 35)
	ctx, cancel := context.WithCancel(t.Context())
	d.ctx = ctx
	cancel()
	d.copying = func(uintptr, string) bool { t.Fatal("copy after cancellation"); return false }
	click(devicesIPv4)
}

func TestNativeSurfaceEnrollment(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	d := &enrollmentDialog{ctx: t.Context()}
	if !activeEnrollment.CompareAndSwap(nil, d) {
		t.Fatal("busy")
	}
	t.Cleanup(func() { activeEnrollment.Store(nil) })
	h := makeLocalDialog(t, enrollmentTemplate(false, false), enrollProcedure)
	size := func() int32 {
		var r bounds
		clientBounds.Call(h, uintptr(unsafe.Pointer(&r)))
		return r.b
	}
	compact := size()
	if compact <= 0 {
		t.Fatal("no layout")
	}
	nativePreview(t, h, "enroll")
	if !setCaption(h, enrollAddress, "https://observer.example.org") || size() <= compact || d.submit(h) {
		t.Fatal("HTTPS entry")
	}
	nativePreview(t, h, "enroll-error")
	if !setCaption(h, enrollPin, "100.64.0.4") || !d.submit(h) || d.invalid {
		t.Fatal("valid correction")
	}
	nativePreview(t, h, "enroll-https")
	if !setCaption(h, enrollAddress, "100.64.0.2") || size() != compact || !d.submit(h) {
		t.Fatal("residual space")
	}
}

// Only capture the client area of our own synthetic dialogs. Never read a
// desktop DC, other windows, network data or the user's actual clipboard.
func nativePreview(t *testing.T, h uintptr, name string) {
	t.Helper()
	if os.Getenv("OBSERVER_DESKTOP_PREVIEW") != "1" {
		return
	}
	var rect bounds
	clientBounds.Call(h, uintptr(unsafe.Pointer(&rect)))
	w, ht := int(rect.r), int(rect.b)
	if h == 0 || w <= 0 || ht <= 0 || w > 6000 || ht > 6000 {
		t.Fatal("preview dimensions")
	}
	dc, _, _ := user32.NewProc("GetDC").Call(h)
	if dc == 0 {
		t.Fatal("get local DC")
	}
	defer user32.NewProc("ReleaseDC").Call(h, dc)
	memory, _, _ := gdi.NewProc("CreateCompatibleDC").Call(dc)
	if memory == 0 {
		t.Fatal("create memory DC")
	}
	defer gdi.NewProc("DeleteDC").Call(memory)
	bitmap, _, _ := gdi.NewProc("CreateCompatibleBitmap").Call(dc, uintptr(w), uintptr(ht))
	if bitmap == 0 {
		t.Fatal("create bitmap")
	}
	defer deleteGDI.Call(bitmap)
	prev, _, _ := selectGDI.Call(memory, bitmap)
	// Standard EDIT skips WM_PRINT while an ancestor is hidden. Render
	// the test window off-screen, without activation or a desktop capture.
	const offscreen = ^uintptr(29999)
	root, _, _ := user32.NewProc("GetAncestor").Call(h, 2) // GA_ROOT
	if root == 0 {
		t.Fatal("missing preview root")
	}
	var moved uintptr
	if root == h {
		moved, _, _ = positionWindow.Call(h, 0, offscreen, offscreen, 0, 0, 0x55)
	} else {
		// The inline card uses client-relative coordinates. Only move the
		// synthetic top-level host and keep every child inside its bounds.
		moved, _, _ = positionWindow.Call(root, 0, offscreen, offscreen, uintptr(w+140), uintptr(ht+160), 0x54)
	}
	if moved == 0 {
		t.Fatal("position preview")
	}
	rendered, _, _ := user32.NewProc("PrintWindow").Call(h, memory, 1)
	enrollShow.Call(root, 0)
	if rendered == 0 {
		t.Fatal("render synthetic window")
	}
	selectGDI.Call(memory, prev)

	header := [11]uint32{40, uint32(w), uint32(-ht), 32<<16 | 1}
	frame := image.NewRGBA(image.Rect(0, 0, w, ht))
	n, _, _ := gdi.NewProc("GetDIBits").Call(dc, bitmap, 0, uintptr(ht), uintptr(unsafe.Pointer(&frame.Pix[0])), uintptr(unsafe.Pointer(&header[0])), 0)
	if int(n) != ht {
		t.Fatal("copy bitmap")
	}
	for i := 0; i < len(frame.Pix); i += 4 {
		frame.Pix[i], frame.Pix[i+2], frame.Pix[i+3] = frame.Pix[i+2], frame.Pix[i], 255
	}
	if frame.Pix[0] == 0 && frame.Pix[1] == 0 && frame.Pix[2] == 0 && frame.Pix[len(frame.Pix)-2] == 0 {
		t.Fatal("empty dialog capture")
	}
	dir := filepath.Join("..", "build", "desktop-preview")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	encodeErr := png.Encode(f, frame)
	if err := f.Close(); err != nil || encodeErr != nil {
		t.Fatal("save preview")
	}
}

func TestNativeSurfaceReview(t *testing.T) {
	for _, tc := range []struct{ name, body, request, node string }{
		{"confirm", prompt("disconnect", ""), "", ""},
		{"measure", prompt("monitor-probe", strings.Repeat("W", 63)), "", ""},
		{"compare", "", "fc-" + strings.Repeat("a", 32), "lab-client"},
		{"compare-long", "", "fc-" + strings.Repeat("b", 32), strings.Repeat("W", 128)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			t.Cleanup(runtime.UnlockOSThread)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := &localReview{ctx: ctx, request: tc.request, node: tc.node, message: tc.body}
			if !activeReview.CompareAndSwap(nil, d) {
				t.Fatal("busy")
			}
			t.Cleanup(func() { activeReview.Store(nil) })
			h := makeLocalDialog(t, d.template(), reviewProcedure)
			if len(d.lines) == 0 || d.skin.hwnd != h || child(h, 2) == 0 {
				t.Fatal("review controls unavailable")
			}
			var text strings.Builder
			for _, line := range d.lines {
				text.WriteString(line.text)
			}
			if tc.node != "" && (!strings.Contains(text.String(), tc.node) || !strings.Contains(text.String(), tc.request)) ||
				tc.body != "" && text.String() != strings.ReplaceAll(tc.body, "\n", "") {
				t.Fatal("incomplete review")
			}
			if ok := child(h, reviewAccept); (tc.body != "") != (ok != 0) || d.accepts(h, reviewAccept, ok, h) != (tc.body != "") ||
				d.accepts(h, reviewAccept, ok, 0) || d.accepts(h, 1, ok, h) || d.accepts(h, reviewAccept, 0, h) || d.accepts(h, reviewAccept, child(h, 2), h) {
				t.Fatal("default or untrusted action")
			}
			nativePreview(t, h, tc.name)
			cancel()
			if d.accepts(h, reviewAccept, child(h, reviewAccept), h) {
				t.Fatal("accepted an expired request")
			}
		})
	}
}

func TestNativeSurfaceIconSizes(t *testing.T) {
	for _, size := range []int{16, 20, 24, 32, 40, 48, 64, 128, 256} {
		icon := nativeIcon(size)
		if icon == 0 {
			t.Fatalf("icon creation failed at %d", size)
		}
		if freed, _, _ := freeIcon.Call(icon); freed == 0 {
			t.Fatal("icon release")
		}
	}
}

func TestReceiverChoiceNative(t *testing.T) {
	options := receiverFixtures()
	for _, mode := range []string{"one", "multiple", "none"} {
		t.Run(mode, func(t *testing.T) {
			runtime.LockOSThread()
			t.Cleanup(runtime.UnlockOSThread)
			var result windowsfull.ReceiverResult
			if mode != "none" {
				result.Verified = append(result.Verified, options[0].Pin)
			}
			if mode == "multiple" {
				result.Verified = append(result.Verified, options[1].Pin)
			}
			q, _, err := receiverRequest(options, result)
			if err != nil {
				t.Fatal(err)
			}
			d := &choiceDialog{ctx: t.Context(), selected: -1, request: q}
			if !activeChoice.CompareAndSwap(nil, d) {
				t.Fatal("busy")
			}
			t.Cleanup(func() { activeChoice.Store(nil) })
			h := makeLocalDialog(t, d.template(), choiceProcedure)
			ok, manual := child(h, choiceOK), child(h, choiceManual)
			if d.skin.hwnd != h || len(d.visible) != 3 || manual == 0 || ok == 0 ||
				d.accept(h, choiceOK, manual, h) || d.accept(h, choiceOK, ok, 0) || d.selected != -1 {
				t.Fatal("unexpected action")
			}
			want := -1
			if mode == "one" {
				want = 0
			}
			if d.pick() != want {
				t.Fatal("wrong initial selection")
			}
			var listRect bounds
			clientBounds.Call(child(h, devicesRows), uintptr(unsafe.Pointer(&listRect)))
			row := d.skin.px(rowHeight)
			if listRect.b != 3*row && listRect.b != 2*row {
				t.Fatal("clipped owner-drawn receiver list")
			}
			work := d.skin.workArea()
			if int((work.b-work.y)*96)/d.skin.dpi >= 290+3*rowHeight && listRect.b < 3*row {
				t.Fatal("unnecessary scrolling or lost final row")
			}
			nativePreview(t, h, "receiver-"+mode)
			if !setCaption(h, devicesQuery, "storage") || len(d.visible) != 1 || d.pick() != -1 || d.accept(h, choiceOK, ok, h) {
				t.Fatal("filter retained or inferred a choice")
			}
			rows := child(h, devicesRows)
			nativeSend.Call(rows, listSelect, 0, 0)
			nativeSend.Call(h, wmCommand, devicesRows|1<<16, rows)
			if !d.accept(h, choiceOK, ok, h) || d.selected != 2 {
				t.Fatal("filtered index was used as the original index")
			}
		})
	}
}

func TestSearchableChoiceNative(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := &choiceDialog{ctx: ctx, selected: -1, request: choiceRequest{title: "选择测量对端", intro: "选择一个在线设备，下一步可以核对测量范围。", accept: "下一步"}}
	for i := range 36 {
		d.request.items = append(d.request.items, choiceItem{fmt.Sprintf("studio-%02d", i+1), "在线"})
	}
	if !activeChoice.CompareAndSwap(nil, d) {
		t.Fatal("busy")
	}
	t.Cleanup(func() { activeChoice.Store(nil) })
	h := makeLocalDialog(t, d.template(), choiceProcedure)
	ok := child(h, choiceOK)
	if h == 0 || d.skin.hwnd != h || len(d.visible) != 36 || d.pick() != -1 || d.accept(h, choiceOK, ok, h) {
		t.Fatal("implicit selection")
	}
	if !setCaption(h, devicesQuery, "DIO-3") || len(d.visible) != 7 || d.pick() != -1 {
		t.Fatal("search")
	}
	list := child(h, devicesRows)
	nativeSend.Call(list, listSelect, 3, 0)
	nativeSend.Call(h, wmCommand, devicesRows|1<<16, list)
	if d.pick() != 32 || d.accept(h, choiceOK, ok, 0) || d.accept(h, choiceOK, 0, h) || d.accept(h, choiceOK, list, h) {
		t.Fatal("bad row or origin")
	}
	nativePreview(t, h, "measurement-choice")
	if !d.accept(h, choiceOK, ok, h) || d.selected != 32 {
		t.Fatal("must return original index")
	}
	if !setCaption(h, devicesQuery, "empty") || len(d.visible) != 0 || d.accept(h, choiceOK, ok, h) {
		t.Fatal("stale selection")
	}
	if !setCaption(h, devicesQuery, "") || d.pick() != -1 {
		t.Fatal("implicit selection after reset")
	}
	nativeSend.Call(list, listSelect, 0, 0)
	cancel()
	if d.accept(h, choiceOK, ok, h) {
		t.Fatal("expired")
	}
}

// Resolve the same Win32 exports used by copyDeviceIP without ever opening
// the user's clipboard. The interaction test injects its own memory sink.
func TestNativeSurfaceCopyBindings(t *testing.T) {
	for dll, methods := range map[string][]string{
		"kernel32.dll": {"GlobalAlloc", "GlobalLock", "GlobalUnlock", "GlobalFree", "RtlMoveMemory"},
		"user32.dll":   {"RegisterClipboardFormatW", "OpenClipboard", "CloseClipboard", "EmptyClipboard", "SetClipboardData"},
	} {
		lib := windows.NewLazySystemDLL(dll)
		for _, name := range methods {
			if err := lib.NewProc(name).Find(); err != nil {
				t.Fatalf("%s unavailable: %v", name, err)
			}
		}
	}
}
