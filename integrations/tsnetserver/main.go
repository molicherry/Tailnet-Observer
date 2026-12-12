// Command tsnetserver serves private Lite routes on a dedicated tsnet
// instance, or runs an explicit ephemeral check. No host TCP listener.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "tsnetserver:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) (err error) {
	if len(args) != 0 && args[0] == "field-auto" {
		return autoField(ctx, args[1:])
	}
	if len(args) == 1 {
		switch args[0] {
		case "live-check":
			return runLive(ctx)
		case "field-host":
			return fieldHost(ctx)
		case "field-send":
			return fieldSender(ctx)
		}
	}
	if len(args) != 2 || args[0] != "serve" {
		return errors.New("usage: tsnetserver serve ABSOLUTE_PRIVATE_DIRECTORY | live-check | field-host | field-send | field-auto PLUGIN_DIR SERVER_ID NAME REMOTE_FILE SHA256")
	}
	root := args[1]
	cfg, err := loadConfig(root)
	if err != nil {
		return err
	}
	s, err := existingServer(filepath.Join(root, "tsnet"), cfg.grant.Namespace.ServerNodeID)
	if err != nil {
		return err
	}
	db, err := storage.Open(ctx, filepath.Join(root, "private.sqlite"))
	if err != nil {
		return errors.New("cannot open private database")
	}
	defer func() {
		if db.Close() != nil {
			err = errors.Join(err, errors.New("database close failed"))
		}
	}()
	handler, err := server.NewPrivateHandler(db, cfg.grant)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	lc, err := s.LocalClient() // starts this tsnet instance only
	if err != nil {
		return errors.New("cannot start private tsnet instance")
	}
	defer func() {
		if s.Close() != nil {
			err = errors.Join(err, errors.New("tsnet close failed"))
		}
	}()
	cfg.identity.client = lc
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	st, err := s.Up(startup)
	cancel()
	if err != nil || !cfg.identity.validSelf(st) {
		return errors.New("cannot confirm server identity and tailnet")
	}
	ln, err := s.Listen("tcp", ":"+cfg.port)
	if err != nil {
		return errors.New("cannot listen on tsnet")
	}
	if cfg.tls != nil {
		ln = tls.NewListener(ln, cfg.tls)
	}
	return serve(ctx, ln, handler)
}

func serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{
		Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog:    log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case <-done:
		return errors.Join(errors.New("private listener stopped"), closeServer(srv))
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var err error
		if srv.Shutdown(shutdown) != nil {
			err = errors.Join(errors.New("private listener shutdown failed"), closeServer(srv))
		}
		if !errors.Is(<-done, http.ErrServerClosed) {
			err = errors.Join(err, errors.New("private listener failed"))
		}
		return err
	}
}

func closeServer(srv *http.Server) error {
	if srv.Close() != nil {
		return errors.New("private listener close failed")
	}
	return nil
}
