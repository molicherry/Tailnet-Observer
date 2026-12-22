//go:build linux && amd64

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	errFile       = errors.New("expected a local root-owned file or directory without links or untrusted writers")
	errBackup     = errors.New("unable to make and read back a private, consistent backup")
	errJournal    = errors.New("unable to persist the private recovery journal")
	errChanged    = errors.New("original installation, startup settings or state changed, use the recovery console")
	errKit        = errors.New("kit or installed service differs from the verified manifest")
	errPersistent = errors.New("private persistent local storage required for migration and VPN state")
)

const (
	stateLimit  = 16 << 20
	configLimit = 128 << 10
	binaryLimit = 256 << 20
	journalName = "current.json"
)

func trusted(st fs.FileInfo, private bool) bool {
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != 0 || st.Mode()&(fs.ModeSymlink|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky|0022) != 0 {
		return false
	}
	if st.IsDir() {
		return !private || st.Mode().Perm() == 0700 && s.Gid == 0
	}
	return st.Mode().IsRegular() && s.Nlink == 1 && (!private || st.Mode().Perm() == 0600)
}

// Every ancestor, including the immediate directory, must already be under
// administrative control. Never resolve a user-supplied link into the store.
func safeDir(path string, private bool) error {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) {
		return errFile
	}
	for dir := path; dir != "/"; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || !trusted(st, private && dir == path) {
			return errFile
		}
	}
	return nil
}

func persistentDir(path string) error {
	var st unix.Statfs_t
	if safeDir(path, true) != nil || unix.Statfs(path, &st) != nil {
		return errPersistent
	}
	switch st.Type {
	case unix.TMPFS_MAGIC, unix.RAMFS_MAGIC, unix.NFS_SUPER_MAGIC, unix.CIFS_SUPER_MAGIC:
		return errPersistent
	}
	return nil
}

// A live control-plane session does not prove that the new client wrote its
// own state. Never accept a missing, empty, shared or public state file.
// The new daemon may choose TPM sealing. Do not try to decrypt its store.
func privateFullState(dir string) error {
	if safeDir(dir, true) != nil {
		return errPersistent
	}
	f, err := regular(filepath.Join(dir, "tailscaled.state"), true, stateLimit)
	if err != nil {
		return errPersistent
	}
	return closeFile(f)
}

func regular(path string, private bool, maxSize int64) (*os.File, error) {
	if safeDir(filepath.Dir(path), false) != nil {
		return nil, errFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errFile
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !trusted(st, private) || st.Size() <= 0 || st.Size() > maxSize {
		return nil, errors.Join(errFile, closeFile(f))
	}
	return f, nil
}

func closeFile(f *os.File) error {
	if f.Close() != nil {
		return errFile
	}
	return nil
}

func readFile(path string, private bool, limit int64) ([]byte, error) {
	f, err := regular(path, private, limit)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if closeFile(f) != nil || err != nil || len(b) == 0 || int64(len(b)) > limit {
		clear(b)
		return nil, errFile
	}
	return b, nil
}

func fileHash(ctx context.Context, path string, executable bool) (string, error) {
	f, err := regular(path, false, binaryLimit)
	if err != nil {
		return "", err
	}
	st, err := f.Stat()
	if err != nil || executable && st.Mode().Perm()&0100 == 0 {
		return "", errors.Join(errFile, closeFile(f))
	}
	h := sha256.New()
	buf := make([]byte, 128<<10)
	defer clear(buf)
	var n int64
	for ctx.Err() == nil && n <= binaryLimit {
		count, e := f.Read(buf)
		h.Write(buf[:count])
		n += int64(count)
		if e != nil {
			if e != io.EOF {
				err = errFile
			}
			break
		}
	}
	if closeFile(f) != nil || err != nil || n != st.Size() || ctx.Err() != nil {
		return "", errFile
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return errFile
	}
	err = dir.Sync()
	if closeFile(dir) != nil || err != nil {
		return errFile
	}
	return nil
}

func writeSync(f *os.File, b []byte) error {
	if _, err := f.Write(b); err != nil || f.Sync() != nil {
		return errors.Join(errFile, closeFile(f))
	}
	return closeFile(f)
}

type journal struct{ dir string }

func (j journal) lock() (*os.File, error) {
	if safeDir(j.dir, true) != nil {
		return nil, errHost
	}
	dir, err := os.OpenFile(j.dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errHost
	}
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		closeErr := closeFile(dir)
		if errors.Is(err, unix.EWOULDBLOCK) && closeErr == nil {
			return nil, errBusy
		}
		return nil, errors.Join(errHost, closeErr)
	}
	return dir, nil
}

func (j journal) load() (transaction, error) {
	path := filepath.Join(j.dir, journalName)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return transaction{}, nil
	}
	raw, err := readFile(path, true, 8192)
	if err != nil {
		return transaction{}, errInvalid
	}
	return decodeJournal(raw)
}

func (j journal) save(t transaction) error {
	if !t.valid() || safeDir(j.dir, true) != nil {
		return errInvalid
	}
	data, err := json.Marshal(t)
	if err != nil {
		return errJournal
	}
	f, err := os.CreateTemp(j.dir, ".pending-")
	if err != nil {
		return errJournal
	}
	if writeSync(f, data) != nil || os.Rename(f.Name(), filepath.Join(j.dir, journalName)) != nil {
		// Leave a failed, root-only temporary file for local investigation.
		return errJournal
	}
	if syncDir(j.dir) != nil {
		return errJournal
	}
	return nil
}

