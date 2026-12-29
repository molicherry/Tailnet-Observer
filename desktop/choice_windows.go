package main

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A popup menu owned by the WebView's thread cannot distinguish a failed
// TrackPopupMenu from dismissing it. Keep a modal dialog and its immutable
// options together on one UI thread. Only an explicit button can commit a row.
type choiceItem struct{ title, note string }
type choiceRequest struct {
	title, intro, accept string
	items                []choiceItem
	receiver, suggest    bool
}
type choiceDialog struct {
	ctx      context.Context
	request  choiceRequest
	skin     dialogSkin
	visible  []int
	selected int
}

const (
	choiceOK = 701 + iota
	choiceInfo
	choiceEmpty
	choiceManual
)

const manualReceiver = -2

var (
	choiceProcedure = windows.NewCallback(choiceProc)
	activeChoice    atomic.Pointer[choiceDialog]
)

func (d *choiceDialog) template() dialogTemplate {
	b := newTemplate("Tailnet Observer · " + d.request.title)
	b.heading(d.request.title, d.request.intro)
	b.item(nativeEdit, devicesQuery, textEntry, "")
	// LBS_NOINTEGRALHEIGHT prevents Windows rounding the list down using
	// its default item height before the owner-drawn row height is set.
	b.item(nativeList, devicesRows, nativeVisible|nativeTab|0x00200000|0x151, "")
	b.item(nativeLabel, choiceEmpty, drawLabel&^nativeVisible, "没有匹配项，请更改搜索内容")
	if d.request.receiver {
		b.item(nativeButton, choiceManual, drawButton, "手动填写")
	} else {
		b.item(nativeLabel, choiceInfo, drawLabel, "")
	}
	b.item(nativeButton, 2, drawButton, "取消")
	b.item(nativeButton, choiceOK, drawButton|0x08000000, d.request.accept)
	return b
}

func (d *choiceDialog) layout() bool {
	s := &d.skin
	work := s.workArea()
	width := min(604, int((work.r-work.x)*96)/s.dpi-28)
	rows := min(6, max(2, (int((work.b-work.y)*96)/s.dpi-290)/rowHeight))
	if d.request.receiver {
		rows = min(rows, max(2, len(d.request.items)))
	}
	bottom := 140 + rows*rowHeight
	if width < 420 || !s.size(width, bottom+74, true) {
		return false
	}
	s.header(width)
	s.cue(devicesQuery, "输入关键词筛选")
	s.edit(devicesQuery, 24, 83, width-48)
	nativeSend.Call(child(s.hwnd, devicesQuery), 0xc5, 128, 0)
	list := child(s.hwnd, devicesRows)
	positionWindow.Call(list, 0, uintptr(s.px(20)), uintptr(s.px(140)), uintptr(s.px(width-20)-s.px(20)), uintptr(int32(rows)*s.px(rowHeight)), 0x14)
	s.place(choiceEmpty, 24, 140, width-48, rows*rowHeight)
	if d.request.receiver {
		s.place(choiceManual, 24, bottom+12, 118, 42)
	} else {
		s.place(choiceInfo, 24, bottom+12, width-282, 42)
	}
	s.place(2, width-240, bottom+12, 92, 42)
	s.place(choiceOK, width-142, bottom+12, 118, 42)
	s.font(devicesRows, s.regular)
	result, _, _ := nativeSend.Call(list, 0x1a0, 0, uintptr(s.px(rowHeight)))
	return int32(result) != -1
}

func (d *choiceDialog) pick() int {
	row, _, _ := nativeSend.Call(child(d.skin.hwnd, devicesRows), listCurrent, 0, 0)
	if row >= uintptr(len(d.visible)) {
		return -1
	}
	return d.visible[row]
}

func (d *choiceDialog) selection() {
	h := d.skin.hwnd
	var on uintptr
	text := fmt.Sprintf("共 %d 项  ·  请先选择", len(d.visible))
	if i := d.pick(); i >= 0 {
		on = 1
		text = "已选择  " + d.request.items[i].title
	}
	enableWindow.Call(child(h, choiceOK), on)
	if !d.request.receiver {
		setCaption(h, choiceInfo, text)
		redraw(child(h, choiceInfo))
	}
	redraw(child(h, choiceOK))
}

func (d *choiceDialog) initialSelection() bool {
	if !d.filter() {
		return false
	}
	// Only an independently verified, unique receiver may be suggested.
	// Filtering later always clears the selection, even for a single hit.
	if d.request.receiver && d.request.suggest && len(d.visible) > 0 && d.visible[0] == 0 {
		nativeSend.Call(child(d.skin.hwnd, devicesRows), listSelect, 0, 0)
		d.selection()
	}
	return true
}

