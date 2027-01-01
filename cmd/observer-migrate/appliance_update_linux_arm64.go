package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const bbUpdateStage = "/opt/.observer-busybox.monitor"

// These pins are supplied together by the separately verified management
// update build. The original 13-file offline tree must still match in full.
var busyBoxPrevious, busyBoxWriterPin string

func bbCheckRuntime(ctx context.Context) error {
	if busyBoxPrevious == "" && busyBoxWriterPin == "" {
		return bbCheckKit(ctx, kitDir, bbAgent, busyBoxManifest)
	}
	if !digest.MatchString(busyBoxPrevious) || !digest.MatchString(busyBoxWriterPin) ||
		bbVerifyTree(ctx, kitDir, busyBoxManifest) != nil || bbExactFile(ctx, bbAgent, 0755, busyBoxWriterPin) != nil {
		return errKit
	}
	return nil
}

func bbExactFile(ctx context.Context, path string, mode os.FileMode, want string) error {
	st, e := os.Lstat(path)
	if e != nil || !trusted(st, false) || st.Mode().Perm() != mode || !digest.MatchString(want) {
		return errKit
	}
	sum, e := fileHash(ctx, path, mode&0100 != 0)
	if e != nil || sum != want {
		return errKit
	}
	return nil
}

type bbGuardUpdate struct {
	bbMachine
	t          transaction
	next       string
	stockAgent string
}

func (u bbGuardUpdate) layout(ctx context.Context, updated bool) error {
	previous, next := bbRoot, bbUpdateStage
	if updated {
		previous, next = next, previous
	}
	return bbUpdateFiles(ctx, previous, next, busyBoxPrevious, u.stockAgent, u.next, busyBoxWriterPin)
}

func bbUpdateFiles(ctx context.Context, previous, next, oldOp, oldWriter, newOp, newWriter string) error {
	if newOp == oldOp || oldWriter == newWriter {
		return errKit
	}
	for dir, n := range map[string]int{previous: 3, next: 4} {
		if safeDir(dir, false) != nil {
			return errKit
		}
		st, err := os.Lstat(dir)
		if err != nil || st.Mode().Perm() != 0755 {
			return errKit
		}
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != n {
			return errKit
		}
		if _, err = fileHash(ctx, dir+"/BUSYBOX.md", false); err != nil {
			return errKit
		}
	}
	if bbExactFile(ctx, previous+"/observer-migrate", 0700, oldOp) != nil ||
		bbExactFile(ctx, previous+"/observer-agent-full", 0755, oldWriter) != nil ||
		bbExactFile(ctx, next+"/observer-migrate", 0700, newOp) != nil ||
		bbExactFile(ctx, next+"/observer-agent-full", 0755, newWriter) != nil {
		return errKit
	}
	doc, e := fileHash(ctx, next+"/BUSYBOX.md", false)
	sums, x := readFile(next+"/SHA256SUMS", false, 1024)
	expected := fmt.Sprintf("%s  observer-migrate\n%s  observer-agent-full\n%s  BUSYBOX.md\n", newOp, newWriter, doc)
	if e != nil || x != nil || !bytes.Equal(sums, []byte(expected)) {
		return errKit
	}
	return nil
}

func (u bbGuardUpdate) core(ctx context.Context) error {
	if ctx.Err() != nil || !u.t.valid() || u.t.Phase != committed || !bbMissing(bbSetting(u.t)) {
		return errBBUpdate
	}
	t, e := u.load()
	if e != nil || t != u.t {
		return errBBUpdate
	}
	if _, on, e := u.boot.read(t.ID); e != nil || !on {
		return errBBBoot
	}
	p, e := bbFind(ctx, bbCoreSpec(t))
	if e != nil || p.pid == 0 || p.instance != t.Invocation {
		return errConflict
	}
	return nil
}

// The transaction lock fences both watchdog generations. Never send a
// signal based on a pidfile alone or if the independent writer is running.
func (u bbGuardUpdate) pause(ctx context.Context, updated bool) error {
	if u.core(ctx) != nil || u.layout(ctx, updated) != nil {
		return errBBUpdate
	}
	if bbGuardLive(u.t) {
		p, e := bbGuardProcess(u.t)
		if e != nil || p.stop(ctx) != nil {
			return errBBGuard
		}
	} else if !updated {
		return errBBGuard
	}
	return u.quiet(ctx)
}

func (u bbGuardUpdate) quiet(ctx context.Context) error {
	if u.core(ctx) != nil {
		return errBBUpdate
	}
	p, e := bbFind(ctx, bbGuardSpec(u.t))
	if e != nil || p.pid != 0 {
		return errConflict
	}
	held, e := (journal{bbWatchDir(u.t)}).lock()
	if e != nil {
		return errBBGuard
	}
	return closeFile(held)
}

