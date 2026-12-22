package windowsfull

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestMonitorBinding(t *testing.T) {
	i := Installation{image: `C:\Program Files\Tailnet Observer Full\tailscaled.exe`, pid: 51, created: windows.Filetime{HighDateTime: 5, LowDateTime: 3}}
	id := "synthetic-local-node"
	control, ok := i.MonitorBinding(id)
	if !ok || string(control[:4]) != "TOF1" || bytes.Contains(control[:], []byte(id)) {
		t.Fatal("binding shape")
	}
	if v, ok := i.MonitorBinding(id); !ok || v != control {
		t.Fatal("unstable observation")
	}
	for _, edit := range []func(*Installation){
		func(i *Installation) { i.pid++ },
		func(i *Installation) { i.created.HighDateTime++ },
		func(i *Installation) { i.created.LowDateTime++ },
	} {
		different := i
		edit(&different)
		if v, ok := different.MonitorBinding(id); !ok || v == control {
			t.Fatal("stale service accepted")
		}
	}
	if _, ok := (Installation{}).MonitorBinding(id); ok {
		t.Fatal("unverified service")
	}
	if _, ok := i.MonitorBinding(""); ok {
		t.Fatal("no device")
	}
	if v, ok := i.MonitorBinding(id + "-other"); !ok || v == control {
		t.Fatal("binding shared between nodes")
	}
	if _, ok := (Installation{}).MonitorExecutable(); ok {
		t.Fatal("unknown collector path")
	}
	if _, _, ok := DesktopMonitor(t.Context()); ok {
		t.Fatal("unit test binary accepted as installed agent")
	}
}

func TestMonitorInheritedPipes(t *testing.T) {
	if os.Getenv("OBSERVER_TEST_INHERITED_PIPES") == "1" {
		pid := uint32(os.Getppid())
		if !ownedPipes(pid, windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())) {
			t.Fatal("wrong inherited pipe owner")
		}
		if !sameUser(pid) {
			t.Fatal("wrong user")
		}
		if ownedPipes(windows.GetCurrentProcessId(), windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())) {
			t.Fatal("inherited ends attributed to child")
		}
		if ownedPipes(pid, 0, 0) {
			t.Fatal("invalid handles")
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMonitorInheritedPipes$")
	cmd.Env = append(cmd.Environ(), "OBSERVER_TEST_INHERITED_PIPES=1")
	cmd.Stdin = strings.NewReader("")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pipe check: %v %s", err, b)
	}
}
