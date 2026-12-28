//go:build !android

package relayprobe

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
)

func testControl(t *testing.T, passCred bool) ([2]int, *unix.Ucred) {
	t.Helper()
	s, e := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		for _, fd := range s {
			if e := unix.Close(fd); e != nil {
				t.Error(e)
			}
		}
	})
	if passCred {
		if e := unix.SetsockoptInt(s[1], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); e != nil {
			t.Fatal(e)
		}
	}
	cred, e := unix.GetsockoptUcred(s[1], unix.SOL_SOCKET, unix.SO_PEERCRED)
	if e != nil || cred.Pid != int32(os.Getpid()) {
		t.Fatal("missing peer proof", e)
	}
	raw, e := json.Marshal(plan(2))
	if e != nil {
		t.Fatal(e)
	}
	if e := unix.Send(s[0], raw, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL); e != nil {
		t.Fatal(e)
	}
	return s, cred
}

func TestLocalPacketAndRevocation(t *testing.T) {
	s, c := testControl(t, true)
	p, allowed, ok := readPacket(s[1], c)
	if !ok || !reflect.DeepEqual(p, plan(2)) || allowed(t.Context()) != Allowed() {
		t.Fatal("missing grant")
	}
	if _, _, ok := readPacket(s[1], c); ok {
		t.Fatal("replayed grant")
	}
	if e := unix.Shutdown(s[0], unix.SHUT_RDWR); e != nil {
		t.Fatal(e)
	}
	if allowed(t.Context()) {
		t.Fatal("authorizer disconnected")
	}
}

func TestLocalGrantRequiresRootAndMessageIdentity(t *testing.T) {
	s, c := testControl(t, true)
	_, _, ok := receive(s[1])
	if ok != (c.Uid == 0 && c.Pid > 1) {
		t.Fatal("incorrect root check")
	}
	s, c = testControl(t, true)
	c.Pid++
	if _, _, ok := readPacket(s[1], c); ok {
		t.Fatal("wrong sender")
	}
	s, c = testControl(t, false)
	if _, _, ok := readPacket(s[1], c); ok {
		t.Fatal("missing SCM credentials")
	}
	f, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if f.Close() != nil || w.Close() != nil {
			t.Error("pipe close")
		}
	}()
	if _, _, ok := receive(int(f.Fd())); ok {
		t.Fatal("accepted arbitrary stdin")
	}
}
