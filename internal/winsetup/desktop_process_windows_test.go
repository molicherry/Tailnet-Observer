//go:build windows && amd64

package winsetup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The test children have no WebView, network access or connection to the
// installed client. A closed test pipe is their only shutdown instruction.
func TestDesktopProcessHelper(t *testing.T) {
	if os.Getenv("OBSERVER_PROCESS_FIXTURE") != "hold" {
		return
	}
	fmt.Println("READY")
	if _, e := os.Stdin.Read(make([]byte, 1)); !errors.Is(e, io.EOF) {
		t.Fatal("expected end of test pipe")
	}
}

func heldDesktop(t *testing.T, ctx context.Context, path string) (uint32, io.WriteCloser) {
	t.Helper()
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestDesktopProcessHelper$")
	cmd.Env = append(os.Environ(), "OBSERVER_PROCESS_FIXTURE=hold")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := input.Close(); e != nil && !errors.Is(e, os.ErrClosed) {
			t.Error(e)
		}
		if e := cmd.Wait(); e != nil {
			t.Error("isolation helper exit", e)
		}
	})
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "READY" {
		t.Fatal("helper not ready")
	}
	return uint32(cmd.Process.Pid), input
}

func desktopFixture(t *testing.T) (context.Context, string) {
	t.Helper()
	// The test context is canceled before Cleanup. Keep the children
	// alive until the pipes close, with an independent hard deadline.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
	t.Cleanup(cancel)
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	// Never enumerate or address a user's running desktop during tests.
	path := filepath.Join(dir, fmt.Sprintf("observer-test-%d.exe", os.Getpid()))
	if err := os.WriteFile(path, b, 0700); err != nil {
		t.Fatal(err)
	}
	return ctx, path
}

func TestDesktopProcessSelection(t *testing.T) {
	ctx, path := desktopFixture(t)
	// Start in a different order from a normal launch. Only the surviving
	// process is eligible. The test never dispatches a message to a client.
	_, first := heldDesktop(t, ctx, path)
	remaining, _ := heldDesktop(t, ctx, path)
	_, third := heldDesktop(t, ctx, path)
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		t.Fatal(err)
	}
	// All children inherit our token. Hosted runners can be noninteractive
	// or elevated, in which case the earlier boundary must win.
	var expected error = duplicateClients(3)
	code := "MON15"
	if session == 0 {
		expected, code = otherSession, "MON19"
	} else if windows.GetCurrentProcessToken().IsElevated() {
		expected, code = elevatedClient, "MON22"
	}
	for _, strict := range []bool{false, true} {
		pid, h, err := matchingClient(ctx, path, strict)
		if pid != 0 || h != 0 || !errors.Is(err, expected) || !errors.Is(err, errDesktopSession) {
			t.Fatal("ambiguous process returned as a target", err)
		}
	}
	var report diagnosticLog
	report.desktopPresence(ctx, path)
	view := report.view(time.Now())
	if len(report.issues) != 1 || report.issues[0] != code ||
		!strings.Contains(view.headline, code) || !strings.Contains(view.text, "[提示] MON14") ||
		!strings.Contains(view.text, "[检查] "+code) ||
		!strings.Contains(view.text, "本次查询未发送关闭请求") || strings.Contains(view.text, filepath.Dir(path)) {
		t.Fatal("unhelpful or unredacted identity diagnostic")
	}
	if code == "MON15" && (!strings.Contains(view.text, "3 个桌面进程") ||
		!strings.Contains(view.text, "登录会话均一致") || !strings.Contains(view.text, "均未提升权限")) {
		t.Fatal("incorrect number or identity of same-path clients")
	}
	if pid, h, err := clientForExit(ctx, path); pid != 0 || h != 0 || !errors.Is(err, expected) {
		t.Fatal("persistent conflict must never select a target", err)
	}
	// Let the first and last finish while the installer is waiting. The
	// next scan must acquire a new handle, not reuse a rejected PID.
	released := make(chan error, 1)
	time.AfterFunc(180*time.Millisecond, func() { released <- errors.Join(first.Close(), third.Close()) })
	pid, h, err := clientForExit(ctx, path)
	if e := <-released; e != nil {
		t.Fatal(e)
	}
	if code != "MON15" {
		if pid != 0 || h != 0 || !errors.Is(err, expected) {
			t.Fatal("foreign or elevated client became eligible", err)
		}
		return
	}
	if err != nil || pid != remaining || h == 0 {
		t.Fatal("did not recheck after other clients left", err)
	}
	defer func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	}()
	if current, e := windows.GetProcessId(h); e != nil || current != remaining || !isLiveClient(h) {
		t.Fatal("unstable surviving process")
	}
	if err := recheckClient(ctx, path, remaining); err != nil {
		t.Fatal("sole surviving process rejected", err)
	}
	heldDesktop(t, ctx, path)
	if err := recheckClient(ctx, path, remaining); !errors.Is(err, duplicateClients(2)) {
		t.Fatal("missed another launch during the window check", err)
	}
}

func TestDesktopProcessIdentityNotInferred(t *testing.T) {
	if !errors.Is(verifyClientUser(0, 0), checkSession) {
		t.Fatal("missing session must fail closed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if pid, h, err := clientForExit(ctx, desktopExe); pid != 0 || h != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled check must never pick a process")
	}
	if notice := clientAdvice(errors.Join(duplicateClients(3), errors.New("private-account"))); notice.code != "MON15" ||
		!strings.Contains(notice.title, "3 个桌面进程") || strings.Contains(notice.detail(), "private") {
		t.Fatal("unsafe multiple-process diagnostic")
	}
}

func TestDesktopProcessReplacement(t *testing.T) {
	ctx, path := desktopFixture(t)
	first, a := heldDesktop(t, ctx, path)
	second, b := heldDesktop(t, ctx, path)
	var originals clientSet
	pin := func(pid uint32) windows.Handle {
		t.Helper()
		h, e := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if e != nil {
			t.Fatal(e)
		}
		return h
	}
	for _, pid := range []uint32{first, second} {
		originals = append(originals, clientProcess{pid, pin(pid)})
	}
	if err := failedClientCheck(pin(first), checkProcessImage); !errors.Is(err, checkProcessImage) {
		t.Fatal("unverified live client must not be considered gone")
	}
	// Replace the entire set while waiting, at precisely the same path.
	// Even a valid new instance must never inherit the old close request.
	heldDesktop(t, ctx, path)
	firstHandle := pin(first)
	if err := errors.Join(a.Close(), b.Close()); err != nil {
		t.Fatal(err)
	}
	for _, p := range originals {
		if state, e := windows.WaitForSingleObject(p.h, 10000); e != nil || state != windows.WAIT_OBJECT_0 {
			t.Fatal("original helper did not exit", e)
		}
	}
	if err := failedClientCheck(firstHandle, checkProcessImage); !errors.Is(err, clientDisappeared) {
		t.Fatal("a signalled process handle must be distinguished from a live image failure")
	}
	pid, h, err := originals.awaitSingle(ctx, path)
	if pid != 0 || h != 0 || !(errors.Is(err, clientDisappeared) || errors.Is(err, otherSession) || errors.Is(err, elevatedClient)) {
		t.Fatal("replacement was not rejected", err)
	}
}
