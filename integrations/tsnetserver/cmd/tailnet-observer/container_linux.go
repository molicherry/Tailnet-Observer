//go:build observer_container && !android

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/authinput"
	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"golang.org/x/sys/unix"
	"tailscale.com/feature/buildfeatures"
)

// The Docker-only entry point cannot call systemd, change a profile, or
// control another service. It is not selected by the presence of a file
// or an environment variable on a native Linux installation.
func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Tailnet Observer", buildversion.Current)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "help" {
		fmt.Println("docker compose exec core tailnet-observer login-key")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	live, cancel := context.WithTimeout(ctx, 150*time.Second)
	err := containerLogin(live, os.Args[1:])
	cancel()
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法提交入网请求。请在尚未登录的 core 容器中使用交互终端。")
		os.Exit(1)
	}
	fmt.Println("已提交入网请求。请用 docker compose exec core tailscale status 核对连接状态。")
}

func containerLogin(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] != "login-key" || buildfeatures.HasLogTail || os.Geteuid() != 0 || os.Getuid() != 0 ||
		unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil {
		return errAuth
	}
	client := localClient(containerDial)
	_, st, p, e := view(ctx, client, true)
	if e != nil || !enroll.Eligible(st, p) {
		return errAuth
	}
	input, err := authinput.Read(ctx)
	if err != nil {
		return errAuth
	}
	defer clear(input)
	return enroll.Begin(ctx, client, st, p, input)
}

const containerDaemon = "/usr/local/bin/tailscaled"

func coreCommand(parent string, argv []byte) bool {
	switch strings.TrimSpace(parent) {
	case "docker-init", "tini", "catatonit":
	default:
		return false
	}
	return bytes.Equal(argv, []byte(containerDaemon+"\x00--tun=tailscale0\x00--statedir=/var/lib/observer-tailscaled\x00--socket="+socket+"\x00--port=0\x00"))
}

// Verify the socket and executable on every request, including /start.
// Sharing only the socket without the core PID namespace cannot qualify.
func containerDial(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" || address != "local-tailscaled.sock:80" || !trusted(filepath.Dir(socket), true) ||
		!trusted(containerDaemon, false) || !trusted("/usr/local/bin/tailnet-observer", false) {
		return nil, errCore
	}
	var st unix.Stat_t
	if unix.Lstat(socket, &st) != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return nil, errCore
	}
	c, e := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	if e != nil {
		return nil, errCore
	}
	fail := func() (net.Conn, error) { return nil, errors.Join(errCore, c.Close()) }
	rc, e := c.(*net.UnixConn).SyscallConn()
	if e != nil {
		return fail()
	}
	var p *unix.Ucred
	var sockErr error
	if rc.Control(func(fd uintptr) {
		p, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}) != nil || sockErr != nil || p == nil || p.Pid <= 1 || p.Uid != 0 {
		return fail()
	}
	proc := "/proc/" + strconv.Itoa(int(p.Pid))
	for path, want := range map[string]string{proc + "/exe": containerDaemon, "/proc/self/exe": "/usr/local/bin/tailnet-observer"} {
		live, e := os.Stat(path)
		expected, other := os.Stat(want)
		if e != nil || other != nil || !os.SameFile(live, expected) {
			return fail()
		}
	}
	parent, e := os.ReadFile("/proc/1/comm")
	argv, other := os.ReadFile(proc + "/cmdline")
	defer clear(argv)
	if e != nil || other != nil || !coreCommand(string(parent), argv) || ctx.Err() != nil {
		return fail()
	}
	return c, nil
}
