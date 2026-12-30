package windowsfull

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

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

// BackgroundInstallation is used by the separate SCM account and the
// elevated, installed configuration command. DesktopMonitor still requires
// an actual parent with the two private pipes.
func BackgroundInstallation(ctx context.Context) (Installation, bool) {
	expected, ok := BackgroundImage()
	exe, err := os.Executable()
	if !ok || err != nil || !strings.EqualFold(exe, expected) || ctx.Err() != nil {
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
