package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/sessionecho"
	"github.com/molicherry/Tailnet-Observer/internal/linuxpaths"
	"golang.org/x/sys/unix"
	"tailscale.com/ipn/ipnstate"
)

var (
	errProbe  = errors.New("请核对采集状态和对端。回显限单个在线 IPv4 设备，不能选择接收端。已有选择请先关闭")
	errSwitch = errors.New("采集服务或回显状态未确认，请检查本机状态。不会调整 VPN")
)

func probeDisplay(ctx context.Context, st *ipnstate.Status) string {
	record, e := sessionecho.Read(ctx)
	if e != nil {
		return "unknown"
	}
	if record == "" {
		return "off"
	}
	if st == nil || st.CurrentTailnet == nil || st.Self == nil {
		return "unresolved"
	}
	boot := sessionecho.Boot(ctx)
	for _, p := range st.Peer {
		if p != nil && sessionecho.MatchesDevice(record, boot, string(st.CurrentTailnet.StableID), string(st.Self.ID), string(p.ID)) {
			if ip, ok := tailIP(peer(p, time.Now()).IP); ok && ip.Is4() {
				return ip.String()
			}
		}
	}
	return "unresolved"
}

// The session selection is a regular file owned by root, published
// without replacement. Publishing is independent of the private profile.
func publish(ctx context.Context, dir, path, record string) (err error) {
	if !sessionecho.Valid(record) || ctx.Err() != nil || !trusted(dir, true) {
		return errProbe
	}
	f, e := os.CreateTemp(dir, ".observer-echo-")
	if e != nil {
		return errProbe
	}
	_, e = f.WriteString(record)
	if e == nil {
		e = f.Chmod(0644)
	}
	if f.Close() == nil && e == nil && ctx.Err() == nil &&
		unix.Renameat2(unix.AT_FDCWD, f.Name(), unix.AT_FDCWD, path, unix.RENAME_NOREPLACE) == nil {
		return nil
	}
	if os.Remove(f.Name()) != nil {
		return errSwitch
	}
	return errProbe
}

func unselect(ctx context.Context, record string) error {
	if !trusted("/run", true) {
		return errSwitch
	}
	current, e := sessionecho.Read(ctx)
	if e != nil || current != record || ctx.Err() != nil {
		return errSwitch
	}
	if record != "" && os.Remove(sessionecho.Path) != nil {
		return errSwitch
	}
	return nil
}

func controlCollector(ctx context.Context, a action, st *ipnstate.Status) (err error) {
	// Serialize only this client's actions, never lock the live VPN or
	// the writer's outbox. All operations remain independently verified.
	f, e := os.Open(root + "/bin/tailnet-observer")
	if e != nil {
		return errCore
	}
	defer func() {
		if f.Close() != nil {
			err = errCore
		}
	}()
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return errSwitch
	}
	record, e := sessionecho.Read(ctx)
	if a.name == "monitor" {
		if a.value != "off" && (e != nil || record != "") {
			return errProbe
		}
		notice, err := monitor(ctx, a.value, st)
		if err != nil {
			return err
		}
		if a.value == "off" && (e != nil || unselect(ctx, record) != nil) {
			return errSwitch
		}
		fmt.Println(notice)
		return nil
	}
	if a.name != "probe" || e != nil || !trusted("/run", true) || !checked(ctx, "bin/observer-agent-full") {
		return errSwitch
	}
	u, e := service(ctx, agent)
	if e != nil {
		return errSwitch
	}
	if a.value == "off" {
		if record == "" {
			fmt.Println("当前未选择回显设备")
			return nil
		}
		if unselect(ctx, record) != nil {
			return errSwitch
		}
	} else {
		if u.state != "active" || record != "" || st == nil || st.CurrentTailnet == nil || st.Self == nil {
			return errProbe
		}
		id, e := selected(st, a.value, false, time.Now())
		if e != nil {
			return errProbe
		}
		// An unprivileged helper receives public local routing parameters
		// only. It independently checks the exact Full profile and peer.
		result, e := run(ctx, linuxpaths.Runuser(), "-u", "observer-full", "--", root+"/bin/observer-agent-full", "full-check", writer, "--session-echo", string(id))
		if e != nil || !sessionecho.MatchesDevice(result, sessionecho.Boot(ctx), string(st.CurrentTailnet.StableID), string(st.Self.ID), string(id)) {
			return errProbe
		}
		if publish(ctx, "/run", sessionecho.Path, result) != nil {
			return errProbe
		}
		record = result
	}
	if u.state == "active" {
		_, restartErr := system(ctx, "try-restart", agent)
		fresh, e := service(ctx, agent)
		if restartErr != nil || e != nil || fresh.state != "active" || fresh.pid == u.pid {
			if a.value != "off" {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				defer cancel()
				return errors.Join(errSwitch, unselect(cleanup, record))
			}
			return errSwitch
		}
	}
	if a.value == "off" {
		fmt.Println("已关闭本次设备回显，采集保持被动模式")
	} else {
		fmt.Println("已选择回显设备。实际发包须获批并收到私网上报回执，请在面板核对样本")
	}
	return nil
}
