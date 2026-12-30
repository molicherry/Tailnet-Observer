//go:build observer_web

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/web"
)

func webStore(ctx context.Context, root string, cfg *listenerConfig, existing bool) (*storage.WebAuth, error) {
	dbPath, err := serviceDatabasePath(root, "web.sqlite", existing)
	if err != nil {
		return nil, err
	}
	return storage.OpenWebAuth(ctx, dbPath, server.WebScope(cfg.grant))
}

func openRelayMeter(ctx context.Context, root, scope string) (*storage.RelayUsage, error) {
	path, err := serviceDatabasePath(root, "relay-usage.sqlite", false)
	if err != nil {
		return nil, err
	}
	return storage.OpenRelayUsage(ctx, path, scope)
}

func serviceHandler(ctx context.Context, root string, cfg *listenerConfig, db *storage.Store) (http.Handler, *dashboardResources, error) {
	assets, err := web.Assets()
	if err != nil {
		return nil, nil, errors.New("cannot load embedded dashboard")
	}
	accounts, err := webStore(ctx, root, cfg, false)
	if err != nil {
		return nil, nil, errors.New("cannot open private web account store")
	}
	private := cfg.grant
	resources := &dashboardResources{accounts: accounts}
	// This capability must never enter an origin, collector or other profile.
	if root == "/var/lib/observer-server" || root == "/var/lib/observer-server/host" {
		private.LocalFull = linuxFullInstaller{}
		private.DERP = server.LocalDERP
		resources.source = private.DERP
		meter, openErr := openRelayMeter(ctx, root, server.WebScope(private))
		if openErr != nil {
			log.Print("private relay usage store unavailable")
		} else {
			private.RelayUsage = meter
			resources.usage = meter
		}
	}
	journal, openErr := openAlertLog(ctx, root, server.WebScope(private))
	if openErr != nil {
		log.Print("private alert log unavailable")
	} else {
		resources.alerts = journal
		hook, e := loadAlertEndpoint(root)
		if e != nil {
			log.Print("outbound alerts unavailable")
		}
		private.Alerts = server.NewAlertCenter(journal, hook)
		resources.center = private.Alerts
	}
	h, err := server.NewPrivateDashboard(db, private, accounts, assets)
	if err != nil {
		return nil, nil, errors.Join(err, resources.Close())
	}
	return h, resources, nil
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