// Only the registered state file and the two standard startup inputs are
// backed up. Do not traverse Taildrop, log, certificate or unrelated paths.
type snapshot struct {
	state, defaults, unit []byte
	port, installation    string
}

func (b *snapshot) clear() {
	clear(b.state)
	clear(b.defaults)
	clear(b.unit)
}

func (b snapshot) sum() string {
	return hash([]byte(hash(b.state) + hash(b.defaults) + hash(b.unit)))
}

func originalFiles(ctx context.Context) (snapshot, error) {
	var b snapshot
	if safeDir(oldDir, true) != nil {
		return b, errFile
	}
	var err error
	b.state, err = readFile(oldState, true, stateLimit)
	if err != nil || !fileStore(b.state) {
		b.clear()
		return snapshot{}, errFormat
	}
	b.defaults, err = readFile(defaults, false, configLimit)
	if err == nil {
		b.port, err = defaultPort(b.defaults)
	}
	if err == nil {
		b.unit, err = readFile(vendorUnit, false, configLimit)
	}
	binary, binErr := fileHash(ctx, oldBinary, true)
	if err != nil || binErr != nil || !stockUnit(b.unit) {
		b.clear()
		return snapshot{}, errCustom
	}
	b.installation = hash([]byte(binary + hash(b.defaults) + hash(b.unit)))
	return b, nil
}

func (b snapshot) persist(ctx context.Context, dir string) error {
	if os.Mkdir(dir, 0700) != nil || safeDir(dir, true) != nil {
		return errBackup
	}
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"tailscaled.state", b.state}, {"defaults", b.defaults}, {original, b.unit},
	} {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, item.name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
		if err != nil || writeSync(f, item.data) != nil {
			return errBackup
		}
		got, err := readFile(path, true, stateLimit)
		ok := err == nil && bytes.Equal(got, item.data)
		clear(got)
		if !ok {
			return errBackup
		}
	}
	if syncDir(dir) != nil || syncDir(filepath.Dir(dir)) != nil {
		return errBackup
	}
	return nil
}

func (j journal) backup(ctx context.Context, t transaction, stopped bool) (string, error) {
	if !runID.MatchString(t.ID) || safeDir(j.dir, true) != nil {
		return "", errBackup
	}
	dir := filepath.Join(j.dir, t.ID)
	label := "before"
	if stopped {
		label = "stopped"
	} else if os.Mkdir(dir, 0700) != nil || syncDir(j.dir) != nil {
		return "", errBackup
	}
	if safeDir(dir, true) != nil {
		return "", errBackup
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return "", err
	}
	defer b.clear()
	if b.installation != t.Original.Installation {
		return "", errChanged
	}
	if err = b.persist(ctx, filepath.Join(dir, label)); err != nil {
		return "", err
	}
	again, err := originalFiles(ctx)
	if err != nil {
		return "", err
	}
	defer again.clear()
	if b.sum() != again.sum() || b.installation != again.installation {
		return "", errBackup
	}
	return b.sum(), nil
}

func (j journal) verifyBackups(ctx context.Context, t transaction) error {
	if !t.valid() || safeDir(j.dir, true) != nil {
		return errBackup
	}
	for _, backup := range []struct{ name, sum string }{{"before", t.Before}, {"stopped", t.Stopped}} {
		dir := filepath.Join(j.dir, t.ID, backup.name)
		if safeDir(dir, true) != nil || safeDir(filepath.Dir(dir), true) != nil {
			return errBackup
		}
		var sums string
		for _, file := range []string{"tailscaled.state", "defaults", original} {
			if err := ctx.Err(); err != nil {
				return err
			}
			b, err := readFile(filepath.Join(dir, file), true, stateLimit)
			if err != nil {
				return errBackup
			}
			sums += hash(b)
			clear(b)
		}
		if hash([]byte(sums)) != backup.sum {
			return errBackup
		}
	}
	return nil
}

func checkKit(ctx context.Context) error {
	raw, err := readFile(kitDir+"/SHA256SUMS", false, configLimit)
	if err != nil {
		return errKit
	}
	expected := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		sum, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		if !ok || !digest.MatchString(sum) || !fs.ValidPath(name) || expected[name] != "" {
			return errKit
		}
		expected[name] = sum
	}
	for _, name := range []string{"bin/observer-migrate", "bin/tailscale", "bin/tailscaled", "bin/observer-agent-full", "bin/tailnet-observer", "preflight.sh",
		"systemd/" + agent, "systemd/" + core, "systemd/" + guard, "systemd/" + timer} {
		unit, systemd := strings.CutPrefix(name, "systemd/")
		sum, err := fileHash(ctx, kitDir+"/"+name, !systemd)
		if err != nil || sum != expected[name] {
			return errKit
		}
		if systemd {
			got, err := fileHash(ctx, unitsDir+unit, false)
			if err != nil || got != sum {
				return errKit
			}
		}
	}
	return nil
}
