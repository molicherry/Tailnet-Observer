package windowsfull

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const CollectorServiceName = "TailnetObserverCollector"

// CollectorSID is shared by provisioning, service startup and read-only
// feed verification. Never accept a caller-provided account or group.
func CollectorSID() (*windows.SID, bool) {
	sid, domain, _, err := windows.LookupSID("", "NT SERVICE\\"+CollectorServiceName)
	if err != nil || sid == nil || !strings.EqualFold(domain, "NT SERVICE") || !strings.HasPrefix(sid.String(), "S-1-5-80-") {
		return nil, false
	}
	return sid, true
}

// BackgroundImage cannot be selected by the WebView or the service command.
// Accept only the protected sibling installation, never a copy in Downloads.
func BackgroundImage() (string, bool) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, 0)
	if err != nil || !filepath.IsAbs(root) {
		return "", false
	}
	dir := filepath.Join(root, DesktopDirectory)
	agent := filepath.Join(dir, monitorName)
	desktop := filepath.Join(dir, desktopName)
	for _, path := range []string{dir, agent, desktop} {
		real, err := filepath.EvalSymlinks(path)
		if err != nil || !strings.EqualFold(real, path) {
			return "", false
		}
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil || !protectedProgram(sd) {
			return "", false
		}
	}
	if !kitFile(agent, "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver", "ts_omit_logtail,observer_windows_full") ||
		!kitFile(desktop, "github.com/molicherry/Tailnet-Observer/desktop", "desktop,production,ts_omit_logtail") {
		return "", false
	}
	return agent, true
}

func installedAgent(ctx context.Context) (string, bool) {
	if ctx.Err() != nil {
		return "", false
	}
	expected, ok := BackgroundImage()
	exe, err := os.Executable()
	return exe, ok && err == nil && strings.EqualFold(exe, expected) && ctx.Err() == nil
}

// BackgroundInstallation is the interactive, elevated configuration path.
// The service uses only CollectorFeed and never an interactive LocalAPI.
func BackgroundInstallation(ctx context.Context) (Installation, bool) {
	exe, ok := installedAgent(ctx)
	if !ok {
		return Installation{}, false
	}
	var service Installation
	desktop := filepath.Join(filepath.Dir(exe), desktopName)
	if _, err := inspectService(ctx, &service, desktop); err != nil || service.pid == 0 {
		return Installation{}, false
	}
	actual, ok := service.MonitorExecutable()
	if !ok || !strings.EqualFold(actual, exe) || ctx.Err() != nil {
		return Installation{}, false
	}
	return service, true
}

// CollectorFeed exposes only authenticating a read pipe. It cannot be
// passed to the interactive reader or used to select a monitor executable.
type CollectorFeed struct{ core Installation }

func (f CollectorFeed) OwnsPipe(ctx context.Context, pipe windows.Handle) bool {
	return f.core.systemMetadata && f.core.OwnsPipe(ctx, pipe)
}

func collectorRole(inService bool, session uint32, expected, actual *windows.SID) bool {
	return inService && session == 0 && expected != nil && actual != nil &&
		strings.HasPrefix(expected.String(), "S-1-5-80-") && expected.Equals(actual)
}

func collectorContext() bool {
	var session uint32
	inService, err := svc.IsWindowsService()
	if err != nil || !inService || windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil {
		return false
	}
	sid, ok := CollectorSID()
	if !ok {
		return false
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && u != nil && collectorRole(inService, session, sid, u.User.Sid)
}

// VerifyCollectorFeed runs after the handler has matched its own SCM
// configuration. Token elevation is not a test for the ability of a virtual
// account to open LocalSystem processes. Always authenticate both snapshots
// and the exact kernel image, including again on each new pipe.
func VerifyCollectorFeed(ctx context.Context) (CollectorFeed, bool) {
	if ctx.Err() != nil || !collectorContext() {
		return CollectorFeed{}, false
	}
	exe, ok := installedAgent(ctx)
	if !ok {
		return CollectorFeed{}, false
	}
	root := filepath.Dir(filepath.Dir(exe))
	if !companion(root, exe) {
		return CollectorFeed{}, false
	}
	r, err := readService(ctx)
	if err != nil || r.State != "running" || r.Location != "companion" || r.pid == 0 || r.config == nil {
		return CollectorFeed{}, false
	}
	path := verifiedCoreImage(ctx, *r.config, root, filepath.Join(filepath.Dir(exe), desktopName))
	if path == "" {
		return CollectorFeed{}, false
	}
	target := metadataInstallation(ctx, path, r.pid)
	if !target.systemMetadata || ctx.Err() != nil {
		return CollectorFeed{}, false
	}
	if actual, ok := target.MonitorExecutable(); !ok || !strings.EqualFold(actual, exe) || ctx.Err() != nil {
		return CollectorFeed{}, false
	}
	return CollectorFeed{core: target}, true
}
