//go:build !observer_container

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/authinput"
	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const help = `Tailnet Observer · Linux Full
  tailnet-observer --version
  tailnet-observer status | devices
  tailnet-observer desktop | tray
  tailnet-observer login | logout | connect | disconnect
  tailnet-observer login-key  （未登录时在本机终端隐藏输入设备 Auth Key）
  tailnet-observer dns | routes | shields | exit-lan | advertise-exit  on|off
  tailnet-observer exit-node 可用出口的网络地址|off
  tailnet-observer paths
  tailnet-observer preset save 对端IPv4 | preset clear
预设只保存当前用户已核对的设置。paths 显示可用预设，不自动应用。
  tailnet-observer path 对端IPv4 off
  tailnet-observer path 对端IPv4 manual 中继IPv4
  tailnet-observer path 对端IPv4 auto|assist 中继IPv4 [第二台IPv4 第三台IPv4]
  tailnet-observer monitor 接收端的网络地址|on|off
  tailnet-observer probe 在线设备的网络IPv4地址|off
  tailnet-observer diagnose --confirm [--system-dns] 在线业务设备的网络IPv4地址
体检发送三次设置 DF 的内层回显。选填 --system-dns 会将设备的 MagicDNS 名称交给系统解析器，查询可能到达上游。
  tailnet-observer survey --confirm [--pair=本轮对照码] 私有中继IPv4 [第二台IPv4]
指定 --pair 才会打印可复制的匿名化对照记录。对照码由私有中继页面生成，请勿复用。
专项测量仅限已配置监控的本机。每站点最多三轮，可能维持 NAT 或影响路径。按 Ctrl+C 取消。
每小时与回显共用 12 次额度，每站点占一次，同一目标间隔至少 5 分钟。
选路只在本次核心运行有效。两端都需允许同一个内网 DERP。auto 按质量择优，assist 配合另一端。
回显仅限本次开机内的一个对端，约五分钟一次。停采时清除选择。
更改 VPN 或采集须使用本机管理员权限。断开、退出和更换出口可能影响远程连接。
申请后请在已配对面板批准。停用采集不会登出 VPN。
首次运行和迁移请先读 /opt/observer-full/README.md`

