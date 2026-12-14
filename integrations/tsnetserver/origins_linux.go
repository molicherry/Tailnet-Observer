//go:build observer_web

package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/web"
	"golang.org/x/term"
)

func publicWebStore(ctx context.Context, root string, grant server.PrivateConfig, host string, existing bool) (*storage.WebAuth, error) {
	scope := server.OriginWebScope(grant, host)
	if scope == "" {
		return nil, server.ErrOrigin
	}
	path, err := serviceDatabasePath(root, "origin-web.sqlite", existing)
	if err != nil {
		return nil, server.ErrOrigin
	}
	return storage.OpenWebAuth(ctx, path, scope)
}

func readOrigins(ctx context.Context, root string, cfg server.PrivateConfig) (server.OriginConfig, error) {
	name, err := serviceDatabasePath(root, "origins.json", true)
	if err != nil {
		return server.OriginConfig{}, server.ErrOrigin
	}
	raw, err := readPrivate(ctx, name)
	if err != nil {
		return server.OriginConfig{}, server.ErrOrigin
	}
	return server.DecodeOriginConfig(raw, cfg)
}

func runOrigins(parent context.Context, root string, cfg *listenerConfig, db *storage.Store) (func() error, error) {
	if !serviceAccount() || cfg.grant.ServerIP == "" || filepath.Clean(root) != root {
		return nil, server.ErrOrigin
	}
	assets, err := web.Assets()
	if err != nil {
		return nil, server.ErrOrigin
	}
	grant := cfg.grant
	grant.WhoIs = nil
	runtime := server.Origins{DB: db, Private: grant, Assets: assets, OpenAccounts: func(ctx context.Context, host string) (*storage.WebAuth, error) {
		return publicWebStore(ctx, root, grant, host, true)
	}}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan error, 1)
	go func() {
		done <- runtime.Run(ctx, func(c context.Context) (server.OriginConfig, error) {
			return readOrigins(c, root, grant)
		}, func(message string) { log.Print(message) })
	}()
	return func() error { cancel(); return <-done }, nil
}

func readOriginPassword(ctx context.Context) ([]byte, error) {
	fd := int(os.Stdin.Fd())
	saved, err := term.GetState(fd)
	if err != nil {
		return nil, server.ErrOrigin
	}
	answer := make(chan []byte)
	go func() {
		p, err := term.ReadPassword(fd)
		if err != nil {
			clear(p)
			p = nil
		}
		select {
		case answer <- p:
		case <-ctx.Done():
			clear(p)
		}
	}()
	select {
	case p := <-answer:
		fmt.Println()
		if len(p) == 0 || len(p) > 512 {
			clear(p)
			return nil, server.ErrOrigin
		}
		return p, nil
	case <-ctx.Done():
		if err := term.Restore(fd, saved); err != nil {
			return nil, errors.Join(ctx.Err(), server.ErrOrigin)
		}
		return nil, ctx.Err()
	}
}

func initOriginWeb(parent context.Context, root, host, user string) (err error) {
	if !serviceAccount() || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("use an interactive terminal as the dedicated Observer service account")
	}
	cfg, err := loadConfig(root)
	if err != nil || cfg.grant.ServerIP == "" || server.OriginWebScope(cfg.grant, host) == "" {
		return server.ErrOrigin
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	fmt.Println("Read-only public dashboard. Use a unique password with 20 to 128 characters, 10 distinct characters and at least 3 groups (upper, lower, numbers, symbols).")
	fmt.Print("New password: ")
	pw, err := readOriginPassword(ctx)
	if err != nil {
		return err
	}
	defer clear(pw)
	fmt.Print("Repeat password: ")
	repeat, err := readOriginPassword(ctx)
	if err != nil {
		return err
	}
	defer clear(repeat)
	if subtle.ConstantTimeCompare(pw, repeat) != 1 {
		return errors.New("passwords differ")
	}
	accounts, err := publicWebStore(ctx, root, cfg.grant, host, false)
	if err != nil {
		return errors.New("cannot open the dedicated public account store")
	}
	defer func() {
		if accounts.Close() != nil {
			err = errors.Join(err, server.ErrOrigin)
		}
	}()
	if err := server.InitializePublicWeb(ctx, accounts, cfg.grant, host, user, pw); err != nil {
		return errors.New("initialization denied. Check username, password strength and existing account")
	}
	fmt.Println("Read-only account initialized. No listener was started.")
	return nil
}
