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
	if len(os.Args) != 1 || windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	payload, err := fs.Sub(embedded, "payload")
	if err == nil {
		err = winsetup.Run(ctx, payload, winsetup.Keys{Setup: "SETUP_KEY", Installer: "INSTALLER_KEY", Migration: "MIGRATION_KEY"})
	}
	stop()
	if errors.Is(err, winsetup.ErrExplained) {
		os.Exit(4)
	}
	if err != nil {
		if _, showErr := winsetup.Dialog("安装或恢复未确认完成。请核对发行签名、配套版本和本机权限。已有迁移时请在独立控制台核对恢复状态。不要手动覆盖文件或删除备份。", windows.MB_ICONERROR); showErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