func main() {
	if unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil {
		fmt.Fprintln(os.Stderr, errCore)
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Tailnet Observer", buildversion.Current)
		return
	}
	a, e := parse(os.Args[1:])
	if e == nil && a.name == "help" {
		fmt.Println(help)
		return
	}
	if e == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
		e = process(ctx, a)
		cancel()
		stop()
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

func process(ctx context.Context, a action) error {
	if os.Geteuid() != os.Getuid() {
		return errAuth
	}
	if exe, e := os.Executable(); e != nil || exe != root+"/bin/tailnet-observer" || !trusted(exe, false) {
		return errCore
	}
	if a.name == "desktop" || a.name == "tray" {
		if os.Geteuid() == 0 || !checked(ctx, "client.py") {
			return fmt.Errorf("请在普通用户桌面会话中启动。如无 GTK 3，请使用 status 和 help")
		}
		if err := syscall.Exec("/usr/bin/python3", []string{"python3", "-I", "-B", root + "/client.py", a.name}, os.Environ()); err != nil {
			return fmt.Errorf("桌面入口需要 Python 3 和 GTK 3。服务器可以直接使用命令行")
		}
		return nil
	}
	localPreset := a.name == "preset" || a.name == "preset-window"
	privileged := !a.readonly() && !localPreset
	if privileged && os.Geteuid() != 0 {
		return errAuth
	}
	if (a.name == "monitor" || a.name == "probe") && a.value == "off" {
		return controlCollector(ctx, a, nil)
	}
	pid, e := installed(ctx, privileged)
	if e != nil {
		return e
	}
	lc := localClient(dial(pid))
	s, st, p, e := view(ctx, lc, privileged)
	if e != nil {
		return e
	}
	if localPreset {
		if err := editPreset(ctx, lc, st, a); err != nil {
			return err
		}
		fmt.Println("已更新当前用户的本机预设，未改动当前连接。")
		return nil
	}
	if a.readonly() {
		if (a.name == "snapshot" || a.name == "devices" || a.name == "status") && s.State == "Running" && os.Geteuid() != 0 {
			s, st, e = snapshotWithLinks(ctx, lc, s, st, p)
			if e != nil {
				return e
			}
		}
		if a.name == "snapshot" || a.name == "paths" {
			s.Transport = readPaths(ctx, lc, st)
			// The settings dialog obtains a root snapshot through pkexec.
			// Never surface root's presets in an ordinary user's desktop.
			if s.Transport != nil && (a.name == "paths" || os.Geteuid() != 0) {
				s.Transport.Presets = listPresets(ctx, st, s.Transport.Stamp)
			}
			if a.name == "paths" {
				return showPaths(os.Stdout, s.Transport, s.Devices)
			}
		}
		s.Probe = probeDisplay(ctx, st)
		if u, err := service(ctx, agent); err == nil {
			s.Collector = u.state
			s.receipt(u.status, u.pid, time.Now())
		}
		if a.name == "snapshot" {
			if json.NewEncoder(os.Stdout).Encode(s) != nil {
				return errCore
			}
			return nil
		}
		fmt.Printf("Tailnet Observer · Linux Full   %s   %s   %s\n", s.State, s.Self.Name, s.Self.IP)
		fmt.Println("客户端版本", s.ClientVersion)
		if a.name == "status" && s.State == "Running" {
			if os.Geteuid() == 0 {
				fmt.Println("底层网络 · 请以普通用户运行 tailnet-observer status 查看已有检查。")
			} else if s.Environment != "" {
				fmt.Println("底层网络 ·", s.Environment)
			} else {
				fmt.Println("底层网络 · 未取得近 15 分钟内的核心记录。旧版可能不提供此项。")
			}
		}
		if s.ServerVersion != "" {
			fmt.Println("服务端版本", s.ServerVersion, "  回执时间", s.ServerReceipt)
		} else {
			fmt.Println("服务端版本 未确认")
		}
		fmt.Printf("可见设备 %d   采集进程 %s（上报结果请看面板）\n", len(s.Devices), s.Collector)
		fmt.Printf("本次开机的回显选择 %s（实际测量请看面板）\n", s.Probe)
		if a.name == "devices" {
			for _, d := range s.Devices {
				fmt.Printf("%-18s %-10s %s  %s\n", d.IP, d.State, d.Name, d.Route)
			}
		} else if p := s.Prefs; p != nil {
			fmt.Printf("DNS %t   接受路由 %t   屏蔽入站 %t   使用出口 %t   出口访问本地网络 %t   发布出口 %t\n", p.DNS, p.Routes, p.Shields, p.HasExit, p.ExitLAN, p.AdvertiseExit)
		} else {
			fmt.Println("当前权限无法读取网络偏好")
		}
		return nil
	}
	oneShot := a.name == "survey" || a.name == "diagnose" || a.name == "diagnose-dns"
	if a.name == "monitor" || a.name == "probe" || oneShot {
		_, current, prefs, err := view(ctx, lc, true)
		if err != nil || !same(st, current) || p == nil || prefs == nil || !prefs.Equals(p) || current.BackendState != "Running" {
			return errCore
		}
		if oneShot {
			plan, err := surveyPlan(a, st, current, time.Now())
			if err != nil {
				return err
			}
			return startSurvey(ctx, a, plan)
		}
		if a.value != "on" {
			old, e := selected(st, a.value, false, time.Now())
			cur, ce := selected(current, a.value, false, time.Now())
			if e != nil || ce != nil || old != cur {
				return errInput
			}
		}
		return controlCollector(ctx, a, current)
	}
	if a.name == "login-key" || a.name == "login-key-window" {
		if !enroll.Eligible(st, p) {
			return errAuth
		}
		read := authinput.Read
		if a.name == "login-key-window" {
			read = authinput.Window
		}
		input, err := read(ctx)
		if err != nil {
			return err
		}
		defer clear(input)
		if fresh, err := installed(ctx, true); err != nil || fresh != pid {
			return errCore
		}
		if err := enroll.Begin(ctx, lc, st, p, input); err != nil {
			return err
		}
		fmt.Println("已提交入网请求。请在本机状态核对是否已连接或仍需设备审批。")
		return nil
	}
	if a.name == "login" {
		f, err := os.OpenFile("/dev/tty", os.O_WRONLY|unix.O_NOFOLLOW, 0)
		if err != nil {
			return errAuth
		}
		if !term.IsTerminal(int(f.Fd())) {
			if f.Close() != nil {
				return errCore
			}
			return errAuth
		}
		err = apply(ctx, lc, a, st, p, f)
		if f.Close() != nil {
			return errCore
		}
		return err
	}
	private, err := loginDestination(a.name, os.Stdout)
	if err != nil {
		return err
	}
	if err = apply(ctx, lc, a, st, p, private); err != nil {
		return err
	}
	if a.name == "path" || a.name == "path-window" {
		fmt.Println("已提交本次选路。用 tailnet-observer paths 核对实际路径和对端状态。")
		return nil
	}
	if a.name != "login-window" {
		fmt.Println("本机已接受操作，请刷新核对实际连接状态。")
	}
	return nil
}
