//go:build windows && integration && observer_setup_ui

package main

import (
	"context"
	"errors"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Instantiate the real shell dialog but never call Show or select a file.
func TestNativePickerFlagsAndCancel(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, 2|4); err != nil && !errors.Is(err, syscall.Errno(1)) {
		t.Fatal("COM initialization")
	}
	defer windows.CoUninitialize()
	for _, folder := range []bool{false, true} {
		func() {
			d, err := newFilePicker("本机测试", folder)
			if err != nil {
				t.Fatal("shell picker creation")
			}
			self := uintptr(unsafe.Pointer(d))
			defer syscall.SyscallN(d.methods[2], self)
			var f uint32
			const mask = 0x8 | 0x40 | 0x800 | 0x1000 | 0x100000 | 0x2000000
			if hr, _, _ := syscall.SyscallN(d.methods[10], self, uintptr(unsafe.Pointer(&f))); hr != 0 || f&mask != mask || (f&0x20 != 0) != folder {
				t.Fatalf("unexpected shell options %08x", f)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if ok, err := d.show(ctx, 0); ok || err == nil {
				t.Fatal("expired owner showed a dialog")
			}
		}()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	p := &pickerTimer{ctx: ctx, id: 913, thread: windows.GetCurrentThreadId(), close: func() { calls++ }}
	if !activePicker.CompareAndSwap(nil, p) {
		t.Fatal("unexpected active picker")
	}
	defer activePicker.Store(nil)
	pickerTick(0, 0, p.id, 0)
	cancel()
	pickerTick(0, 0, 912, 0)
	other := make(chan struct{})
	go func() {
		pickerTick(0, 0, p.id, 0)
		close(other)
	}()
	select {
	case <-other:
	case <-time.After(2 * time.Second):
		t.Fatal("timer thread")
	}
	if calls != 0 {
		t.Fatal("closed a foreign or live picker")
	}
	pickerTick(0, 0, p.id, 0)
	pickerTick(0, 0, p.id, 0)
	if calls != 1 {
		t.Fatal("missing or repeated cancellation")
	}
}

func TestNativeFolderNameAndProgress(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	d := &shareNameDialog{ctx: t.Context()}
	if !nameWindow.CompareAndSwap(nil, d) {
		t.Fatal("unexpected shared dialog")
	}
	t.Cleanup(func() { nameWindow.Store(nil) })
	h := makeLocalDialog(t, d.template(), nameProc)
	if d.skin.hwnd != h || d.validate() != "" || !setCaption(h, folderName, "../blocked") || d.validate() != "" {
		t.Fatal("unsafe alias")
	}
	if !setCaption(h, folderName, "Team_Docs") || d.validate() != "team_docs" {
		t.Fatal("valid alias")
	}
	nativePreview(t, h, "share-name")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	progress := make(chan struct{})
	p := &transferDialog{ctx: ctx, cancel: cancel, length: 8192, result: make(chan string, 1), run: func(ctx context.Context, update func(int64)) string {
		update(6144)
		close(progress)
		<-ctx.Done()
		return "transfer-cancelled"
	}}
	if !transferWindow.CompareAndSwap(nil, p) {
		t.Fatal("unexpected file dialog")
	}
	t.Cleanup(func() { transferWindow.Store(nil) })
	w := makeLocalDialog(t, p.template("发送文件"), transferProc)
	select {
	case <-progress:
	case <-time.After(2 * time.Second):
		t.Fatal("progress not started")
	}
	nativeSend.Call(w, wmTimer, 0, 0)
	if p.skin.hwnd != w || !p.started || p.current.Load() != 6144 || enrollmentText(w, transferStatus) != "6144 / 8192 字节" {
		t.Fatal("progress not updated")
	}
	nativePreview(t, w, "send-progress")
	nativeSend.Call(w, wmCommand, 2, child(w, 2))
	select {
	case status := <-p.result:
		if status != "transfer-cancelled" {
			t.Fatal("unexpected transfer state")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not reach worker")
	}
}

func TestNativeDriveDetailIsReadOnly(t *testing.T) {
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	item := localShare{name: "team_docs", path: "C:\\Example\\Team Docs"}
	d := &localReview{ctx: t.Context(), detail: &item}
	if !activeReview.CompareAndSwap(nil, d) {
		t.Fatal("unexpected review dialog")
	}
	t.Cleanup(func() { activeReview.Store(nil) })
	h := makeLocalDialog(t, d.template(), reviewProcedure)
	if d.skin.hwnd != h || child(h, reviewAccept) != 0 || enrollmentText(h, 2) != "关闭" || d.accepts(h, reviewAccept, child(h, 2), h) {
		t.Fatal("read-only view permits approval")
	}
	nativePreview(t, h, "share-detail")
}
