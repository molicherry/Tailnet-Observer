//go:build integration && busybox_field

package guardtcp

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Run only in a dedicated offline namespace. The sole listener is a
// transient loopback echo. No real tunnel address is dialed by these tests.
func fieldNamespace(t *testing.T) {
	t.Helper()
	devs, err := net.Interfaces()
	nnp, e := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	_, docker := os.Stat("/.dockerenv")
	if err != nil || e != nil || nnp != 1 || docker != nil || len(devs) != 1 || devs[0].Name != "lo" {
		t.Fatal("isolated Linux namespace required")
	}
}

func TestBusyBoxDescriptorBetweenAccounts(t *testing.T) {
	const low = 31415
	fieldNamespace(t)
	if os.Getenv("GUARD_TCP_TEST_CHILD") == "1" {
		caps, err := os.ReadFile("/proc/self/status")
		if os.Getuid() != low || os.Getgid() != low || err != nil || !strings.Contains(string(caps), "CapEff:\t0000000000000000") {
			t.Fatal("unexpected privileges")
		}
		c, err := Inherited()
		if err != nil {
			t.Fatal("inherited channel")
		}
		defer func() {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}()
		tcp, err := c.exchange(t.Context(), privateRoute())
		if err != nil {
			t.Fatal("descriptor receive")
		}
		defer func() {
			if err := tcp.Close(); err != nil {
				t.Error(err)
			}
		}()
		raw, e := tcp.SyscallConn()
		if e != nil {
			t.Fatal("TCP expected")
		}
		verified := false
		if raw.Control(func(fd uintptr) {
			dev, e := unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
			verified = e == nil && dev == "lo"
		}) != nil || !verified {
			t.Fatal("cannot verify inherited device")
		}
		if privateRoute().check(tcp, 1) == nil {
			t.Fatal("unexpected route accepted")
		}
		if tcp.SetDeadline(time.Now().Add(4*time.Second)) != nil {
			t.Fatal("deadline")
		}
		if n, e := tcp.Write([]byte("test")); n != 4 || e != nil {
			t.Fatal("writer send")
		}
		b := make([]byte, 2)
		if _, e = io.ReadFull(tcp, b); e != nil || string(b) != "OK" {
			t.Fatal("writer receive")
		}
		return
	}
	if os.Getuid() != 0 {
		t.Fatal("isolated control must own socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	parent, f, err := Pair()
	if err != nil {
		t.Fatal("socketpair")
	}
	defer func() {
		if err := parent.Close(); err != nil {
			t.Error(err)
		}
	}()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal("local test listener")
	}
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	if listener.SetDeadline(time.Now().Add(7*time.Second)) != nil {
		t.Fatal("deadline")
	}
	path, e := os.Executable()
	if e != nil {
		t.Fatal("executable")
	}
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestBusyBoxDescriptorBetweenAccounts$", "-test.timeout=9s")
	cmd.Dir = "/"
	cmd.Env = []string{"GUARD_TCP_TEST_CHILD=1", "GOMAXPROCS=2"}
	cmd.ExtraFiles = []*os.File{f}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: low, Gid: low, Groups: []uint32{}}}
	cmd.Stdout = os.Stdout
	if e = cmd.Start(); e != nil {
		t.Fatal("start isolated child")
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	pin := testPin(t)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, parent, unix.Ucred{Pid: int32(cmd.Process.Pid), Uid: low, Gid: low}, pin, func(ctx context.Context, r route) (*net.TCPConn, error) {
			if r != privateRoute() {
				return nil, ErrRefused
			}
			d := net.Dialer{Control: func(_, _ string, raw syscall.RawConn) error {
				var e error
				if err := raw.Control(func(fd uintptr) { e = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, "lo") }); err != nil {
					return err
				}
				return e
			}}
			c, e := d.DialContext(ctx, "tcp4", listener.Addr().String())
			if e != nil {
				return nil, e
			}
			return c.(*net.TCPConn), nil
		})
	}()
	peer, e := listener.AcceptTCP()
	if e == nil {
		if peer.SetDeadline(time.Now().Add(4*time.Second)) != nil {
			t.Error("deadline")
		}
		b := make([]byte, 4)
		if _, e = io.ReadFull(peer, b); e != nil || string(b) != "test" {
			t.Error("control receive")
		}
		if n, x := peer.Write([]byte("OK")); n != 2 || x != nil {
			t.Error("control send")
		}
		if err := peer.Close(); err != nil {
			t.Error(err)
		}
	} else {
		t.Error("no descriptor dial")
	}
	if e := cmd.Wait(); e != nil {
		t.Error("child did not verify descriptor")
	}
	if e := <-done; e != nil {
		t.Error("control channel failed")
	}
}
