package windowsfull

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// MonitorHello is versioned, bound to one local account's selected node and
// running service, and contains no token or plaintext device identifier.
type MonitorHello [4 + sha256.Size]byte

func (i Installation) MonitorBinding(node string) (MonitorHello, bool) {
	var out MonitorHello
	if i.pid == 0 || i.image == "" || i.created == (windows.Filetime{}) || node == "" {
		return out, false
	}
	copy(out[:], "TOF1")
	var identity [12]byte
	binary.BigEndian.PutUint32(identity[:4], i.pid)
	binary.BigEndian.PutUint32(identity[4:8], i.created.HighDateTime)
	binary.BigEndian.PutUint32(identity[8:], i.created.LowDateTime)
	sum := sha256.Sum256(append(identity[:], node...))
	copy(out[4:], sum[:])
	return out, true
}

// The monitor's only output on the two inherited pipes is a fixed event.
// An acknowledgement may refer to a queued batch, not the newest sample.
const (
	MonitorPending       byte = 'P'
	MonitorApproved      byte = 'A'
	MonitorBuffering     byte = 'B'
	MonitorProbeExcluded byte = 'E'
	MonitorGap           byte = 'G'
	MonitorDelayed       byte = 'D'
	MonitorAcknowledged  byte = 'K'
	MonitorPaused        byte = 'H'
	MonitorDenied        byte = 'X'
	MonitorNoProfile     byte = 'N'
	MonitorUnavailable   byte = 'U'
)

const (
	desktopName = "Observer-Desktop.exe"
	monitorName = "observer-agent-full.exe"
)

func kitFile(file, program, tags string) bool {
	real, err := filepath.EvalSymlinks(file)
	if err != nil || !strings.EqualFold(real, file) {
		return false
	}
	info, err := buildinfo.ReadFile(file)
	return err == nil && kitBuild(info, program, tags)
}

// MonitorExecutable is derived only from the installation proven by SCM.
// Never search PATH, accept caller-supplied arguments or use a shell.
func (i Installation) MonitorExecutable() (string, bool) {
	if i.pid == 0 || !filepath.IsAbs(i.image) || !strings.EqualFold(filepath.Base(i.image), "tailscaled.exe") {
		return "", false
	}
	dir := filepath.Dir(i.image)
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	if companion(filepath.Dir(dir), exe) && strings.EqualFold(coreDirectory(exe), dir) {
		dir = filepath.Dir(exe)
	}
	path := filepath.Join(dir, monitorName)
	if !kitFile(path, "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver", "ts_omit_logtail,observer_windows_full") {
		return "", false
	}
	return path, true
}

func ownedPipes(pid uint32, input, output windows.Handle) bool {
	var writer, reader uint32
	return pid != 0 && input != output &&
		windows.GetNamedPipeClientProcessId(input, &writer) == nil && writer == pid &&
		windows.GetNamedPipeServerProcessId(output, &reader) == nil && reader == pid
}

func sameUser(pid uint32) (ok bool) {
	var a, b uint32
	if windows.ProcessIdToSessionId(pid, &a) != nil || windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &b) != nil || a != b {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer func() {
		if windows.CloseHandle(h) != nil {
			ok = false
		}
	}()
	var token windows.Token
	if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) != nil {
		return false
	}
	defer func() {
		if token.Close() != nil {
			ok = false
		}
	}()
	mine, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	user, err := token.GetTokenUser()
	return err == nil && mine.User.Sid.Equals(user.User.Sid)
}

// DesktopMonitor verifies the actual parent and both inherited pipe ends
// before allowing the installed collector to touch its own Full profile.
func DesktopMonitor(ctx context.Context) (Installation, string, bool) {
	deny := Installation{}
	if ctx.Err() != nil || os.Stdin == nil || os.Stdout == nil {
		return deny, "", false
	}
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Base(exe), monitorName) {
		return deny, "", false
	}
	child, err := readProcess(windows.GetCurrentProcessId(), exe)
	if err != nil || child.parent == 0 {
		return deny, "", false
	}
	pid := uint32(child.parent)
	if !ownedPipes(pid, windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())) || !sameUser(pid) {
		return deny, "", false
	}
	desktop := filepath.Join(filepath.Dir(exe), desktopName)
	parent, err := readProcess(pid, desktop)
	if err != nil || parent.started.Nanoseconds() > child.started.Nanoseconds() ||
		!kitFile(desktop, "github.com/molicherry/Tailnet-Observer/desktop", "desktop,production,ts_omit_logtail") {
		return deny, "", false
	}
	var service Installation
	if _, err := inspectService(ctx, &service, desktop); err != nil || service.pid == 0 {
		return deny, "", false
	}
	expected, ok := service.MonitorExecutable()
	if !ok || !strings.EqualFold(exe, expected) {
		return deny, "", false
	}
	base, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil || !filepath.IsAbs(base) || ctx.Err() != nil {
		return deny, "", false
	}
	return service, filepath.Join(base, "TailnetObserver-Full"), true
}
