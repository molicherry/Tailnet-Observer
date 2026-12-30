//go:build linux && amd64

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
	"golang.org/x/sys/unix"
)

const (
	updatesDir    = "/opt/observer-full-updates"
	currentUpdate = updatesDir + "/active"
	updateUnit    = "observer-full-update@"
	updateTool    = "bin/observer-migrate"
	updateService = `[Unit]
Description=Recover unconfirmed Tailnet Observer Full update %i
After=local-fs.target
RequiresMountsFor=/opt/observer-full /opt/observer-full-updates /var/lib/observer-tailscaled

[Service]
Type=oneshot
ExecStart=/opt/observer-full-updates/%i/operator update watch %i
UMask=0077
LimitCORE=0
NoNewPrivileges=yes
TimeoutStartSec=5min
TimeoutStopSec=4min
`
	updateTimer = `[Unit]
Description=Check Tailnet Observer Full update %i

[Timer]
OnBootSec=15s
OnUnitInactiveSec=15s
AccuracySec=1s

[Install]
WantedBy=timers.target
`
)

type updater struct {
	linuxHost
	id string
}

func (h updater) dir() string      { return updatesDir + "/" + h.id }
func (h updater) other() string    { return h.dir() + "/kit" }
func (h updater) operator() string { return h.dir() + "/operator" }

func readUpdate() (up.Record, error) {
	if missing(updatesDir) {
		return up.Record{}, nil
	}
	if persistentDir(updatesDir) != nil {
		return up.Record{}, errPersistent
	}
	if missing(currentUpdate) {
		return up.Record{}, nil
	}
	id, e := readFile(currentUpdate, true, 32)
	if e != nil || !runID.Match(id) {
		return up.Record{}, up.ErrState
	}
	h := updater{id: string(id)}
	if persistentDir(h.dir()) != nil {
		return up.Record{}, errPersistent
	}
	raw, e := readFile(h.dir()+"/trial.json", true, 8192)
	if e != nil {
		return up.Record{}, up.ErrState
	}
	r, e := up.Decode(raw)
	if e != nil || r.ID != h.id {
		return up.Record{}, up.ErrState
	}
	return r, nil
}

func updateWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if persistentDir(dir) != nil {
		return errPersistent
	}
	if !missing(path) {
		f, err := regular(path, true, 8192)
		if err != nil || closeFile(f) != nil {
			return errJournal
		}
	}
	f, e := os.CreateTemp(dir, ".pending-")
	if e != nil || writeSync(f, data) != nil || os.Rename(f.Name(), path) != nil || syncDir(dir) != nil {
		return errJournal
	}
	return nil
}

func (h updater) Save(r up.Record) error {
	if h.id != r.ID || !r.Valid() {
		return up.ErrState
	}
	data, err := json.Marshal(r)
	if err != nil {
		return up.ErrState
	}
	return updateWrite(h.dir()+"/trial.json", data)
}

func (h updater) Now() (up.Clock, error) {
	st, e := h.now()
	return up.Clock{Boot: st.Boot, Uptime: st.Uptime, UTC: st.UTC}, e
}

func kitMode(name string) fs.FileMode {
	if strings.HasPrefix(name, "bin/") || strings.HasSuffix(name, ".sh") {
		return 0755
	}
	return 0644
}

// The current and candidate inventories contain only the fixed kit members.
// A source archive may be accompanied by its detached upgrade authorization.
func inventory(ctx context.Context, dir, sum, version string, source bool) ([]byte, error) {
	if safeDir(dir, false) != nil {
		return nil, errKit
	}
	raw, e := readFile(dir+"/"+up.Manifest, false, 8192)
	if e != nil || up.SHA(raw) != sum {
		return nil, errKit
	}
	files, e := up.SourceDigests(raw, version)
	if e != nil {
		return nil, errKit
	}
	allowed := map[string]bool{up.Manifest: true, "licenses": true, "systemd": true, "bin": true}
	if source {
		allowed[up.Document] = true
		allowed[up.Document+".sig"] = true
	}
	// Both accepted layouts are fixed by SourceDigests, including the order.
	for _, p := range up.Members() {
		if _, present := files[p]; !present {
			continue
		}
		allowed[p] = true
		got, e := fileHash(ctx, dir+"/"+p, kitMode(p) == 0755)
		if e != nil || got != files[p] {
			return nil, errKit
		}
		if !source {
			st, e := os.Lstat(dir + "/" + p)
			if e != nil || st.Mode().Perm() != kitMode(p) {
				return nil, errKit
			}
		}
	}
	for _, sub := range []string{"", "bin", "licenses", "systemd"} {
		at := filepath.Join(dir, sub)
		if safeDir(at, false) != nil {
			return nil, errKit
		}
		f, e := os.Open(at)
		if e != nil {
			return nil, errKit
		}
		names, readErr := f.Readdirnames(len(allowed) + 1)
		if closeFile(f) != nil || readErr != nil && readErr != io.EOF {
			return nil, errKit
		}
		for _, p := range names {
			if !allowed[filepath.Join(sub, p)] {
				return nil, errKit
			}
		}
	}
	info, e := readFile(dir+"/BUILD.txt", false, configLimit)
	rev := ingest.FullRevision
	if version == up.Current {
		rev = ingest.LinuxFullRevision
	} else if version != up.Legacy {
		return nil, errKit
	}
	head := "Tailnet Observer Full, Linux amd64, development kit\nModified upstream tailscale.com@v" + version + "\nBase commit " + rev + "\n"
	if e != nil || !bytes.HasPrefix(info, []byte(head)) {
		return nil, errKit
	}
	return raw, nil
}

