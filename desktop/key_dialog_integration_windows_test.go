//go:build windows && integration && observer_setup_ui

package main

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func TestKeyNativePassword(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	d := &keyDialog{ctx: t.Context()}
	if !activeKeyDialog.CompareAndSwap(nil, d) {
		t.Fatal("dialog busy")
	}
	defer activeKeyDialog.Store(nil)
	module, _, _ := getModule.Call(0)
	b := keyTemplate()
	win, _, e := user32.NewProc("CreateDialogIndirectParamW").Call(module, uintptr(unsafe.Pointer(&b[0])), 0, keyProcedure, 0)
	runtime.KeepAlive(b)
	if win == 0 {
		t.Fatal(e)
	}
	defer func() {
		if ok, _, _ := user32.NewProc("DestroyWindow").Call(win); ok == 0 {
			t.Error("dialog cleanup")
		}
	}()
	edit := child(win, joinEdit)
	mask, _, _ := nativeSend.Call(edit, 0xd2, 0, 0) // EM_GETPASSWORDCHAR
	if edit == 0 || mask == 0 {
		t.Fatal("unmasked edit control")
	}
	if !setCaption(win, joinEdit, string(sampleJoinInput())) || !bytes.Equal(readJoinKey(win), sampleJoinInput()) {
		t.Fatal("input unavailable")
	}
	if !setCaption(win, joinEdit, string(sampleJoinInput())+strings.Repeat("x", 280)) || readJoinKey(win) != nil {
		t.Fatal("accepted truncated input")
	}
	if !setCaption(win, joinEdit, "") || readJoinKey(win) != nil {
		t.Fatal("input not cleared")
	}
}
