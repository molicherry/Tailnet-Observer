package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Linux keeps only the writer under an independent unprivileged UID. Never
// use the server directory or a shared path, and never change existing modes.
func checkLiteDir(root string, create bool) error {
	if !serviceAccount() {
		return errors.New("lite-join and lite-run require an unprivileged collector account")
	}
	if !localRoot(root) || filepath.Clean(root) != root || strings.ContainsAny(root, "\x00\r\n") {
		return errProfile
	}
	parent := filepath.Dir(root)
	if real, err := filepath.EvalSymlinks(parent); err != nil || real != parent {
		return errProfile
	}
	if create {
		if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return errProfile
		}
	}
	_, err := serviceDatabasePath(root, "pending.sqlite", false)
	return err
}

func lockLite(root string) (*os.File, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, errProfile
	}
	if unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		if dir.Close() != nil {
			return nil, errProfile
		}
		return nil, errors.New("another collector holds this directory")
	}
	return dir, nil
}
func checkWriterFile(path string) error {
	var st unix.Stat_t
	if unix.Lstat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 ||
		st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || !serviceAccount() {
		return errProfile
	}
	return nil
}
func protectWriter(data []byte, _ string, _ bool) ([]byte, error) { return data, nil }

func protectReceiver(data []byte, _ string, _ bool) ([]byte, error) { return data, nil }
func replaceReceiver(src, dst string) error                         { return os.Rename(src, dst) }
func syncReceiverDir(dir string) error                              { return syncModeDir(dir) }
func loadPairedReceiver(context.Context, string) (receiverProfile, error) {
	return receiverProfile{}, errProfile
}
func pairReceiver(context.Context, string, fieldOptions, receiverProfile, func(receiverProfile) error) error {
	return errProfile
}
