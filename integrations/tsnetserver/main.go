// Command tsnetserver serves private routes on a verified host or dedicated
// Tailscale node. Separate container listeners require standalone --origins.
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
	"strconv"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Tailnet Observer", buildversion.Current)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var err error
	if windowsFullBuild {
		err = windowsFullCLI(ctx, os.Args[1:])
	} else {
		err = run(ctx, os.Args[1:])
	}
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "tsnetserver:", err)
		os.Exit(1)
	}
}

// Set only on Linux ARM64. The inherited socket is never selected from
// environment variables or arbitrary additional flags on regular commands.
var busyBoxWriter func(context.Context, []string) error

func run(ctx context.Context, args []string) (err error) {
	if len(args) > 0 && args[0] == "lite-auto" {
		return autoLite(ctx, args[1:])
	}
	if len(args) >= 2 {
		switch args[0] {
		case "history-backup":
			if err := checkEnvironment(); err != nil {
				return err
			}
			return historyBackupCommand(ctx, args[1], args[2:])
		case "server-mode":
			if err := checkEnvironment(); err != nil {
				return err
			}
			return serverModeCommand(ctx, args[1], args[2:])
		case "origin-web-init", "collector-list", "collector-target", "collector-approve", "collector-deny", "collector-revoke", "embedded-issue", "embedded-bootstrap", "embedded-cancel", "web-approve":
			dir, err := activeAdminDir(args[1], args[0] == "origin-web-init")
			if err != nil {
				return err
			}
			args = append([]string(nil), args...)
			args[1] = dir
		}
		switch args[0] {
		case "origin-web-init":
			if len(args) != 4 || !localRoot(args[1]) {
				return errors.New("usage: origin-web-init ABSOLUTE_DIR HOST USERNAME")
			}
			return initOriginWeb(ctx, args[1], args[2], args[3])
		case "lite-join":
			return joinLite(ctx, args[1], args[2:])
		case "lite-rebind", "full-rebind":
			return receiverCommand(ctx, args[1], args[2:], args[0] == "full-rebind")
		case "full-survey":
			return localRelaySurvey(ctx, args)
		case "full-join", "full-run", "full-check", "full-inspect":
			return fullCommand(ctx, args)
		case "busybox-proof", "busybox-join", "busybox-run":
			if busyBoxWriter == nil {
				return errProfile
			}
			return busyBoxWriter(ctx, args)
		case "collector-list", "collector-target", "collector-approve", "collector-deny", "collector-revoke", "embedded-issue", "embedded-bootstrap", "embedded-cancel":
			return manageCollectors(ctx, args)
		case "web-approve":
			if len(args) != 3 || !localRoot(args[1]) {
				return errors.New("usage: web-approve ABSOLUTE_DIR FINGERPRINT")
			}
			return approveBrowser(ctx, args[1], args[2])
		case "server-init", "lite-init":
			m, opts, err := parseServerOptions(args[2:])
			if args[0] == "lite-init" {
				opts, err = parseFieldOptions(args[2:])
			}
			if err != nil {
				return err
			}
			if err := checkEnvironment(); err != nil {
				return err
			}
			if !localRoot(args[1]) {
				return errProfile
			}
			ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
			defer cancel()
			if args[0] == "server-init" {
				return initServer(ctx, args[1], m, opts)
			}
			return initLite(ctx, args[1], opts)
		case "lite-run", "lite-status", "lite-check", "lite-web", "lite-history", "lite-links", "lite-collectors", "doctor", "lite-diagnostics":
			if args[0] == "lite-run" && len(args) == 3 && args[2] == "--match-core" {
				return fullCommand(ctx, []string{"lite-core-run", args[1]})
			}
			argument, source := "", ""
			if args[0] == "lite-run" && len(args) == 4 && args[2] == "--public-fallback" && protocol.ValidTunnelHost(args[3]) {
				argument = args[3]
				args = args[:2]
			}
			if (args[0] == "lite-links" || args[0] == "lite-history" || args[0] == "lite-diagnostics") && len(args) >= 4 && args[len(args)-2] == "--source" {
				source = args[len(args)-1]
				if !ingest.ValidID(source) {
					return errProfile
				}
				args = args[:len(args)-2]
			}
			var filter historyFilter
			if args[0] == "lite-history" {
				args, filter, err = parseHistoryFilter(args)
				if err != nil {
					return err
				}
			}
			if len(args) == 3 && (args[0] == "doctor" && args[2] == "--browser-dns" || args[0] == "lite-history" && ingest.ValidID(args[2]) ||
				(args[0] == "lite-links" || args[0] == "lite-collectors") && args[2] == "--list") {
				argument = args[2]
			} else if len(args) != 2 {
				return errProfile
			}
			if !localRoot(args[1]) {
				return errProfile
			}
			if err := checkEnvironment(); err != nil {
				return err
			}
			var root string
			var release func() error
			root, release, err = clientRoot(ctx, args[1], args[0] == "lite-run")
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, release()) }()
			if args[0] == "lite-run" && root != args[1] && argument != "" {
				return errors.New("public fallback is not inherited after rebinding")
			}
			if args[0] == "lite-run" || args[0] == "lite-check" || args[0] == "doctor" {
				fallback := ""
				if args[0] == "lite-run" {
					fallback = argument
				}
				if handled, err := additionalLiteWithFallback(ctx, root, args[0], argument == "--browser-dns", fallback); handled {
					return err
				}
			}
			if args[0] == "lite-check" {
				return checkLite(ctx, root)
			}
			if args[0] == "lite-web" {
				return showWebAddress(ctx, root)
			}
			return runLite(ctx, root, args[0], argument, source, filter)
		}
	}
	if len(args) != 0 && args[0] == "field-auto" {
		return autoField(ctx, args[1:])
	}
	if len(args) != 0 && args[0] == "field-plan" {
		opts, err := parseFieldOptions(args[1:])
		if err != nil {
			return err
		}
		fmt.Println(opts.summary())
		if opts.domain != "" {
			fmt.Println("Verify the Linux certificate separately with field-cert-check.")
		}
		return nil
	}
	if len(args) != 0 && args[0] == "field-send" {
		opts, err := parseFieldOptions(args[1:])
		if err != nil {
			return err
		}
		return fieldSender(ctx, opts)
	}
	if len(args) == 2 && (args[0] == "field-cert-check" || args[0] == "field-cert-check-c") {
		fmt.Println(fieldCTNotice)
		if _, err := checkedFieldCertificate(ctx, args[1], args[0] == "field-cert-check-c"); err != nil {
			return err
		}
		fmt.Println("Scheme C certificate, chain, hostname and private key verified locally. No network test performed.")
		return nil
	}
	if len(args) == 1 {
		switch args[0] {
		case "live-check":
			return runLive(ctx)
		case "field-host", "field-host-c":
			return fieldHost(ctx, args[0] == "field-host-c")
		}
	}
	withOrigins := len(args) == 3 && args[2] == "--origins"
	if len(args) == 0 || args[0] != "serve" || len(args) != 2 && !withOrigins {
		return errors.New("usage: server-init ABSOLUTE_DIR [--mode auto|host|standalone [--auth-key]] [--https DOMAIN [--ipv6]] | server-mode ABSOLUTE_DIR status|check|switch|cancel | history-backup ABSOLUTE_DIR create|verify|restore-copy | lite-init ABSOLUTE_DIR [--https DOMAIN [--ipv6]] | lite-auto ABSOLUTE_DIR PLUGIN_DIR SERVER_ID NAME SHA256 | " +
			"serve ABSOLUTE_DIR [--origins] | origin-web-init ABSOLUTE_DIR HOST USERNAME | lite-run ABSOLUTE_DIR [--public-fallback HOST | --match-core] | lite-status or lite-check or lite-web ABSOLUTE_DIR | lite-join ABSOLUTE_DIR SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN] | " +
			"Linux full-join ABSOLUTE_DIR SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN] | full-run ABSOLUTE_DIR [--probe-peer STABLE_NODE_ID] | full-check ABSOLUTE_DIR | full-inspect NODE_ID TAILNET_ID | " +
			"lite-rebind or full-rebind ABSOLUTE_DIR status|stage|pair|apply|cancel|rollback | doctor ABSOLUTE_DIR [--browser-dns] | lite-diagnostics ABSOLUTE_DIR [--source AGENT_ID] | " +
			"lite-collectors ABSOLUTE_DIR [--list] | lite-history ABSOLUTE_DIR [PEER_ID] [--week | --range FROM TO] [--source AGENT_ID] | lite-links ABSOLUTE_DIR [--list] [--source AGENT_ID] | " +
			"collector-list or collector-target ABSOLUTE_DIR | collector-approve or collector-deny or collector-revoke ABSOLUTE_DIR COLLECTOR_ID | embedded-issue or embedded-bootstrap ABSOLUTE_DIR NODE_ID | embedded-cancel ABSOLUTE_DIR INVITATION_ID | " +
			"web-approve ABSOLUTE_DIR FINGERPRINT | live-check | field-host | field-host-c | field-cert-check DOMAIN | field-cert-check-c DOMAIN | field-plan [--https DOMAIN [--ipv6]] | " +
			"field-send [--https DOMAIN [--ipv6]] | field-auto PLUGIN_DIR SERVER_ID NAME REMOTE_FILE SHA256 [--https DOMAIN [--ipv6]]")
	}
	if err := checkEnvironment(); err != nil {
		return err
	}
	return runSelectedServer(ctx, args[1], withOrigins)
}

