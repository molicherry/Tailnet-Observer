package main

import (
	"context"
	"runtime"
	"slices"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The web page only describes a rectangle in its own viewport. It never
// receives a native handle, the query, a device list or a clipboard value.
type directoryRect struct {
	left, top, width, height int
	viewWidth, viewHeight    int
}

func (r directoryRect) pixels(w, h int32) (bounds, bool) {
	if r.viewWidth < 340 || r.viewWidth > 32768 || r.viewHeight < 260 || r.viewHeight > 32768 ||
		r.left < 0 || r.top < 48 || r.width < 290 || r.height < 184 ||
		r.left > r.viewWidth-r.width || r.top > r.viewHeight-r.height ||
		w < 340 || h < 260 || w > 65536 || h > 65536 {
		return bounds{}, false
	}
	if r.viewWidth > 700 && r.left < 66 {
		return bounds{}, false
	}
	scale := func(x, total int, extent int32) int32 {
		return int32((int64(x)*int64(extent) + int64(total)/2) / int64(total))
	}
	p := bounds{scale(r.left, r.viewWidth, w), scale(r.top, r.viewHeight, h),
		scale(r.left+r.width, r.viewWidth, w), scale(r.top+r.height, r.viewHeight, h)}
	return p, p.x >= 0 && p.y >= 40 && p.r <= w && p.b <= h && p.r-p.x >= 290 && p.b-p.y >= 184
}

type directoryFrame struct {
	rect  directoryRect
	rows  []deviceLine
	until time.Time
}

type devicePanel struct {
	ctx    context.Context
	cancel context.CancelFunc
	parent uintptr
	hwnd   atomic.Uintptr
	view   atomic.Pointer[directoryFrame]
	done   chan struct{}
	ready  chan bool
	// Written once. Only native identities are compared, never display labels.
	owner controlState
}

func (p *devicePanel) sameUser(s controlState) bool {
	a := p.owner
	return a.service == s.service && a.user == s.user && a.profile == s.profile && a.node == s.node && a.owner == s.owner
}

func currentDirectory(o *observation, now time.Time) bool {
	if o == nil || o.revision == "" || o.at.After(now) || now.Sub(o.at) >= observationLifetime {
		return false
	}
	s := o.state
	return s.profile != "" && s.node != "" && s.state == "Running" && s.prefs.want && !s.prefs.loggedOut &&
		len(s.devices) > 0 && s.devices[0].id == string(s.node)
}

const directoryUpdate = 0x8052

func (p *devicePanel) replace(v *directoryFrame) {
	p.view.Store(v)
	if v != nil && p.ctx.Err() != nil {
		// The UI thread can retire (e.g. on minimize) while Inspect is
		// publishing a new snapshot. Never let that revive retired rows.
		p.view.Store(nil)
		return
	}
	if h := p.hwnd.Load(); h != 0 {
		// The native timer also checks the latest frame. Never block the
		// inspection path waiting for the Windows message pump.
		post.Call(h, directoryUpdate, 0, 0)
	}
}

func (p *devicePanel) finish() {
	p.cancel()
	p.view.Store(nil)
	close(p.done)
}

func (d *Desktop) hideDirectory() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dismissPanel()
}

// Wails stops pumping the parent thread before DestroyWindow and runs
// OnShutdown afterwards. A cross-thread child still needs that pump while
// Windows detaches it. Defer only a real exit (not hide-to-tray), return
// immediately and request quit once more after the native window is gone.
func (d *Desktop) deferDirectoryClose(ctx context.Context, quit func(context.Context)) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	closing := d.closing
	d.closing = true
	p := d.panel
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
	}
	if !closing {
		d.dismissPanel()
		go func() {
			select {
			case <-ctx.Done():
			case <-p.done:
				if ctx.Err() == nil {
					quit(ctx)
				}
			}
		}()
	}
	return true
}

// d.mu must be held. Keep the completion channel until the child HWND is
// gone, including when the user immediately navigates back.
func (d *Desktop) dismissPanel() {
	if p := d.panel; p != nil {
		p.cancel()
		p.replace(nil)
	}
}

// Called only by Inspect before it releases the exclusive observation.
func (d *Desktop) refreshDirectory() {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.panel
	if p == nil || p.ctx.Err() != nil {
		return
	}
	frame := p.view.Load()
	if !currentDirectory(d.last, time.Now()) || !p.sameUser(d.last.state) || frame == nil {
		d.dismissPanel()
		return
	}
	p.replace(&directoryFrame{frame.rect, d.last.state.devices, d.last.at.Add(observationLifetime)})
}

