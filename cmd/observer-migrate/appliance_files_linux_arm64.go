package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
	"golang.org/x/sys/unix"
)

var (
	errHost = errBBPlatform
	errBusy = errors.New("another local operation holds the BusyBox migration lock")
	// Bound at build time to the exact 13-file offline kit.
	busyBoxManifest string
)

const (
	// Reviewed rcS/rcK pair and launcher. Other firmware must be reviewed
	// separately, even when the name of the service appears identical.
	bbSHash      = "bd9e475783e809d5b4b0295a80cfeb9a20f210611f089035abaafb1e2979f3db"
	bbKHash      = "29f26aa195e47ceaf9b505961f47227675127ce9837ff1b0139a5b49ba43e266"
	bbScriptHash = "e4380dc11aebcf3d34e2b6ab02365b6e50a52622fba7eb05c0fd59efad213330"
)

func bbMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func bbPrivateDir(path string) error {
	if safeDir(filepath.Dir(path), false) != nil {
		return errFile
	}
	if os.Mkdir(path, 0700) != nil || safeDir(path, true) != nil || syncDir(filepath.Dir(path)) != nil {
		return errFile
	}
	return nil
}

func bbPrivateWrite(path string, data []byte) error {
	if safeDir(filepath.Dir(path), true) != nil || len(data) == 0 {
		return errFile
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if err != nil || writeSync(f, data) != nil || syncDir(filepath.Dir(path)) != nil {
		return errFile
	}
	got, err := readFile(path, true, int64(len(data)))
	defer clear(got)
	if err != nil || !bytes.Equal(got, data) {
		return errFile
	}
	return nil
}

func bbAtomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if safeDir(dir, true) != nil || len(data) == 0 {
		return errFile
	}
	if !bbMissing(path) {
		old, e := regular(path, true, 4096)
		if e != nil || closeFile(old) != nil {
			return errFile
		}
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil || writeSync(f, data) != nil || os.Rename(f.Name(), path) != nil || syncDir(dir) != nil {
		return errFile
	}
	return nil
}

func bbVerifyTree(ctx context.Context, kit, manifest string) error {
	if !digest.MatchString(manifest) || safeDir(kit, true) != nil {
		return errKit
	}
	b, err := readFile(kit+"/"+busyboxfull.Manifest, false, 4096)
	if err != nil || hash(b) != manifest {
		return errKit
	}
	tree, err := os.OpenRoot(kit)
	if err != nil {
		return errKit
	}
	err = busyboxfull.Verify(ctx, tree.FS(), func(name string, info fs.FileInfo) bool {
		return trusted(info, info.IsDir()) && (!strings.HasPrefix(name, "bin/") || info.Mode().Perm() == 0700)
	})
	if tree.Close() != nil || err != nil {
		return errKit
	}
	return nil
}

func bbCheckKit(ctx context.Context, kit, agentPath, manifest string) error {
	if bbVerifyTree(ctx, kit, manifest) != nil {
		return errKit
	}
	b, err := readFile(kit+"/"+busyboxfull.Manifest, false, 4096)
	if err != nil || hash(b) != manifest {
		return errKit
	}
	agentHash, err := fileHash(ctx, agentPath, true)
	st, statErr := os.Lstat(agentPath)
	if err != nil || statErr != nil || st.Mode().Perm() != 0755 || !bytes.Contains(b, []byte(agentHash+"  bin/observer-agent-full\n")) {
		return errKit
	}
	return nil
}

type bbBoot struct{ dir, operator string }

func (b bbBoot) active() string           { return filepath.Join(b.dir, bbService) }
func (b bbBoot) reserve(id string) string { return filepath.Join(b.dir, ".observer-s98-"+id) }

func bbReadLink(path string) (string, error) {
	if safeDir(filepath.Dir(path), false) != nil {
		return "", errBBBoot
	}
	st, e := os.Lstat(path)
	if e != nil || st.Mode()&fs.ModeSymlink == 0 {
		return "", errBBBoot
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != 0 || s.Gid != 0 || s.Nlink != 1 {
		return "", errBBBoot
	}
	target, e := os.Readlink(path)
	if e != nil {
		return "", errBBBoot
	}
	return target, nil
}

// After exchange the original link still exists by inode. Neither an
// unexpected boot entry nor a stale staging name is ever overwritten.
func (b bbBoot) read(id string) (stock string, switched bool, err error) {
	link, e := bbReadLink(b.active())
	if e != nil {
		return "", false, e
	}
	if id == "" {
		if !bbStockTarget(link) {
			return "", false, errBBBoot
		}
		return link, false, nil
	}
	if !runID.MatchString(id) {
		return "", false, errBBBoot
	}
	if bbMissing(b.reserve(id)) && bbStockTarget(link) {
		return link, false, nil
	}
	other, e := bbReadLink(b.reserve(id))
	if e != nil {
		return "", false, e
	}
	if bbStockTarget(link) && other == b.operator {
		return link, false, nil
	}
	if link == b.operator && bbStockTarget(other) {
		return other, true, nil
	}
	return "", false, errBBBoot
}

func (b bbBoot) exchange(id, stock string, enable bool) error {
	if !runID.MatchString(id) || !bbStockTarget(stock) {
		return errBBBoot
	}
	got, on, err := b.read(id)
	if err != nil || got != stock {
		return errBBBoot
	}
	if on == enable {
		return syncDir(b.dir)
	}
	other := b.reserve(id)
	if enable && bbMissing(other) {
		if os.Symlink(b.operator, other) != nil || syncDir(b.dir) != nil {
			return errBBBoot
		}
	}
	if got, on, err = b.read(id); err != nil || got != stock || on == enable {
		return errBBBoot
	}
	if unix.Renameat2(unix.AT_FDCWD, b.active(), unix.AT_FDCWD, other, unix.RENAME_EXCHANGE) != nil || syncDir(b.dir) != nil {
		return errBBBoot
	}
	if got, on, err = b.read(id); err != nil || got != stock || on != enable {
		return errBBBoot
	}
	return nil
}

func bbBootPolicy(ctx context.Context) error {
	for file, want := range map[string]string{"rcS": bbSHash, "rcK": bbKHash, "tailscale": bbScriptHash} {
		got, err := fileHash(ctx, bbInit+"/"+file, true)
		if err != nil || got != want {
			return errBBBoot
		}
	}
	entries, err := os.ReadDir(bbInit)
	if err != nil {
		return errBBBoot
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == bbService || !strings.HasPrefix(name, "S") || len(name) < 3 {
			continue
		}
		target, e := filepath.EvalSymlinks(bbInit + "/" + name)
		if e != nil || target == bbInit+"/tailscale" || target == bbOperator || strings.Contains(strings.ToLower(name), "tailscale") {
			return errBBBoot
		}
	}
	local, err := readFile("/etc/rc.local", false, configLimit)
	defer clear(local)
	if err != nil || bytes.Contains(bytes.ToLower(local), []byte("tailscale")) || bytes.Contains(local, []byte(bbOperator)) {
		return errBBBoot
	}
	const nvram = "/usr/bin/nvram"
	if _, err = fileHash(ctx, nvram, true); err != nil {
		return errBBBoot
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, nvram, "get", "sys.service."+bbService)
	c.Env = bbEnv()
	out, e := c.Output()
	if e != nil || ctx.Err() != nil {
		return errBBBoot
	}
	switch strings.TrimSpace(string(out)) {
	case "yes", "":
		return nil
	}
	return errBBBoot
}

func bbOriginal(ctx context.Context, stock string) (snapshot, error) {
	var b snapshot
	if !bbStockTarget(stock) || persistentDir(oldDir) != nil {
		return b, errChanged
	}
	raw, err := readFile(oldState, true, stateLimit)
	if err != nil || !fileStore(raw) {
		clear(raw)
		return b, errFormat
	}
	b.state = raw
	b.unit, err = readFile(bbInit+"/tailscale", false, configLimit)
	if err != nil || hash(b.unit) != bbScriptHash {
		b.clear()
		return snapshot{}, errBBBoot
	}
	d, e1 := fileHash(ctx, bbStock, true)
	c, e2 := fileHash(ctx, "/usr/local/bin/tailscale", true)
	if e1 != nil || e2 != nil {
		b.clear()
		return snapshot{}, errFile
	}
	b.defaults = []byte(stock)
	b.installation = hash([]byte(d + c + hash(b.defaults) + hash(b.unit) + bbSHash + bbKHash))
	return b, nil
}

func bbBackupName(stopped bool) string {
	if stopped {
		return "stopped"
	}
	return "before"
}

func bbPersist(ctx context.Context, dir string, b snapshot) error {
	if ctx.Err() != nil || !fileStore(b.state) || !bbStockTarget(string(b.defaults)) || len(b.unit) == 0 || bbPrivateDir(dir) != nil {
		return errBackup
	}
	for _, item := range []struct {
		name string
		data []byte
	}{{"tailscaled.state", b.state}, {"S98tailscale.target", b.defaults}, {"tailscale.init", b.unit}} {
		if ctx.Err() != nil || bbPrivateWrite(filepath.Join(dir, item.name), item.data) != nil {
			return errBackup
		}
	}
	return syncDir(dir)
}

func bbLoadSnapshot(ctx context.Context, dir, want string) (snapshot, error) {
	var b snapshot
	if !digest.MatchString(want) || safeDir(dir, true) != nil || safeDir(filepath.Dir(dir), true) != nil {
		return b, errBackup
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 3 {
		return b, errBackup
	}
	for _, item := range []struct {
		name  string
		data  *[]byte
		limit int64
	}{
		{"tailscaled.state", &b.state, stateLimit}, {"S98tailscale.target", &b.defaults, 128}, {"tailscale.init", &b.unit, configLimit},
	} {
		*item.data, err = readFile(filepath.Join(dir, item.name), true, item.limit)
		if err != nil || ctx.Err() != nil {
			b.clear()
			return snapshot{}, errBackup
		}
	}
	if b.sum() != want || !fileStore(b.state) || !bbStockTarget(string(b.defaults)) {
		b.clear()
		return snapshot{}, errBackup
	}
	return b, nil
}

func bbBackups(ctx context.Context, root string, t transaction) (string, error) {
	if !t.valid() || safeDir(root, true) != nil {
		return "", errBackup
	}
	before, err := bbLoadSnapshot(ctx, filepath.Join(root, t.ID, "before"), t.Before)
	if err != nil {
		return "", errBackup
	}
	defer before.clear()
	if t.Stopped != "" {
		stopped, e := bbLoadSnapshot(ctx, filepath.Join(root, t.ID, "stopped"), t.Stopped)
		defer stopped.clear()
		if e != nil || !bytes.Equal(before.defaults, stopped.defaults) || !bytes.Equal(before.unit, stopped.unit) {
			return "", errBackup
		}
	}
	return string(before.defaults), nil
}
