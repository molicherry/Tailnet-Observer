package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/linuxpaths"
	"golang.org/x/sys/unix"
	"tailscale.com/ipn/ipnstate"
)

const (
	root   = "/opt/observer-full"
	socket = "/run/tailscale/tailscaled.sock"
	core   = "observer-tailscaled.service"
	agent  = "observer-agent-full.service"
	writer = "/var/lib/observer-agent-full"
)

func trusted(path string, dir bool) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for path != "/" {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&(os.ModeSymlink|os.ModeSetuid|os.ModeSetgid|0022) != 0 {
			return false
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 || dir && !info.IsDir() || !dir && (!info.Mode().IsRegular() || stat.Nlink != 1) {
			return false
		}
		path, dir = filepath.Dir(path), true
	}
	return true
}

func checked(ctx context.Context, name string) bool {
	file, manifest := root+"/"+name, root+"/SHA256SUMS"
	if !trusted(file, false) || !trusted(manifest, false) {
		return false
	}
	data, err := os.ReadFile(manifest)
	if err != nil || len(data) > 128<<10 {
		return false
	}
	want := ""
	for line := range strings.Lines(string(data)) {
		sum, n, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		if !ok || len(sum) != 64 {
			return false
		}
		if n == name {
			if want != "" {
				return false
			}
			want = sum
		}
	}
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	h := sha256.New()
	buf := make([]byte, 64<<10)
	total := 0
	for ctx.Err() == nil && total <= 256<<20 {
		var n int
		n, err = f.Read(buf)
		if n > 0 {
			if _, e := h.Write(buf[:n]); e != nil {
				err = e
				break
			}
		}
		total += n
		if err != nil {
			break
		}
	}
	return f.Close() == nil && err == io.EOF && total > 0 && total <= 256<<20 && ctx.Err() == nil && hex.EncodeToString(h.Sum(nil)) == want
}

type result struct{ bytes.Buffer }

func (r *result) Write(data []byte) (int, error) {
	if len(data)+r.Len() > 8192 {
		return 0, errCore
	}
	return r.Buffer.Write(data)
}
func run(ctx context.Context, bin string, args ...string) (string, error) {
	return runWithInput(ctx, nil, bin, args...)
}
func runWithInput(ctx context.Context, input *os.File, bin string, args ...string) (string, error) {
	child := exec.CommandContext(ctx, bin, args...)
	if input != nil {
		child.Stdin = input
	}
	child.Dir = "/"
	child.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER=cat"}
	child.WaitDelay = time.Second
	var out result
	child.Stdout = &out
	if err := child.Run(); err != nil {
		return "", errCore
	}
	return strings.TrimSpace(out.String()), nil
}
func system(ctx context.Context, args ...string) (string, error) {
	return run(ctx, linuxpaths.Systemctl(), append([]string{"--system", "--no-pager", "--no-ask-password"}, args...)...)
}

type unit struct {
	state  string
	pid    int
	status string
}

func parseUnit(name, raw string) (unit, error) {
	f := map[string]string{}
	for _, row := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(row, "=")
		if _, exists := f[k]; !ok || exists {
			return unit{}, errCore
		}
		f[k] = v
	}
	p, err := strconv.Atoi(f["MainPID"])
	drop, found := f["DropInPaths"]
	if err != nil || p < 0 || f["LoadState"] != "loaded" || f["FragmentPath"] != "/etc/systemd/system/"+name || !found || drop != "" || f["NeedDaemonReload"] != "no" {
		return unit{}, errCore
	}
	switch f["ActiveState"] {
	case "active":
		if p < 2 {
			return unit{}, errCore
		}
	case "inactive", "failed":
		if p != 0 {
			return unit{}, errCore
		}
	default:
		return unit{}, errCore
	}
	return unit{state: f["ActiveState"], pid: p, status: f["StatusText"]}, nil
}
func service(ctx context.Context, name string) (unit, error) {
	if name != agent && name != core || !checked(ctx, "systemd/"+name) || !trusted("/etc/systemd/system/"+name, false) {
		return unit{}, errCore
	}
	a, e1 := os.ReadFile(root + "/systemd/" + name)
	b, e2 := os.ReadFile("/etc/systemd/system/" + name)
	if e1 != nil || e2 != nil || !bytes.Equal(a, b) {
		return unit{}, errCore
	}
	properties := "--property=ActiveState,MainPID,LoadState,NeedDaemonReload,FragmentPath,DropInPaths"
	if name == agent {
		properties += ",StatusText"
	}
	raw, e := system(ctx, "show", "--all", properties, name)
	if e != nil {
		return unit{}, e
	}
	return parseUnit(name, raw)
}
func installed(ctx context.Context, writable bool) (int, error) {
	u, e := service(ctx, core)
	if e != nil || u.state != "active" || !trusted(root+"/bin/tailscaled", false) || !trusted(filepath.Dir(socket), true) {
		return 0, errCore
	}
	if writable {
		live, err := os.Stat("/proc/" + strconv.Itoa(u.pid) + "/exe")
		info, other := os.Stat(root + "/bin/tailscaled")
		if err != nil || other != nil || !os.SameFile(live, info) || !checked(ctx, "bin/tailscaled") {
			return 0, errCore
		}
		// Never let a desktop session mutate an unconfirmed trial.
		if !confirmed(ctx) {
			return 0, errTrial
		}
	}
	return u.pid, nil
}

