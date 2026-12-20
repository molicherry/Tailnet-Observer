package windowsfull

import (
	"context"
	"debug/buildinfo"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// Installation is internal evidence for one service instance. Never pass
// process identifiers, file names or local account information to the UI.
type Installation struct {
	image   string
	pid     uint32
	created windows.Filetime
}

// LocalInstallation permits control only of the installed Full core. The
// regular inspector can still report another client's service as read-only.
func LocalInstallation(ctx context.Context) (Installation, bool) {
	var target Installation
	if _, err := inspectService(ctx, &target, ""); err != nil || ctx.Err() != nil || target.pid == 0 {
		return Installation{}, false
	}
	return target, true
}

func configuredImage(cfg mgr.Config, root, exe string) string {
	dir := filepath.Join(root, "Tailnet Observer Full")
	path := filepath.Join(dir, "tailscaled.exe")
	if !filepath.IsAbs(root) || !strings.EqualFold(exe, filepath.Join(dir, "Observer-Desktop.exe")) ||
		cfg.DisplayName != "Tailnet Observer Full (development)" || cfg.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS ||
		!strings.EqualFold(cfg.ServiceStartName, "LocalSystem") ||
		!strings.EqualFold(cfg.BinaryPathName, "\""+path+"\"") {
		return ""
	}
	return path
}

// Build metadata distinguishes the development kit from a stock binary.
// It does not replace verification of a signed release manifest.
func isFullBuild(info *debug.BuildInfo) bool {
	return kitBuild(info, "tailscale.com/cmd/tailscaled", "ts_omit_logtail,observer_full") ||
		kitBuild(info, "tailscale.com/cmd/tailscaled", release.WindowsTrialTags) ||
		kitBuild(info, "tailscale.com/cmd/tailscaled", release.WindowsPreserveTags)
}

func kitBuild(info *debug.BuildInfo, path, tags string) bool {
	if info == nil || info.Path != path {
		return false
	}
	want := map[string]string{"GOOS": "windows", "GOARCH": "amd64", "CGO_ENABLED": "0", "-tags": tags, "-trimpath": "true"}
	for _, v := range info.Settings {
		if expected, ok := want[v.Key]; ok {
			if v.Value != expected {
				return false
			}
			delete(want, v.Key)
		}
	}
	return len(want) == 0
}

func installed(ctx context.Context, cfg mgr.Config, pid uint32, desktop string) Installation {
	if pid == 0 || ctx.Err() != nil {
		return Installation{}
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, 0)
	if err != nil {
		return Installation{}
	}
	if desktop == "" {
		desktop, err = os.Executable()
		if err != nil {
			return Installation{}
		}
	}
	path := configuredImage(cfg, root, desktop)
	if path == "" {
		return Installation{}
	}
	for _, file := range []string{path, desktop} {
		real, err := filepath.EvalSymlinks(file)
		if err != nil || !strings.EqualFold(file, real) {
			return Installation{}
		}
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil || !isFullBuild(info) || ctx.Err() != nil {
		return Installation{}
	}
	owner, err := readProcess(pid, path)
	if err != nil {
		return Installation{}
	}
	return Installation{path, pid, owner.started}
}

type processIdentity struct {
	parent  uintptr
	started windows.Filetime
}

func readProcess(pid uint32, path string) (info processIdentity, err error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return info, err
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(h)) }()
	var buf [32768]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 ||
		!strings.EqualFold(windows.UTF16ToString(buf[:size]), path) {
		return info, errors.New("unexpected service process")
	}
	var data windows.PROCESS_BASIC_INFORMATION
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&data), uint32(unsafe.Sizeof(data)), nil); err != nil {
		return info, err
	}
	if data.UniqueProcessId != uintptr(pid) {
		return info, errors.New("unexpected service PID")
	}
	var exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &info.started, &exit, &kernel, &user); err != nil {
		return info, err
	}
	if (info.started == windows.Filetime{}) || !processAlive(h) {
		return info, errors.New("service process stopped")
	}
	info.parent = data.InheritedFromUniqueProcessId
	return info, nil
}

// The exit FILETIME is undefined for a live process. A zero-time wait checks
// the handle itself, including an exited process with code STILL_ACTIVE.
func processAlive(h windows.Handle) bool {
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

// On Windows the upstream SCM process supervises a child running the same
// binary. A matching file name alone or a reused PID is insufficient.
func (i Installation) matches(pid uint32, owner, peer processIdentity) bool {
	if i.pid == 0 || pid == 0 || i.image == "" || (i.created == windows.Filetime{}) || owner.started != i.created {
		return false
	}
	if pid == i.pid {
		return peer == owner
	}
	return peer.parent == uintptr(i.pid) && peer.started.Nanoseconds() >= owner.started.Nanoseconds()
}

func (i Installation) OwnsPipe(ctx context.Context, pipe windows.Handle) bool {
	var pid uint32
	if ctx.Err() != nil || i.pid == 0 || windows.GetNamedPipeServerProcessId(pipe, &pid) != nil || pid == 0 {
		return false
	}
	peer, err := readProcess(pid, i.image)
	if err != nil {
		return false
	}
	owner, err := readProcess(i.pid, i.image)
	return err == nil && ctx.Err() == nil && i.matches(pid, owner, peer)
}
