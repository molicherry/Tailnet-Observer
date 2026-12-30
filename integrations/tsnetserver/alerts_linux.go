//go:build observer_web

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"

	"github.com/molicherry/Tailnet-Observer/internal/alerts"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func openAlertLog(ctx context.Context, root, scope string) (*storage.AlertLog, error) {
	path, err := serviceDatabasePath(root, "alerts.sqlite", false)
	if err != nil {
		return nil, err
	}
	return storage.OpenAlertLog(ctx, path, scope)
}

// Local provisioning is necessary but insufficient for external delivery.
// Exactly two lines: DNS hostname and fixed IPv4. No URL, secret or override.
func loadAlertEndpoint(root string) (out *alerts.Endpoint, err error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, errProfile
	}
	defer func() {
		if e := dir.Close(); e != nil {
			out, err = nil, errProfile
		}
	}()
	f, err := dir.OpenFile("alert-destination", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errProfile
	}
	defer func() {
		if e := f.Close(); e != nil {
			out, err = nil, errProfile
		}
	}()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() <= 0 || info.Size() > 384 {
		return nil, errProfile
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		return nil, errProfile
	}
	data, e := io.ReadAll(io.LimitReader(f, 385))
	if e != nil || int64(len(data)) != info.Size() {
		return nil, errProfile
	}
	host, ip, ok := strings.Cut(strings.TrimSuffix(string(data), "\n"), "\n")
	if !ok {
		return nil, errProfile
	}
	return alerts.NewEndpoint(host, ip)
}
