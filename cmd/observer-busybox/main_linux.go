// Command observer-busybox is the offline management entry point packaged
// as bin/tailnet-observer. It has no VPN, enrollment or service operations.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
	"golang.org/x/sys/unix"
)

const help = "Tailnet Observer Full · Linux ARM64 / BusyBox\ncheck 检查待安装目录  prepare 仅安装程序  verify 验证文件  status 查看状态\n不会接管或重启现有 VPN，不创建账号或开启采集。"

var (
	errTarget      = errors.New("目标位置已占用或无法确认。保留现有安装")
	errEnvironment = errors.New("请在 ARM64 BusyBox 主机的受保护安装目录内以管理员身份核对")
	errFiles       = errors.New("安装文件或权限与清单不一致。请保留现有 VPN")
	errAction      = errors.New("此版仅支持离线安装与核对。可用命令见 help")
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Tailnet Observer", buildversion.Current)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "help" {
		fmt.Println(help)
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	bounded, stop := context.WithTimeout(ctx, 2*time.Minute)
	err := execute(bounded, os.Args[1:])
	stop()
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func safeFile(name string, st fs.FileInfo) bool {
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok || raw.Uid != 0 || raw.Gid != 0 || st.Mode()&(os.ModeSymlink|os.ModeSetuid|os.ModeSetgid|os.ModeSticky|0022) != 0 {
		return false
	}
	if st.IsDir() {
		return st.Mode().Perm()&0700 == 0700
	}
	return st.Mode().IsRegular() && raw.Nlink == 1 && st.Mode().Perm()&0400 != 0 &&
		(st.Mode().Perm()&0100 != 0) == strings.HasPrefix(name, "bin/") &&
		(strings.HasPrefix(name, "bin/") || st.Mode().Perm()&0111 == 0)
}

func verify(ctx context.Context, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errFiles
	}
	if errors.Join(busyboxfull.Verify(ctx, root.FS(), safeFile), root.Close()) != nil {
		return errFiles
	}
	return nil
}

func execute(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errAction
	}
	install := args[0] == "prepare" || args[0] == "check"
	if !install && args[0] != "status" && args[0] != "verify" {
		return errAction
	}
	exe, err := os.Executable()
	if err != nil || runtime.GOARCH != "arm64" || os.Geteuid() != 0 || os.Getuid() != 0 {
		return errEnvironment
	}
	dir := filepath.Dir(filepath.Dir(exe))
	if exe != dir+"/bin/tailnet-observer" || (dir != busyboxfull.Stage && dir != busyboxfull.Root) || (install && dir != busyboxfull.Stage) {
		return errEnvironment
	}
	for _, d := range []string{"/", "/opt", dir} {
		st, e := os.Lstat(d)
		if e != nil || !st.IsDir() || !safeFile(".", st) || (d == dir && st.Mode().Perm() != 0700) {
			return errEnvironment
		}
	}
	if install {
		if _, err := os.Lstat(busyboxfull.Root); !errors.Is(err, os.ErrNotExist) {
			return errTarget
		}
	}
	if err := verify(ctx, dir); err != nil {
		return err
	}
	if args[0] == "prepare" {
		if ctx.Err() != nil || unix.Renameat2(unix.AT_FDCWD, busyboxfull.Stage, unix.AT_FDCWD, busyboxfull.Root, unix.RENAME_NOREPLACE) != nil {
			return errTarget
		}
		dir = busyboxfull.Root
		if err := verify(ctx, dir); err != nil {
			return err
		}
	}
	fmt.Printf("Tailnet Observer Full %s · Linux ARM64 BusyBox · 文件校验通过\n", buildversion.Current)
	if dir == busyboxfull.Stage {
		fmt.Println("准备目录已核验，尚未安装。")
		return nil
	}
	fmt.Println("程序已安装。本入口未启动 Full 或采集，未变更系统启动项。")
	if args[0] == "status" {
		for _, p := range []string{"/run/tailscale/tailscaled.sock", "/sys/class/net/tailscale0"} {
			if _, e := os.Lstat(p); e == nil {
				fmt.Println("检测到现有 VPN 接口或套接字。保持原样，请勿并行启动第二个核心。")
				return nil
			} else if !errors.Is(e, os.ErrNotExist) {
				return errEnvironment
			}
		}
		fmt.Println("未发现标准 VPN 接口或套接字，无法据此确认联网状态。")
	}
	return nil
}