func directoryParent(ctx context.Context) uintptr {
	h, err := activeWindow(ctx)
	if err != nil {
		return 0
	}
	var class [80]uint16
	n, _, _ := user32.NewProc("GetClassNameW").Call(uintptr(h), uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
	if n == 0 || windows.UTF16ToString(class[:]) != "wailsWindow" {
		return 0
	}
	return uintptr(h)
}

// Directory positions the one native child in the current desktop window.
// An empty revision only detaches it. Geometry does not consume a control
// revision, acquire a new network snapshot or perform any control action.
func (d *Desktop) Directory(revision string, left, top, width, height, viewWidth, viewHeight int) string {
	r := directoryRect{left, top, width, height, viewWidth, viewHeight}
	return d.positionDirectory(revision, r, directoryParent)
}

func (d *Desktop) positionDirectory(revision string, r directoryRect, parent func(context.Context) uintptr) string {
	if revision == "" {
		d.hideDirectory()
		return "hidden"
	}
	if _, ok := r.pixels(int32(r.viewWidth), int32(r.viewHeight)); !ok {
		d.hideDirectory()
		return "bounds"
	}
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return "hidden"
	}
	if d.busy {
		d.mu.Unlock()
		return "busy"
	}
	if d.ctx == nil || d.ctx.Err() != nil || !currentDirectory(d.last, time.Now()) || revision != d.last.revision {
		d.dismissPanel()
		d.mu.Unlock()
		return "unavailable"
	}
	s := d.last.state
	p := d.panel
	frame := &directoryFrame{r, s.devices, d.last.at.Add(observationLifetime)}
	if p != nil && p.ctx.Err() == nil && p.sameUser(s) {
		p.replace(frame)
		d.mu.Unlock()
		if p.hwnd.Load() == 0 {
			return "busy"
		}
		return "ready"
	}
	d.dismissPanel()
	if p != nil {
		// Keep the real HWND owner reachable until its release. Publishing
		// a replacement early could let a concurrent quit wait on a child
		// that never started, while the previous one was still attached.
		select {
		case <-p.done:
		default:
			d.mu.Unlock()
			return "busy"
		}
	}
	ctx, cancel := context.WithCancel(d.ctx)
	p = &devicePanel{ctx: ctx, cancel: cancel, done: make(chan struct{}), ready: make(chan bool, 1),
		owner: controlState{service: s.service, user: s.user, profile: s.profile, node: s.node, owner: s.owner}}
	d.panel = p
	p.view.Store(frame)
	d.mu.Unlock()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	p.parent = parent(ctx)
	if p.parent == 0 || ctx.Err() != nil {
		p.finish()
		return "inactive"
	}
	go p.run()
	select {
	case <-ctx.Done():
	case <-timer.C:
		p.cancel()
	case ok := <-p.ready:
		if ok && ctx.Err() == nil {
			return "ready"
		}
	}
	return "unavailable"
}

var (
	createDirectory  = user32.NewProc("CreateDialogIndirectParamW")
	isDialogMessage  = user32.NewProc("IsDialogMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	windowVisible    = user32.NewProc("IsWindowVisible")
	windowMinimized  = user32.NewProc("IsIconic")
)

func (p *devicePanel) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer p.finish()
	frame := p.view.Load()
	if p.ctx.Err() != nil || frame == nil {
		return
	}
	d := &deviceDirectory{ctx: p.ctx, panel: p, devices: frame.rows, copying: copyDeviceIP}
	if !activeDirectory.CompareAndSwap(nil, d) {
		return
	}
	defer activeDirectory.Store(nil)
	b := directoryTemplate()
	instance, _, _ := getModule.Call(0)
	h, _, _ := createDirectory.Call(instance, uintptr(unsafe.Pointer(&b[0])), p.parent, directoryProc, 0)
	runtime.KeepAlive(b)
	if h == 0 {
		return
	}
	p.hwnd.Store(h)
	defer p.hwnd.Store(0)
	defer func() {
		if d.skin.hwnd != 0 {
			freeWindow.Call(h)
		}
	}()
	if !d.initialized || !d.placeFrame() {
		return
	}
	p.ready <- true
	var msg windowMessage
	for d.skin.hwnd != 0 && p.ctx.Err() == nil {
		got, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(got) <= 0 || d.skin.hwnd == 0 {
			return
		}
		if handled, _, _ := isDialogMessage.Call(h, uintptr(unsafe.Pointer(&msg))); handled == 0 {
			translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			dispatch.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
}

// No GDI work for a new revision with identical contents. For changed rows,
// remember both the selection and the scroll anchor by the native ID.
func (d *deviceDirectory) placeFrame() bool {
	p := d.panel
	frame := p.view.Load()
	if p.ctx.Err() != nil || frame == nil || !time.Now().Before(frame.until) {
		return false
	}
	visible, _, _ := windowVisible.Call(p.parent)
	iconic, _, _ := windowMinimized.Call(p.parent)
	var client bounds
	ok, _, _ := clientBounds.Call(p.parent, uintptr(unsafe.Pointer(&client)))
	if visible == 0 || iconic != 0 || ok == 0 {
		return false
	}
	pos, valid := frame.rect.pixels(client.r, client.b)
	if !valid {
		return false
	}
	if d.position != pos {
		if !d.layout(pos.r-pos.x, pos.b-pos.y) {
			return false
		}
		moved, _, _ := positionWindow.Call(d.skin.hwnd, 0, uintptr(pos.x), uintptr(pos.y), uintptr(pos.r-pos.x), uintptr(pos.b-pos.y), 0x50)
		if moved == 0 {
			return false
		}
		d.position = pos
	}
	if d.applied == frame {
		return true
	}
	if !slices.Equal(d.devices, frame.rows) {
		selected, anchor := d.anchors()
		d.devices = frame.rows
		if !d.populate(selected, anchor, false) {
			return false
		}
	}
	d.applied = frame
	return true
}
