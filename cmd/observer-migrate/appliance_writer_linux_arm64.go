package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const bbRuntime = "/run/observer-busybox"

func bbReadAccount() (bbAccount, error) {
	passwd, e := readFile("/etc/passwd", false, configLimit)
	defer clear(passwd)
	if e != nil {
		return bbAccount{}, errBBWriter
	}
	group, e := readFile("/etc/group", false, configLimit)
	defer clear(group)
	if e != nil {
		return bbAccount{}, errBBWriter
	}
	return bbAccountFor(passwd, group)
}

func bbWriterPath(t transaction, u bbAccount, create bool) error {
	if !runID.MatchString(t.ID) || u.uid == 0 || u.gid == 0 {
		return errBBWriter
	}
	if create && bbMissing(bbWriters) {
		if safeDir(filepath.Dir(bbWriters), false) != nil || os.Mkdir(bbWriters, 0755) != nil || os.Chmod(bbWriters, 0755) != nil || syncDir(filepath.Dir(bbWriters)) != nil {
			return errBBWriter
		}
	}
	if safeDir(bbWriters, false) != nil {
		return errBBWriter
	}
	dir := filepath.Join(bbWriters, t.ID)
	if create && bbMissing(dir) {
		if os.Mkdir(dir, 0700) != nil || os.Lchown(dir, int(u.uid), int(u.gid)) != nil || syncDir(bbWriters) != nil {
			return errBBWriter
		}
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Uid != u.uid || st.Gid != u.gid || st.Mode != unix.S_IFDIR|0700 {
		return errBBWriter
	}
	return nil
}

func bbSetting(t transaction) string { return bbControl + "/" + t.ID + "/monitor.json" }

func bbWriterBinding(t transaction) (bbBinding, error) {
	if !t.valid() {
		return bbBinding{}, errInvalid
	}
	if bbMissing(bbSetting(t)) {
		return bbBinding{}, nil
	}
	data, e := readFile(bbSetting(t), true, 1024)
	if e != nil {
		return bbBinding{}, errBBWriter
	}
	return bbDecodeBinding(data, t.ID)
}

func bbSaveBinding(t transaction, b bbBinding) error {
	if t.Phase != committed || !t.valid() || !b.valid(t.ID) {
		return errBBWriter
	}
	data, e := json.Marshal(b)
	if e != nil || bbAtomicWrite(bbSetting(t), data) != nil {
		return errBBWriter
	}
	got, e := bbWriterBinding(t)
	if e != nil || got != b {
		return errBBWriter
	}
	return nil
}

func bbStopWriter(ctx context.Context, t transaction) error {
	b, e := bbWriterBinding(t)
	if e != nil {
		return e
	}
	if b.Run == "" {
		return nil
	}
	p, e := bbFind(ctx, bbWriterSpec(t, bbAccount{b.UID, b.GID}))
	if e != nil {
		return e
	}
	if p.pid != 0 {
		return p.stop(ctx)
	}
	return nil
}

func bbWriterReady(ctx context.Context, t transaction, u bbAccount) error {
	account, e := bbReadAccount()
	if e != nil || account != u || bbWriterPath(t, u, false) != nil {
		return errBBWriter
	}
	if bbCheckKit(ctx, kitDir, bbAgent, busyBoxManifest) != nil {
		return errKit
	}
	return nil
}

func (m bbMachine) monitor(ctx context.Context, t transaction, args []string, out io.Writer) error {
	if !t.valid() || t.Phase != committed || len(args) == 0 {
		return errState
	}
	b, err := bbWriterBinding(t)
	if err != nil {
		return err
	}
	if len(args) == 1 {
		switch args[0] {
		case "status":
			return bbWriterStatus(ctx, t, b, out)
		case "off":
			if b.Run != "" {
				b.Enabled = false
				if err = bbSaveBinding(t, b); err != nil {
					return err
				}
				if err = bbStopWriter(ctx, t); err != nil {
					return err
				}
			}
			_, err = fmt.Fprintln(out, "Monitoring is off. No VPN or server grant was changed.")
			return err
		case "on":
			if b.Run == "" || bbWriterReady(ctx, t, bbAccount{b.UID, b.GID}) != nil {
				return errBBWriter
			}
		default:
			return errState
		}
	} else if args[0] != "join" || !bbJoinTarget(args[1:]) {
		return errBBWriter
	}
	id, err := m.inspect(ctx, t)
	if err != nil || !bbMatch(t, id) {
		return errIdentity
	}
	if args[0] == "join" {
		target := hash([]byte(strings.Join(args[1:], "\x00")))
		if hash([]byte(args[3])) != id.Network || hash([]byte(args[2])) == id.Node || b.Run != "" && (b.Target != target || b.Enabled) {
			return errBBWriter
		}
		u, e := bbReadAccount()
		if e != nil || b.Run != "" && (b.UID != u.uid || b.GID != u.gid) {
			return errBBWriter
		}
		p, e := bbFind(ctx, bbWriterSpec(t, u))
		if e != nil || p.pid != 0 {
			return errConflict
		}
		if bbWriterPath(t, u, true) != nil || bbWriterReady(ctx, t, u) != nil {
			return errBBWriter
		}
		// full-join uses the existing anonymous proof, pins the target
		// and leaves the token in the writer UID's own private directory.
		spec := bbWriterSpec(t, u)
		spec.args[0] = "full-join"
		spec.args = append(spec.args, args[1:]...)
		joinCtx, cancel := context.WithTimeout(ctx, 55*time.Second)
		defer cancel()
		data, e := spec.command(joinCtx).Output()
		defer clear(data)
		collector, state, parseErr := bbJoinResult(data)
		if e != nil || parseErr != nil || b.Run != "" && b.Collector != collector {
			return errBBWriter
		}
		b = bbBinding{t.ID, target, collector, u.uid, u.gid, false}
		if err = bbSaveBinding(t, b); err != nil {
			return err
		}
		if _, err = fmt.Fprintln(out, "Full collector", collector, state); err != nil {
			return err
		}
	}
	b.Enabled = true
	if err = bbSaveBinding(t, b); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Monitoring enabled for this run. Match the ID and device on the paired dashboard. Use monitor status to check receipts.")
	return err
}

func bbWriterStatus(ctx context.Context, t transaction, b bbBinding, out io.Writer) error {
	if b.Run == "" {
		_, e := fmt.Fprintln(out, "Monitoring off.")
		return e
	}
	p, e := bbFind(ctx, bbWriterSpec(t, bbAccount{b.UID, b.GID}))
	if e != nil {
		return errBBWriter
	}
	if !b.Enabled {
		if p.pid > 0 {
			_, e = fmt.Fprintln(out, "Monitoring disabled. The previous writer is still running. Check again before switching services.")
			return errors.Join(errBBWriter, e)
		}
		_, e = fmt.Fprintln(out, "Monitoring off.")
		return e
	}
	state, last := "not-running", "unconfirmed"
	if p.pid > 0 {
		state = "running"
		raw, err := readFile(bbRuntime+"/receipt", true, 256)
		if err == nil {
			state, last = bbReceiptReport(raw, t.ID, p.instance, time.Now())
		}
	}
	_, e = fmt.Fprintf(out, "Full collector %s   enabled=true   state=%s   last acknowledged=%s\n", b.Collector, state, last)
	return e
}

type bbWriterLoop struct {
	instance string
	receipt  *bbReceipt
	retry    time.Time
	previous string
}

func (w *bbWriterLoop) step(ctx context.Context, t transaction, verifiedCore bool, now time.Time) error {
	if !t.valid() || t.Phase != committed {
		return errState
	}
	b, e := bbWriterBinding(t)
	if e != nil || b.Run == "" {
		return e
	}
	u := bbAccount{b.UID, b.GID}
	p, e := bbFind(ctx, bbWriterSpec(t, u))
	if e != nil {
		return e
	}
	if !b.Enabled {
		if p.pid != 0 {
			return p.stop(ctx)
		}
		return nil
	}
	if p.pid == 0 {
		if !verifiedCore || now.Before(w.retry) {
			return nil
		}
		w.retry = now.Add(30 * time.Second)
		if e = bbWriterReady(ctx, t, u); e != nil {
			return e
		}
		w.receipt = new(bbReceipt)
		p, e = bbWriterSpec(t, u).launch(ctx, w.receipt)
		if e != nil {
			return errors.Join(errBBWriter, e)
		}
		w.instance = p.instance
	}
	if p.instance != w.instance || w.receipt == nil {
		return nil
	}
	row := fmt.Sprintf("%s %s %s %d\n", t.ID, p.instance, bbReceiptState(w.receipt), w.receipt.at.Load())
	if row != w.previous {
		if e = bbAtomicWrite(bbRuntime+"/receipt", []byte(row)); e != nil {
			return e
		}
		w.previous = row
	}
	return nil
}