func stagedRelease(dir string) error {
	b, e := readFile(dir+"/BUILD.txt", false, configLimit)
	if e != nil || bytes.Count(b, []byte("\nObserver release ")) != 1 || !bytes.Contains(b, []byte("\nObserver release "+buildversion.Current+"\n")) {
		return errKit
	}
	return nil
}

func verifyUpgrade(dir string, now time.Time) (up.Approval, error) {
	pub, e1 := readFile(up.PublicFile, false, 4096)
	raw, e2 := readFile(dir+"/"+up.Document, false, 2048)
	sig, e3 := readFile(dir+"/"+up.Document+".sig", false, 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return up.Approval{}, up.ErrAuthorization
	}
	return up.Verify(pub, raw, sig, now, buildversion.Current)
}

func sameRunningFile(path string) bool {
	st, e := os.Stat("/proc/self/exe")
	want, other := os.Lstat(path)
	return e == nil && other == nil && trusted(want, false) && want.Mode().IsRegular() && os.SameFile(st, want)
}

func (h updater) layouts(ctx context.Context, r up.Record) (bool, error) {
	if h.id != r.ID || !r.Valid() {
		return false, up.ErrState
	}
	a := r.Approval
	live, e := readFile(kitDir+"/"+up.Manifest, false, 8192)
	if e != nil {
		return false, errKit
	}
	old, next := kitDir, h.other()
	switched := up.SHA(live) == a.To
	if switched {
		old, next = next, old
	}
	before, e := inventory(ctx, old, a.From, a.FromCore, false)
	if e != nil {
		return false, errKit
	}
	after, e := inventory(ctx, next, a.To, a.ToCore, false)
	if e != nil || a.Matches(before, after) != nil || stagedRelease(next) != nil {
		return false, errKit
	}
	sums, e := up.Digests(after)
	if e != nil {
		return false, errKit
	}
	got, e := fileHash(ctx, h.operator(), true)
	if e != nil || got != sums[updateTool] || !sameRunningFile(h.operator()) {
		return false, errKit
	}
	return switched, nil
}

func writeExclusive(path string, mode fs.FileMode, b []byte) error {
	if safeDir(filepath.Dir(path), false) != nil {
		return errFile
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return errFile
	}
	if err := f.Chmod(mode); err != nil {
		return errors.Join(errFile, closeFile(f))
	}
	if writeSync(f, b) != nil {
		return errFile
	}
	return syncDir(filepath.Dir(path))
}

func cloneFile(ctx context.Context, path, to string, mode fs.FileMode) (err error) {
	src, e := regular(path, false, binaryLimit)
	if e != nil {
		return errKit
	}
	defer func() { err = errors.Join(err, closeFile(src)) }()
	if safeDir(filepath.Dir(to), false) != nil {
		return errFile
	}
	dest, e := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return errFile
	}
	defer func() { err = errors.Join(err, closeFile(dest)) }()
	b := make([]byte, 128<<10)
	var total int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, e := src.Read(b)
		total += int64(n)
		if total > binaryLimit {
			return errKit
		}
		if n != 0 {
			written, we := dest.Write(b[:n])
			if we != nil || written != n {
				return errFile
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return errFile
		}
	}
	if dest.Chmod(mode) != nil || dest.Sync() != nil {
		return errFile
	}
	return nil
}

func templates(write bool) error {
	for _, u := range []struct{ suffix, body string }{{".service", updateService}, {".timer", updateTimer}} {
		path := unitsDir + updateUnit + u.suffix
		if missing(path) {
			if !write || writeExclusive(path, 0644, []byte(u.body)) != nil {
				return errGuard
			}
		}
		body, e := readFile(path, false, 8192)
		if e != nil || string(body) != u.body {
			return errGuard
		}
	}
	return nil
}

