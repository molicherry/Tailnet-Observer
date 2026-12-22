//go:build windows && amd64

package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"os"
	"os/signal"

	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"golang.org/x/sys/windows"
)

//go:embed payload
var embedded embed.FS

func main() {
	if windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	payload, err := fs.Sub(embedded, "payload")
	if err == nil {
		err = winsetup.Launch(ctx, payload, winsetup.Keys{Setup: "SETUP_KEY", Installer: "INSTALLER_KEY", Migration: "MIGRATION_KEY"})
	}
	stop()
	if errors.Is(err, winsetup.ErrClientOnly) {
		os.Exit(winsetup.ClientExit)
	}
	if errors.Is(err, winsetup.ErrOpenDesktop) {
		os.Exit(winsetup.DesktopExit)
	}
	if errors.Is(err, winsetup.ErrExplained) {
		os.Exit(4)
	}
	if err != nil {
		if _, showErr := winsetup.Dialog("未能验证或完成安装。请确认使用完整的 Observer-Setup-x64.exe 并检查管理员权限。如下载不完整，请从原发行渠道重新获取安装包。请保留原版程序、恢复记录和备份。", windows.MB_ICONERROR); showErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
