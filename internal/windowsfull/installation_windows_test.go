package windowsfull

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestConfiguredImageRequiresInstalledService(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Tailnet Observer Full")
	exe := filepath.Join(dir, "Observer-Desktop.exe")
	daemon := filepath.Join(dir, "tailscaled.exe")
	good := mgr.Config{DisplayName: "Tailnet Observer Full (development)", ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, ServiceStartName: "LocalSystem", BinaryPathName: "\"" + daemon + "\""}
	if configuredImage(good, root, exe) != daemon {
		t.Fatal("installer contract")
	}
	updated := filepath.Join(root, DesktopDirectory, desktopName)
	agent := filepath.Join(root, DesktopDirectory, monitorName)
	if configuredImage(good, root, updated) != daemon || !companion(root, updated) || !companion(root, agent) ||
		companion(root, exe) || companion(root, filepath.Join(root, "other", desktopName)) ||
		configuredImage(good, root, agent) != "" || configuredImage(good, root, updated+".bak") != "" {
		t.Fatal("unexpected companion location")
	}
	for _, edit := range []func(*mgr.Config){
		func(c *mgr.Config) { c.BinaryPathName += " --socket=other" },
		func(c *mgr.Config) { c.BinaryPathName = daemon },
		func(c *mgr.Config) {
			c.BinaryPathName = "\"" + filepath.Join(root, "Tailscale", "tailscaled.exe") + "\""
		},
		func(c *mgr.Config) { c.ServiceType = windows.SERVICE_WIN32_SHARE_PROCESS },
		func(c *mgr.Config) { c.ServiceStartName = "LocalService" },
		func(c *mgr.Config) { c.DisplayName = "Tailscale" },
	} {
		candidate := good
		edit(&candidate)
		if configuredImage(candidate, root, exe) != "" || configuredImage(candidate, root, updated) != "" {
			t.Fatal("accepted another configuration")
		}
	}
	if configuredImage(good, ".", exe) != "" || configuredImage(good, root, filepath.Join(root, "Observer-Desktop.exe")) != "" {
		t.Fatal("non-installed window")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := LocalInstallation(ctx); ok || (Installation{}).OwnsPipe(ctx, 0) {
		t.Fatal("cancelled inspection")
	}
}

func TestFullBuildTagsAreRequired(t *testing.T) {
	b := &debug.BuildInfo{Path: "tailscale.com/cmd/tailscaled", Settings: []debug.BuildSetting{
		{Key: "GOARCH", Value: "amd64"}, {Key: "GOOS", Value: "windows"}, {Key: "-trimpath", Value: "true"},
		{Key: "CGO_ENABLED", Value: "0"}, {Key: "-tags", Value: "ts_omit_logtail,observer_full"},
	}}
	if !isFullBuild(b) || isFullBuild(nil) {
		t.Fatal("wrong build baseline")
	}
	for i := range b.Settings {
		v := b.Settings[i].Value
		b.Settings[i].Value = "other"
		if isFullBuild(b) {
			t.Fatalf("missing %s", b.Settings[i].Key)
		}
		b.Settings[i].Value = v
	}
	b.Path = "tailscale.com/cmd/tailscale"
	if isFullBuild(b) {
		t.Fatal("accepted CLI as service")
	}
}

func TestInstallationProcessLifetime(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pid := windows.GetCurrentProcessId()
	owner, err := readProcess(pid, exe)
	if err != nil {
		t.Fatal(err)
	}
	i := Installation{image: exe, pid: pid, created: owner.started}
	if !i.matches(pid, owner, owner) || i.OwnsPipe(t.Context(), windows.InvalidHandle) {
		t.Fatal("service evidence")
	}
	if _, err := readProcess(pid, exe+".different"); err == nil {
		t.Fatal("process image mismatch")
	}
	child := processIdentity{parent: uintptr(pid), started: owner.started}
	if !i.matches(pid+1, owner, child) {
		t.Fatal("upstream child not recognized")
	}
	child.parent++
	if i.matches(pid+1, owner, child) {
		t.Fatal("wrong parent")
	}
	child.parent = uintptr(pid)
	child.started = windows.NsecToFiletime(owner.started.Nanoseconds() - 1000000)
	if i.matches(pid+1, owner, child) {
		t.Fatal("child predates service")
	}
	stale := owner
	stale.started.LowDateTime++
	if i.matches(pid, stale, stale) || i.matches(pid+1, stale, child) || i.matches(0, owner, owner) {
		t.Fatal("reused pid or dead instance")
	}
}

func TestServiceProcessAlreadyExited(t *testing.T) {
	if os.Getenv("OBSERVER_SERVICE_TEST_CHILD") == "exit-259" {
		os.Exit(259)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestServiceProcessAlreadyExited$")
	cmd.Env = append(cmd.Environ(), "OBSERVER_SERVICE_TEST_CHILD=exit-259")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	waitErr := cmd.Wait()
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	}()
	if waitErr == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 259 {
		t.Fatalf("unexpected test subprocess exit: %v", waitErr)
	}
	if processAlive(h) || processAlive(0) {
		t.Fatal("accepted exited or invalid process")
	}
}

// Use a disposable local pipe and our own process. No service is started and
// no test connection goes to the installed client's system pipe.
func TestInstallationOwnsOnlyCurrentPipe(t *testing.T) {
	path, err := windows.UTF16PtrFromString("\\\\.\\pipe\\LOCAL\\observer-installation-test-" + rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	server, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 4096, 4096, 500, nil)
	if err != nil {
		t.Fatal(err)
	}
	closeHandle := func(h windows.Handle) {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	}
	defer closeHandle(server)
	client, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer closeHandle(client)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pid := windows.GetCurrentProcessId()
	owner, err := readProcess(pid, exe)
	if err != nil {
		t.Fatal(err)
	}
	installed := Installation{image: exe, pid: pid, created: owner.started}
	if !installed.OwnsPipe(t.Context(), client) {
		t.Fatal("live local test pipe rejected")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if installed.OwnsPipe(cancelled, client) {
		t.Fatal("cancelled ownership check succeeded")
	}
	wrong := installed
	wrong.image += ".different"
	if wrong.OwnsPipe(t.Context(), client) {
		t.Fatal("unrelated image accepted")
	}
	wrong = installed
	wrong.created.LowDateTime++
	if wrong.OwnsPipe(t.Context(), client) {
		t.Fatal("stale service accepted")
	}
}
