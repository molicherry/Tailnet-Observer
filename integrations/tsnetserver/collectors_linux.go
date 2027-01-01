package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"golang.org/x/sys/unix"
)

func serviceAccount() bool {
	return os.Geteuid() != 0 && os.Geteuid() != 65534 && os.Geteuid() == os.Getuid()
}

func serviceDatabasePath(root, name string, existing bool) (string, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root || !localRoot(root) || !serviceAccount() {
		return "", errProfile
	}
	dir, err := os.Open(root)
	if err != nil {
		return "", errProfile
	}
	var st unix.Stat_t
	ok := unix.Fstat(int(dir.Fd()), &st) == nil && st.Uid == uint32(os.Geteuid()) && st.Mode&07777 == 0700 &&
		st.Mode&unix.S_IFMT == unix.S_IFDIR && checkDatabaseFiles(dir, name) == nil
	dbPath := filepath.Join(root, name)
	if dir.Close() != nil || !ok || (existing && !privatePath(dbPath, false)) {
		return "", errProfile
	}
	return dbPath, nil
}

func collectorStore(ctx context.Context, root string, cfg *listenerConfig, existing bool) (*storage.CollectorAccess, error) {
	path, err := serviceDatabasePath(root, "collectors.sqlite", existing)
	if err != nil || cfg.grant.ServerIP == "" {
		return nil, errProfile
	}
	if existing {
		return storage.OpenExistingCollectorAccess(ctx, path, server.WebScope(cfg.grant))
	}
	return storage.OpenCollectorAccess(ctx, path, server.WebScope(cfg.grant))
}

// The local service account can decide a single application without
// starting tsnet, opening the telemetry database or exposing any secrets.
func manageCollectors(parent context.Context, args []string) (err error) {
	if !serviceAccount() {
		return errors.New("run this command as the observer-server service account")
	}
	read := args[0] == "collector-list" || args[0] == "collector-target"
	issue := args[0] == "embedded-issue" || args[0] == "embedded-bootstrap"
	cancelTicket := args[0] == "embedded-cancel"
	if cancelTicket && (len(args) != 3 || !ingest.ValidInvitation(args[2])) {
		return errors.New("expected embedded-cancel ABSOLUTE_DIR INVITATION_ID")
	}
	if issue && (len(args) != 3 || !ingest.ValidID(args[2])) {
		return errors.New("expected embedded-issue or embedded-bootstrap ABSOLUTE_DIR NODE_ID")
	}
	if (read && len(args) != 2) || (!issue && !read && !cancelTicket && (len(args) != 3 || !ingest.ValidCollectorID(args[2]) && (args[0] != "collector-revoke" || !ingest.ValidID(args[2])))) {
		return errors.New("expected collector-list or collector-target ABSOLUTE_DIR, or collector-approve/deny/revoke ABSOLUTE_DIR COLLECTOR_ID")
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cfg, err := loadConfig(args[1])
	if err != nil {
		return err
	}
	if args[0] == "collector-revoke" && !ingest.ValidCollectorID(args[2]) && args[2] != cfg.grant.AgentID {
		return errors.New("unknown collector ID")
	}
	access, err := collectorStore(ctx, args[1], cfg, true)
	if err != nil {
		return errors.New("cannot open existing service collector store")
	}
	defer func() {
		if access.Close() != nil {
			err = errors.Join(err, errors.New("cannot close collector store"))
		}
	}()
	if cancelTicket {
		if err := access.CancelInvitation(ctx, args[2], time.Now()); err != nil {
			return errors.New("invitation unavailable, check the collector list for a redeemed request")
		}
		fmt.Println("Embedded invitation cancelled.")
		return nil
	}
	if args[0] == "embedded-bootstrap" {
		return issueInvitation(ctx, access, cfg.grant, args[1], args[2])
	}
	if issue {
		return issueEmbedded(ctx, access, cfg.grant, args[1], args[2])
	}
	if args[0] == "collector-target" {
		ns := cfg.grant.Namespace
		fmt.Print(cfg.grant.ServerIP, " ", ns.ServerNodeID, " ", ns.TailnetID)
		if cfg.tls != nil {
			fmt.Print(" --https ", ingest.Target(ns).Hostname())
		}
		fmt.Println()
		return nil
	}
	if args[0] == "collector-list" {
		list, err := access.List(ctx, time.Now(), true)
		if err != nil {
			return errors.New("cannot list collectors")
		}
		for _, g := range list {
			fmt.Print(g.State, " ", g.AgentID, " ", g.NodeID, " mode=", ingest.WriterMode(g.AgentID))
			if !g.RequestedAt.IsZero() {
				fmt.Print(" requested=", g.RequestedAt.Format(time.RFC3339))
			}
			if g.ExpiresAt != nil {
				fmt.Print(" deadline=", g.ExpiresAt.Format(time.RFC3339))
			}
			if g.DecidedAt != nil {
				fmt.Print(" decided=", g.DecidedAt.Format(time.RFC3339))
			}
			if g.RevokedAt != nil {
				fmt.Print(" revoked=", g.RevokedAt.Format(time.RFC3339))
			}
			fmt.Println()
		}
		return nil
	}
	if err := access.Decide(ctx, args[2], strings.TrimPrefix(args[0], "collector-"), time.Now()); err != nil {
		switch {
		case errors.Is(err, storage.ErrConflict):
			return errors.New("a collector of that mode is already active on that node")
		case errors.Is(err, storage.ErrCollectorLimit):
			return storage.ErrCollectorLimit
		}
		return errors.New("collector decision failed, check the ID, deadline and current state")
	}
	fmt.Println("Collector decision recorded.")
	return nil
}