func runServerProfile(ctx context.Context, root string, cfg *listenerConfig, withOrigins bool, ready func() error) (err error) {
	return serveProfile(ctx, root, cfg, withOrigins, ready, openPrivateEndpoint)
}

type endpointOpener func(context.Context, string, *listenerConfig) (privateEndpoint, error)

// Local service configuration only. Never treat an environment value as SQL.
func serverDiskLimits(lookup func(string) (string, bool)) (storage.DiskLimits, error) {
	var b storage.DiskLimits
	for _, key := range []struct {
		name  string
		value *int64
	}{
		{"OBSERVER_SERVER_DB_MIB", &b.DatabaseMiB},
		{"OBSERVER_SERVER_WAL_MIB", &b.WALMiB},
	} {
		raw, ok := lookup(key.name)
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != raw {
			return storage.DiskLimits{}, errors.New("invalid server database limits")
		}
		*key.value = n
	}
	if !b.Valid() {
		return storage.DiskLimits{}, errors.New("server database limits out of range")
	}
	return b, nil
}

func serveProfile(ctx context.Context, root string, cfg *listenerConfig, withOrigins bool, ready func() error, open endpointOpener) (err error) {
	if withOrigins && cfg.host != nil {
		return errHostOrigins
	}
	limits, err := serverDiskLimits(os.LookupEnv)
	if err != nil {
		return err
	}
	endpoint, err := open(ctx, root, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, endpoint.close()) }()
	ln := endpoint.listener
	handedOff := false
	defer func() {
		if !handedOff {
			err = errors.Join(err, ln.Close())
		}
	}()
	db, err := storage.OpenWithLimits(ctx, filepath.Join(root, "private.sqlite"), limits)
	if err != nil {
		return errors.New("cannot open private database")
	}
	defer func() {
		if db.Close() != nil {
			err = errors.Join(err, errors.New("database close failed"))
		}
	}()
	bound, err := collectorLedgerRequired(ctx, root, cfg.grant)
	if err != nil {
		return err
	}
	if cfg.grant.ServerIP != "" {
		access, openErr := collectorStore(ctx, root, cfg, bound)
		if openErr != nil || bound && access == nil {
			return errors.New("cannot open private collector store")
		}
		if access != nil {
			cfg.grant.Collectors = access
			defer func() {
				if access.Close() != nil {
					err = errors.Join(err, errors.New("collector store close failed"))
				}
			}()
		}
	}
	if withOrigins {
		// The private issuer and the optional listener need the same capability.
		// It remains inactive until a validated telemetry listener has bound.
		cfg.grant.Fallback = server.NewFallbackAccess(db, cfg.grant)
	}
	handler, dashboard, err := serviceHandler(ctx, root, cfg, db)
	if err != nil {
		return err
	}
	if dashboard != nil {
		defer func() {
			if dashboard.Close() != nil {
				err = errors.Join(err, errors.New("dashboard close failed"))
			}
		}()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Record successful initialization before serving either interface.
	if cfg.grant.Collectors != nil && !bound {
		if err := bindCollectorLedger(ctx, root, cfg.grant); err != nil {
			return err
		}
	}
	// Do not publish the previous identity's data during a failed startup.
	// After this check neither origin uses the private listener or WhoIs.
	if withOrigins {
		stop, startErr := runOrigins(ctx, root, cfg, db)
		if startErr != nil {
			return startErr
		}
		defer func() { err = errors.Join(err, stop()) }()
	}
	if cfg.tls != nil {
		ln = tls.NewListener(ln, cfg.tls)
	}
	worker, stopWorker := context.WithCancel(ctx)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		db.MaintainHistory(worker, func() { log.Print("link history maintenance delayed") })
	}()
	defer func() { stopWorker(); <-drained }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if endpoint.check != nil {
		if err := endpoint.check(ctx); err != nil {
			return err
		}
	}
	if err := ready(); err != nil {
		return err
	}
	if dashboard != nil && dashboard.center != nil {
		done := make(chan struct{})
		go func() { defer close(done); dashboard.center.Run(worker) }()
		defer func() { stopWorker(); <-done }()
	}
	if dashboard != nil && dashboard.source != nil && (dashboard.usage != nil || dashboard.center != nil) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			server.MonitorRelayUsage(worker, dashboard.source, dashboard.usage, func() {
				log.Print("private relay usage sample unavailable")
			}, dashboard.center)
		}()
		defer func() { stopWorker(); <-done }()
	}
	if cfg.grant.HostCollector != nil && dashboard != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			server.RunHostCollector(worker, cfg.grant, db, dashboard.accounts)
		}()
		defer func() { stopWorker(); <-done }()
	}
	handedOff = true
	return endpoint.serve(ctx, ln, handler)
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