var errTrial = errors.New("迁移仍未确认或记录不可核对。请先用独立控制台完成迁移或回退")

func confirmed(ctx context.Context) bool {
	// Migration and in-place update have separate, root-only journals.
	// A clean installation may have only the latter.
	if _, err := os.Lstat("/opt/observer-full-updates"); !errors.Is(err, os.ErrNotExist) {
		if err != nil || !checked(ctx, "bin/observer-migrate") {
			return false
		}
		reply, err := run(ctx, root+"/bin/observer-migrate", "update-idle")
		if err != nil || strings.TrimSpace(reply) != "idle" {
			return false
		}
	}
	const dir = "/var/lib/observer-migrate"
	if _, e := os.Lstat(dir); errors.Is(e, os.ErrNotExist) {
		_, old := os.Lstat("/var/lib/tailscale")
		return errors.Is(old, os.ErrNotExist)
	}
	if !checked(ctx, "bin/observer-migrate") {
		return false
	}
	status, e := run(ctx, root+"/bin/observer-migrate", "status")
	return e == nil && strings.HasPrefix(status, "Run ") && strings.Contains(status, "  phase=committed  ")
}
func dial(pid int) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, n, a string) (net.Conn, error) {
		if n != "tcp" || a != "local-tailscaled.sock:80" || pid < 2 {
			return nil, errCore
		}
		c, e := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if e != nil {
			return nil, errCore
		}
		raw, e := c.(*net.UnixConn).SyscallConn()
		var peer *unix.Ucred
		var inner error
		if e == nil {
			e = raw.Control(func(fd uintptr) { peer, inner = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
		}
		if e != nil || inner != nil || peer == nil || peer.Uid != 0 || int(peer.Pid) != pid {
			return nil, errors.Join(errCore, c.Close())
		}
		return c, nil
	}
}

func enrollment(st *ipnstate.Status, address string, now time.Time) ([]string, error) {
	id, err := selected(st, address, false, now)
	if err != nil || st.CurrentTailnet == nil || !ingest.ValidID(string(st.CurrentTailnet.StableID)) {
		return nil, errJoin
	}
	dst, _ := netip.ParseAddr(address)
	for _, local := range st.TailscaleIPs {
		if _, ok := tailIP(local.String()); ok && local.BitLen() == dst.BitLen() {
			return []string{"-u", "observer-full", "--", root + "/bin/observer-agent-full", "full-join", writer, address, string(id), string(st.CurrentTailnet.StableID)}, nil
		}
	}
	return nil, errJoin
}
func monitor(ctx context.Context, value string, st *ipnstate.Status) (string, error) {
	u, err := service(ctx, agent)
	if err != nil || !checked(ctx, "bin/observer-agent-full") {
		return "", errJoin
	}
	want, verb, notice := "active", "start", "采集进程已启动。请在面板核对审批结果和首报"
	switch value {
	case "off":
		want, verb, notice = "inactive", "stop", "采集已停，现有注册和 VPN 仍保留"
	case "on":
	default:
		if u.state == "active" {
			return "", errors.New("采集进程已在运行。若要核对已有注册，请先停止采集")
		}
		args, err := enrollment(st, value, time.Now())
		if err != nil {
			return "", errJoin
		}
		output, e := run(ctx, linuxpaths.Runuser(), args...)
		first, _, _ := strings.Cut(output, "\n")
		fields := strings.Fields(first)
		if e != nil || len(fields) != 3 || fields[0] != "Collector" || !ingest.FullCollector(fields[1]) || fields[2] != "pending" && fields[2] != "active" {
			return "", errJoin
		}
		if fields[2] == "pending" {
			notice = "请在管理面板核对本机与申请 " + fields[1] + "，批准后采集进程会自动开始上报"
		}
	}
	if _, err = system(ctx, verb, agent); err != nil {
		return "", errJoin
	}
	fresh, err := service(ctx, agent)
	if err != nil || fresh.state != want {
		return "", errJoin
	}
	return notice, nil
}