func bbExchangeDirs(a, b string) (bool, error) {
	if a == b || filepath.Dir(a) != filepath.Dir(b) || safeDir(a, false) != nil || safeDir(b, false) != nil {
		return false, errBBUpdate
	}
	if unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE) != nil {
		return false, errBBUpdate
	}
	return true, syncDir(filepath.Dir(a))
}

func (u bbGuardUpdate) exchange(ctx context.Context, updated bool) (bool, error) {
	if u.layout(ctx, updated) != nil || u.quiet(ctx) != nil {
		return false, errBBUpdate
	}
	return bbExchangeDirs(bbRoot, bbUpdateStage)
}

func (u bbGuardUpdate) resume(ctx context.Context, updated bool) error {
	if u.core(ctx) != nil || u.layout(ctx, updated) != nil {
		return errBBUpdate
	}
	if !bbGuardLive(u.t) {
		if u.quiet(ctx) != nil || bbEnsureGuard(ctx, u.t) != nil {
			return errBBGuard
		}
	}
	id, e := u.inspect(ctx, u.t)
	if e != nil || !bbMatch(u.t, id) || u.core(ctx) != nil {
		return errIdentity
	}
	return nil
}

func bbInactiveProfile(t transaction, user bbAccount) error {
	dir := bbWriters + "/" + t.ID
	if bbMissing(dir) {
		return nil
	}
	if bbWriterPath(t, user, false) != nil {
		return errBBWriter
	}
	contents, e := os.ReadDir(dir)
	if e != nil || len(contents) != 0 {
		return errBBUpdate
	}
	return nil
}

func bbUpdateMonitor(ctx context.Context, args []string, out io.Writer) (err error) {
	install := args[0] == "install-monitor-update"
	if install && !bbTTY() {
		return errBBConsole
	}
	if (install || len(args) > 1) && !bbJoinTarget(args[1:]) ||
		!digest.MatchString(busyBoxPrevious) || !digest.MatchString(busyBoxWriterPin) ||
		bbHostAt(bbUpdateStage) != nil {
		return errBBUpdate
	}
	m := bbNative(false)
	lock, e := m.lock()
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	t, e := m.load()
	if e != nil || !t.valid() || t.Phase != committed || !bbGuardLive(t) || !bbMissing(bbSetting(t)) {
		return errBBUpdate
	}
	if _, e = m.intact(ctx, t, true, true); e != nil {
		return errBBUpdate
	}
	if bbCheckKit(ctx, kitDir, bbAgent, busyBoxManifest) != nil {
		return errKit
	}
	oldAgent, e := fileHash(ctx, bbAgent, true)
	if e != nil {
		return errKit
	}
	next, e := fileHash(ctx, bbUpdateStage+"/observer-migrate", true)
	if e != nil {
		return errKit
	}
	update := bbGuardUpdate{m, t, next, oldAgent}
	if update.layout(ctx, false) != nil || update.core(ctx) != nil {
		return errBBUpdate
	}
	id, e := m.inspect(ctx, t)
	if e != nil || !bbMatch(t, id) {
		return errIdentity
	}
	user, e := bbReadAccount()
	if e != nil {
		return errBBWriter
	}
	p, e := bbFind(ctx, bbWriterSpec(t, user, ""))
	if e != nil || p.pid != 0 {
		return errConflict
	}
	if err := bbInactiveProfile(t, user); err != nil {
		return err
	}
	if len(args) == 1 {
		_, err = fmt.Fprintln(out, "Monitoring update ready. Full is committed and running. No collector is configured. No changes.")
		return err
	}
	if hash([]byte(args[3])) != id.Network || hash([]byte(args[2])) == id.Node {
		return errBBWriter
	}
	addrs, e := linuxAddresses()
	if e != nil {
		return errBBWriter
	}
	pin, e := bbSocketPin(addrs, id.Addresses, args[1])
	if e != nil {
		return errBBWriter
	}
	// Exercise the real drop of privileges and peer proof before stopping
	// the old watchdog. A probe must not leave a credential or application.
	probe := bbWriterSpec(t, user, pin)
	probe.path = bbUpdateStage + "/observer-agent-full"
	probe.args[0] = "busybox-proof"
	probe.args = append(probe.args, args[1:]...)
	probeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var result bytes.Buffer
	_, done, e := probe.startWriter(probeCtx, pin, &result)
	if e != nil {
		return errBBWriter
	}
	e = <-done
	if err := bbProofResult(result.String(), e); err != nil {
		return err
	}
	if !bbGuardLive(t) || update.core(ctx) != nil || bbInactiveProfile(t, user) != nil {
		return errBBUpdate
	}
	if !install {
		_, err = fmt.Fprintln(out, "Receiver verified by the unprivileged collector. No request, profile or service change.")
		return err
	}
	if e = bbSwitchMonitor(ctx, update); e != nil {
		return e
	}
	if _, err = fmt.Fprintln(out, "Monitoring components updated. Original VPN process verified. Requesting collector approval."); err != nil {
		return err
	}
	return m.monitor(ctx, t, append([]string{"join"}, args[1:]...), out)
}
