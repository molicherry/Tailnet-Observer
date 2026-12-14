//go:build observer_web

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/web"
	"golang.org/x/sys/unix"
)

func webStore(ctx context.Context, root string, cfg *listenerConfig, existing bool) (*storage.WebAuth, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root || !localRoot(root) || os.Geteuid() == 0 || os.Geteuid() == 65534 || os.Geteuid() != os.Getuid() {
		return nil, errProfile
	}
	dir, err := os.Open(root)
	if err != nil {
		return nil, errProfile
	}
	var st unix.Stat_t
	const name = "web.sqlite"
	ok := unix.Fstat(int(dir.Fd()), &st) == nil && st.Uid == uint32(os.Geteuid()) && st.Mode&07777 == 0700 &&
		st.Mode&unix.S_IFMT == unix.S_IFDIR && checkDatabaseFiles(dir, name) == nil
	dbPath := filepath.Join(root, name)
	if dir.Close() != nil || !ok || (existing && !privatePath(dbPath, false)) {
		return nil, errProfile
	}
	return storage.OpenWebAuth(ctx, dbPath, server.WebScope(cfg.grant))
}

func serviceHandler(ctx context.Context, root string, cfg *listenerConfig, db *storage.Store) (http.Handler, *storage.WebAuth, error) {
	assets, err := web.Assets()
	if err != nil {
		return nil, nil, errors.New("cannot load embedded dashboard")
	}
	accounts, err := webStore(ctx, root, cfg, false)
	if err != nil {
		return nil, nil, errors.New("cannot open private web account store")
	}
	h, err := server.NewPrivateDashboard(db, cfg.grant, accounts, assets)
	if err != nil {
		return nil, nil, errors.Join(err, accounts.Close())
	}
	return h, accounts, nil
}

// No terminal secret. Only the original browser has the one-time credential.
// This command never loads tsnet state or starts another listener.
func approveBrowser(parent context.Context, root, fingerprint string) (err error) {
	if err := checkWebApproval(os.Geteuid(), fingerprint); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cfg, err := loadConfig(root)
	if err != nil {
		return err
	}
	db, err := webStore(ctx, root, cfg, true)
	if err != nil {
		return errors.New("cannot open existing web account store as the service user")
	}
	defer func() {
		if db.Close() != nil {
			err = errors.Join(err, errors.New("cannot close web account store"))
		}
	}()
	if err := db.AuthorizeBrowser(ctx, strings.ToLower(fingerprint), time.Now()); err != nil {
		if errors.Is(err, storage.ErrWebDenied) {
			return errors.New("web account already initialized")
		}
		return errors.New("cannot authorize setup")
	}
	fmt.Println("First account setup allowed in the matching browser for up to 10 minutes.")
	return nil
}

func checkWebApproval(euid int, fingerprint string) error {
	if _, err := hex.DecodeString(fingerprint); len(fingerprint) != 32 || err != nil {
		return errors.New("expected the 32 hex digits displayed in the trusted browser")
	}
	if euid == 0 {
		return errors.New("web-approve requires the service account. From root, prefix the command with 'runuser -u observer-server --' for the default installation")
	}
	return nil
}
