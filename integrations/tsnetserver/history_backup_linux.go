package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"golang.org/x/sys/unix"
)

const (
	historyImages = "history-backups"
	historyCopies = "history-restores"
	historyDate   = "20060102T150405Z"
	historyFile   = "private.sqlite"
	historyNote   = "manifest.json"
)

var errHistoryBackup = errors.New("history operation incomplete: check the selected profile, initial registration, private directory, database version, space and snapshot ID")

func historyID() string {
	var b [8]byte
	rand.Read(b[:])
	return time.Now().UTC().Format(historyDate) + "-" + hex.EncodeToString(b[:])
}

func validHistoryID(id string) bool {
	if len(id) != 33 || id[16] != '-' {
		return false
	}
	dt, err := time.Parse(historyDate, id[:16])
	if err != nil || dt.Format(historyDate) != id[:16] {
		return false
	}
	raw, err := hex.DecodeString(id[17:])
	return err == nil && hex.EncodeToString(raw) == id[17:]
}

func backupLocation(dir, name string, create bool) (string, error) {
	path := filepath.Join(dir, name)
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return "", errProfile
		}
	}
	if !trustedServiceRoot(path) {
		return "", errProfile
	}
	if create && syncModeDir(dir) != nil {
		return "", errProfile
	}
	return path, nil
}

// Accept only our two-file, private, completed snapshot. The profile lock
// does not replace the per-file ownership, mode and link checks.
func readHistoryNote(dir string) (storage.HistoryManifest, error) {
	var m storage.HistoryManifest
	if !trustedServiceRoot(dir) {
		return m, errProfile
	}
	d, err := os.Open(dir)
	if err != nil {
		return m, errProfile
	}
	names, readErr := d.Readdirnames(3)
	if d.Close() != nil || readErr != nil || len(names) != 2 {
		return m, errProfile
	}
	f, err := modeFD(dir, historyFile, os.O_RDONLY)
	if err != nil || f.Close() != nil {
		return m, errProfile
	}
	f, err = modeFD(dir, historyNote, os.O_RDONLY)
	if err != nil {
		return m, errProfile
	}
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	if f.Close() != nil || err != nil || len(data) > 1024 || json.Unmarshal(data, &m) != nil {
		return m, errProfile
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(data, canonical) {
		return m, errProfile
	}
	return m, nil
}

func writeHistoryNote(dir string, m storage.HistoryManifest) error {
	data, err := json.Marshal(m)
	if err != nil {
		return errProfile
	}
	f, err := modeFD(dir, historyNote, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return errProfile
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	if f.Close() != nil || writeErr != nil || syncErr != nil {
		return errProfile
	}
	got, err := readHistoryNote(dir)
	if err != nil || got != m {
		return errProfile
	}
	return syncModeDir(dir)
}

// Only remove files created inside this process's fresh staging directory.
// A directory with unknown files or links is never removed recursively.
func cleanupHistoryStage(stage string, created os.FileInfo) error {
	now, err := os.Lstat(stage)
	if err != nil || !os.SameFile(created, now) || !trustedServiceRoot(stage) {
		return errProfile
	}
	for _, name := range []string{historyNote, historyFile} {
		f, err := modeFD(stage, name, os.O_RDONLY)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || f.Close() != nil || os.Remove(filepath.Join(stage, name)) != nil {
			return errProfile
		}
	}
	if os.Remove(stage) != nil {
		return errProfile
	}
	return nil
}

func publishHistory(ctx context.Context, dir, id string, produce func(string) (storage.HistoryManifest, error)) (err error) {
	if !validHistoryID(id) || !trustedServiceRoot(dir) || ctx.Err() != nil {
		return errProfile
	}
	out := filepath.Join(dir, id)
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		return errProfile
	}
	stage, err := os.MkdirTemp(dir, ".partial-")
	if err != nil {
		return errProfile
	}
	created, err := os.Lstat(stage)
	if err != nil || !trustedServiceRoot(stage) {
		return errProfile
	}
	moved := false
	defer func() {
		if !moved {
			err = errors.Join(err, cleanupHistoryStage(stage, created))
		}
	}()
	m, err := produce(filepath.Join(stage, historyFile))
	if err != nil || ctx.Err() != nil || writeHistoryNote(stage, m) != nil {
		return errHistoryBackup
	}
	current, err := os.Lstat(stage)
	if err != nil || !os.SameFile(created, current) || ctx.Err() != nil {
		return errProfile
	}
	if unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, out, unix.RENAME_NOREPLACE) != nil {
		return errProfile
	}
	moved = true
	return syncModeDir(dir)
}

func takeHistory(ctx context.Context, dir, action, id string, owner storage.HistoryOwner) error {
	if !validHistoryID(id) || !trustedServiceRoot(dir) || ctx.Err() != nil {
		return errProfile
	}
	if action == "create" {
		src, err := serviceDatabasePath(dir, historyFile, true)
		if err != nil {
			return errProfile
		}
		images, err := backupLocation(dir, historyImages, true)
		if err != nil {
			return err
		}
		return publishHistory(ctx, images, id, func(dest string) (storage.HistoryManifest, error) {
			return owner.Backup(ctx, src, dest)
		})
	}
	if action != "verify" && action != "restore-copy" {
		return errHistoryBackup
	}
	images, err := backupLocation(dir, historyImages, false)
	if err != nil {
		return err
	}
	image := filepath.Join(images, id)
	m, err := readHistoryNote(image)
	if err != nil {
		return err
	}
	src := filepath.Join(image, historyFile)
	if action == "verify" {
		return owner.Verify(ctx, src, m)
	}
	copies, err := backupLocation(dir, historyCopies, true)
	if err != nil {
		return err
	}
	return publishHistory(ctx, copies, id, func(dest string) (storage.HistoryManifest, error) {
		return m, owner.RestoreCopy(ctx, src, dest, m)
	})
}

func historyBackupCommand(parent context.Context, root string, args []string) (err error) {
	var id string
	switch {
	case len(args) == 1 && args[0] == "create":
		id = historyID()
	case len(args) == 2 && (args[0] == "verify" || args[0] == "restore-copy") && validHistoryID(args[1]):
		id = args[1]
	default:
		return errors.New("usage: history-backup ABSOLUTE_DIR create | verify ID | restore-copy ID")
	}
	if !trustedServiceRoot(root) {
		return errProfile
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	unlock, err := selectorLock(root, ".server-mode.lock")
	if err != nil {
		return err
	}
	defer func() {
		if unlock() != nil {
			err = errors.Join(err, errModeBusy)
		}
	}()
	s, err := readServerSelection(root)
	if err != nil || s.pending != "" {
		return errMode
	}
	cfg, err := profileConfig(root, s.active)
	if err != nil {
		return errProfile
	}
	owner := storage.HistoryOwner{Namespace: cfg.grant.Namespace, AgentID: cfg.grant.AgentID, ReaderNodeID: cfg.grant.ReaderNodeID, Mode: string(s.active)}
	if err := takeHistory(ctx, s.active.dir(root), args[0], id, owner); err != nil {
		return errHistoryBackup
	}
	if _, err := fmt.Printf("history-backup %s ok mode=%s id=%s\n", args[0], s.active, id); err != nil {
		return errors.New("history operation completed but output failed")
	}
	return nil
}