func (h updater) prepare(ctx context.Context, source string, a up.Approval, b up.Baseline) (up.Record, error) {
	// Never replace the previous operator. Every run gets its own executable,
	// initialized under a private directory on the same filesystem as the kit.
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return up.Record{}, errHost
	}
	h.id = hex.EncodeToString(token[:])
	r := up.Record{Schema: 1, ID: h.id, Approval: a, Baseline: b, Stage: up.Prepared}
	if !r.Valid() || os.Mkdir(h.dir(), 0700) != nil || persistentDir(h.dir()) != nil {
		return up.Record{}, errPersistent
	}
	for _, sub := range []string{"", "bin", "systemd", "licenses"} {
		p := filepath.Join(h.other(), sub)
		if os.Mkdir(p, 0700) != nil || os.Chmod(p, 0755) != nil {
			return up.Record{}, errFile
		}
	}
	for _, name := range append(up.Members(), up.Manifest) {
		if e := cloneFile(ctx, source+"/"+name, h.other()+"/"+name, kitMode(name)); e != nil {
			return up.Record{}, e
		}
	}
	for _, p := range []string{up.Document, up.Document + ".sig"} {
		if e := cloneFile(ctx, source+"/"+p, h.dir()+"/"+p, 0600); e != nil {
			return up.Record{}, e
		}
	}
	if e := cloneFile(ctx, source+"/"+updateTool, h.operator(), 0700); e != nil {
		return up.Record{}, e
	}
	for _, sub := range []string{"bin", "systemd", "licenses", ""} {
		if syncDir(filepath.Join(h.other(), sub)) != nil {
			return up.Record{}, errFile
		}
	}
	check, e := verifyUpgrade(h.dir(), time.Now())
	data, e2 := inventory(ctx, h.other(), a.To, a.ToCore, false)
	sums, e3 := up.Digests(data)
	tool, e4 := fileHash(ctx, h.operator(), true)
	if e != nil || check != a || e2 != nil || e3 != nil || e4 != nil || tool != sums[updateTool] || stagedRelease(h.other()) != nil {
		return up.Record{}, errKit
	}
	if syncDir(h.dir()) != nil || syncDir(updatesDir) != nil || templates(true) != nil {
		return up.Record{}, errGuard
	}
	if a.UpdatesAgentUnit() {
		u, e := unitFiles(filepath.Clean(unitsDir), r.ID)
		if e != nil || u.stage(ctx, h.other()+"/systemd/"+agent) != nil {
			return up.Record{}, errKit
		}
	}
	if _, e := h.run(ctx, "daemon-reload"); e != nil {
		return up.Record{}, errManager
	}
	if ctx.Err() != nil || h.Save(r) != nil || updateWrite(currentUpdate, []byte(r.ID)) != nil {
		return up.Record{}, errJournal
	}
	return r, nil
}

func upgradeLock() (*os.File, error) {
	if persistentDir(updatesDir) != nil {
		return nil, errPersistent
	}
	return (journal{dir: updatesDir}).lock()
}

// The independent timer never copies an identity back over a live store.
func upgradeState() ([]byte, error) {
	if persistentDir(newDir) != nil {
		return nil, errPersistent
	}
	data, e := readFile(newDir+"/tailscaled.state", true, stateLimit)
	if e != nil || !fileStore(data) {
		clear(data)
		return nil, errFormat
	}
	return data, nil
}

func (h updater) Backup(ctx context.Context, r up.Record, stopped bool) (string, error) {
	name := "before"
	if stopped {
		name = "stopped"
		if h.quiet(ctx, r) != nil {
			return "", errConflict
		}
	}
	state, e := upgradeState()
	if e != nil {
		return "", e
	}
	defer clear(state)
	dest := h.dir() + "/" + name + ".state"
	if ctx.Err() != nil || writeExclusive(dest, 0600, state) != nil {
		return "", errBackup
	}
	sum := hash(state)
	restore, e := fileHash(ctx, dest, false)
	if e != nil || restore != sum {
		return "", errBackup
	}
	return sum, nil
}

func (h updater) backups(ctx context.Context, r up.Record) error {
	for _, f := range []struct{ name, sum string }{{"before", r.Before}, {"stopped", r.Quiescent}} {
		if f.sum == "" {
			continue
		}
		path := h.dir() + "/" + f.name + ".state"
		secret, e := readFile(path, true, stateLimit)
		ok := e == nil && hash(secret) == f.sum
		clear(secret)
		if !ok || ctx.Err() != nil {
			return errBackup
		}
	}
	return nil
}

// RENAME_EXCHANGE cannot leave /opt/observer-full absent between two
// operations. On unsupported filesystems stop and restore the old service.
func (h updater) exchangeDirs() error {
	return exchangeKitDirs(kitDir, h.other())
}

func exchangeKitDirs(active, other string) error {
	if safeDir(active, false) != nil || safeDir(other, false) != nil || active == other || unix.Renameat2(unix.AT_FDCWD, active, unix.AT_FDCWD, other, unix.RENAME_EXCHANGE) != nil {
		return errFile
	}
	return errors.Join(syncDir(filepath.Dir(active)), syncDir(filepath.Dir(other)))
}