func (d *choiceDialog) filter() bool {
	h := d.skin.hwnd
	list := child(h, devicesRows)
	query := strings.ToLower(strings.TrimSpace(enrollmentText(h, devicesQuery)))
	nativeSend.Call(list, 0xb, 0, 0)
	nativeSend.Call(list, 0x184, 0, 0)
	d.visible = d.visible[:0]
	for i, o := range d.request.items {
		text := o.title + "  " + o.note
		if !strings.Contains(strings.ToLower(text), query) {
			continue
		}
		p, err := windows.UTF16PtrFromString(text)
		if err != nil {
			return false
		}
		idx, _, _ := nativeSend.Call(list, 0x180, 0, uintptr(unsafe.Pointer(p)))
		if idx != uintptr(len(d.visible)) {
			return false
		}
		d.visible = append(d.visible, i)
	}
	// Never re-use a prior index after filtering or implicitly pick row 0.
	nativeSend.Call(list, listSelect, ^uintptr(0), 0)
	nativeSend.Call(list, 0xb, 1, 0)
	a, b := uintptr(5), uintptr(0)
	if len(d.visible) == 0 {
		a, b = b, a
	}
	enrollShow.Call(list, a)
	enrollShow.Call(child(h, choiceEmpty), b)
	redraw(list)
	d.selection()
	return true
}

func (d *choiceDialog) draw(v drawItem) bool {
	s := &d.skin
	switch v.id {
	case devicesRows:
		if v.kind != 2 || int(v.index) >= len(d.visible) {
			return true
		}
		item := d.request.items[d.visible[v.index]]
		fill, stroke, ink := s.soft, s.soft, s.ink
		if v.state&1 != 0 {
			fill, stroke, ink = s.wash, s.teal, s.teal
		}
		if v.state&0x10 != 0 {
			stroke = s.teal
		}
		s.box(v.dc, v.rect.inset(s.px(2), s.px(2)), 9, fill, stroke)
		b := v.rect.inset(s.px(16), s.px(5))
		if item.note != "" {
			note := b
			b.b = (b.y + b.b) / 2
			note.y = b.b
			s.line(v.dc, note, s.small, s.muted, item.note, false)
		}
		s.line(v.dc, b, s.bold, ink, item.title, false)
	case choiceInfo, choiceEmpty:
		s.line(v.dc, v.rect, s.small, s.muted, enrollmentText(s.hwnd, uintptr(v.id)), v.id == choiceEmpty)
	case choiceOK:
		s.button(v, d.request.accept, true)
	case choiceManual:
		s.button(v, "手动填写", false)
	default:
		return false
	}
	return true
}

func (d *choiceDialog) accept(h, w, l, fg uintptr) bool {
	if h == 0 || h != fg || h != d.skin.hwnd || w != choiceOK || l == 0 || l != child(h, choiceOK) || d.ctx.Err() != nil {
		return false
	}
	i := d.pick()
	if i < 0 || i >= len(d.request.items) {
		return false
	}
	d.selected = i
	return true
}

func choiceProc(h, msg, w, l uintptr) uintptr {
	d := activeChoice.Load()
	if d == nil {
		return 0
	}
	switch msg {
	case wmInitDialog:
		if d.skin.init(h) && d.layout() && d.initialSelection() {
			return 1
		}
	case wmCommand:
		id, code := w&0xffff, w>>16
		switch {
		case w == 2:
			enrollClose.Call(h, 2)
			return 1
		case w == choiceManual && d.request.receiver && l != 0 && l == child(h, choiceManual) &&
			h == d.skin.hwnd && h == uintptr(windows.GetForegroundWindow()) && d.ctx.Err() == nil:
			enrollClose.Call(h, 3)
			return 1
		case id == devicesQuery && code == 0x300:
			if d.filter() {
				return 1
			}
		case id == devicesQuery && (code == 0x100 || code == 0x200):
			redraw(h)
			return 1
		case id == devicesRows && code == 1:
			d.selection()
			return 1
		case d.accept(h, w, l, uintptr(windows.GetForegroundWindow())):
			enrollClose.Call(h, 1)
			return 1
		default:
			return 0
		}
	case wmClose:
		enrollClose.Call(h, 2)
		return 1
	case wmTimer:
		if d.ctx.Err() == nil {
			return 0
		}
	default:
		return d.skin.handle(msg, w, l, d.draw)
	}
	enrollClose.Call(h, 0)
	return 1
}

func chooseLocal(ctx context.Context, request choiceRequest) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	owner, err := activeWindow(ctx)
	if err != nil || len(request.items) == 0 || len(request.items) > 512 {
		return -1, errControl
	}
	d := &choiceDialog{ctx: ctx, request: request, selected: -1}
	if !activeChoice.CompareAndSwap(nil, d) {
		return -1, errControl
	}
	defer activeChoice.Store(nil)
	instance, _, _ := getModule.Call(0)
	b := d.template()
	code, _, _ := enrollBox.Call(instance, uintptr(unsafe.Pointer(&b[0])), uintptr(owner), choiceProcedure, 0)
	runtime.KeepAlive(b)
	if ctx.Err() != nil {
		return -1, errControl
	}
	if code == 2 {
		return -1, nil
	}
	if code == 3 && request.receiver {
		return manualReceiver, nil
	}
	if code != 1 || d.selected < 0 || d.selected >= len(request.items) {
		return -1, errControl
	}
	return d.selected, nil
}
