//go:build linux && integration && observer_web

// Command tunnelcheck is a short-lived, synthetic integration fixture. It
// does not load a production configuration, account, tsnet identity or queue.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/web"
)

var errCheck = errors.New("synthetic origin check failed")

type testData struct {
	Web, Telemetry     server.OriginEndpoint
	WebOn, TelemetryOn bool
	Password, Token    string
	Batch              protocol.TelemetryBatch
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	deadline, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	if err := run(deadline, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Synthetic origin check incomplete.")
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) < 1 || os.Geteuid() == 0 || os.Geteuid() == 65534 {
		return errCheck
	}
	if args[0] == "bridge" {
		return runBridge(ctx, args[1:])
	}
	// A single random key exists only in the lifecycle supervisor and the two
	// disposable programs. Plain credentials are never terminal or log output.
	in, err := os.Stdin.Stat()
	if err != nil || in.Mode()&os.ModeNamedPipe == 0 {
		return errCheck
	}
	var key [32]byte
	defer clear(key[:])
	if _, err := io.ReadFull(os.Stdin, key[:]); err != nil || key == [32]byte{} {
		return errCheck
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	switch args[0] {
	case "serve":
		if len(args) != 6 {
			return errCheck
		}
		out, err := os.Stdout.Stat()
		if err != nil || out.Mode()&os.ModeNamedPipe == 0 {
			return errCheck
		}
		return fixture(ctx, args[1:], seal)
	case "local", "edge":
		if len(args) != 1 {
			return errCheck
		}
		line, err := bufio.NewReaderSize(os.Stdin, 8192).ReadSlice('\n')
		if err != nil {
			return err
		}
		encrypted, err := base64.RawStdEncoding.DecodeString(string(bytes.TrimSpace(line)))
		if err != nil {
			return err
		}
		plain, err := seal.Open(nil, nil, encrypted, nil)
		if err != nil {
			return err
		}
		defer clear(plain)
		var data testData
		if json.Unmarshal(plain, &data) != nil {
			return errCheck
		}
		return checkRoutes(ctx, &data, args[0] == "edge")
	}
	return errCheck
}

func endpoints(args []string) (testData, error) {
	ip, e1 := netip.ParseAddr(args[0])
	peer, e2 := netip.ParseAddr(args[1])
	if e1 != nil || e2 != nil || args[2] == args[3] || !protocol.ValidTunnelHost(args[2]) || !protocol.ValidTunnelHost(args[3]) {
		return testData{}, errCheck
	}
	v := testData{
		Web:       server.OriginEndpoint{Host: args[2], Interface: "eth0", Listen: netip.AddrPortFrom(ip, 19081), Connector: peer},
		Telemetry: server.OriginEndpoint{Host: args[3], Interface: "eth0", Listen: netip.AddrPortFrom(ip, 19082), Connector: peer},
	}
	switch args[4] {
	case "both":
		v.WebOn, v.TelemetryOn = true, true
	case "web":
		v.WebOn = true
	case "upload":
		v.TelemetryOn = true
	case "none":
	default:
		return testData{}, errCheck
	}
	return v, nil
}

func fixture(parent context.Context, args []string, aead cipher.AEAD) (err error) {
	d, err := endpoints(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	dir, err := os.MkdirTemp("/tmp", "observer-synthetic-")
	if err != nil {
		return err
	}
	// /tmp is a private noexec tmpfs removed with the disposable container.
	db, err := storage.Open(ctx, filepath.Join(dir, "demo.sqlite"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	primary := rand.Text()
	agent := "fixture"
	ns := protocol.NamespaceBinding{ServerNodeID: "demo-server", TailnetID: "demo-net", LocalNodeID: "demo-device",
		InstanceID: "demo-instance", ServerURL: "http://100.64.0.2:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	cfg := server.PrivateConfig{Namespace: ns, AgentID: agent, ReaderNodeID: "demo-reader", AgentDigest: sha256.Sum256([]byte(primary)),
		ReaderDigest: sha256.Sum256([]byte(rand.Text())), WhoIs: func(_ context.Context, remote string) (string, error) {
			if remote != "100.64.0.3:1234" {
				return "", errCheck
			}
			return ns.LocalNodeID, nil
		}}
	cfg.Fallback = server.NewFallbackAccess(db, cfg)
	private, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		return err
	}
	// There is no private socket. This is the only test process allowed to
	// register a synthetic source. All public requests hit production handlers.
	internal := func(path string, body any, code int, into any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, ns.ServerURL+path, bytes.NewReader(raw))
		r.RemoteAddr = "100.64.0.3:1234"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+primary)
		w := httptest.NewRecorder()
		private.ServeHTTP(w, r)
		if w.Code != code {
			return errCheck
		}
		if into != nil {
			return json.Unmarshal(w.Body.Bytes(), into)
		}
		return nil
	}
	binding := protocol.TailnetBinding{NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, TailnetIPv4: "100.64.0.3", ControlURL: "https://controlplane.tailscale.com"}
	reg := protocol.Registration{SchemaVersion: protocol.CurrentSchemaVersion, AgentID: agent, InstanceID: ns.InstanceID, Binding: binding, TargetNamespaceKey: ns.Key()}
	if err := internal("/api/v1/agents/register", reg, 204, nil); err != nil {
		return err
	}
	d.Batch = protocol.TelemetryBatch{SchemaVersion: protocol.CurrentSchemaVersion, BatchID: "demo", SentAt: time.Now().UTC(), TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: agent, InstanceID: ns.InstanceID, SessionID: "demo-session", Sequence: 1},
		Node: protocol.NodeSnapshot{Binding: binding, AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive,
			Capabilities: protocol.Capabilities{CanReadPathKind: true}, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}
	if err := internal("/api/v1/telemetry/batch", &d.Batch, 200, nil); err != nil {
		return err
	}
	d.Batch.IdempotencyKey.Sequence = 2
	d.Batch.BatchID = "demo-second"
	d.Batch.SentAt = time.Now().UTC()
	var routes server.OriginConfig
	assets, err := web.Assets()
	if err != nil {
		return err
	}
	open := func(ctx context.Context, host string) (*storage.WebAuth, error) {
		return storage.OpenWebAuth(ctx, filepath.Join(dir, "view.sqlite"), server.OriginWebScope(cfg, host))
	}
	if d.WebOn {
		routes.Web = &d.Web
		accounts, err := open(ctx, d.Web.Host)
		if err != nil {
			return err
		}
		d.Password = "A4!" + rand.Text() + rand.Text()
		if err := errors.Join(server.InitializePublicWeb(ctx, accounts, cfg, d.Web.Host, "viewer", []byte(d.Password)), accounts.Close()); err != nil {
			return err
		}
	}
	if d.TelemetryOn {
		routes.Telemetry = &d.Telemetry
	}
	if err := routes.Validate(cfg); err != nil {
		return err
	}
	origins := server.Origins{DB: db, Private: cfg, Assets: assets, OpenAccounts: open}
	state := make(chan bool, 1)
	done := make(chan error, 1)
	go func() {
		done <- origins.Run(ctx, func(context.Context) (server.OriginConfig, error) { return routes, nil }, func(msg string) {
			select {
			case state <- msg == "Origin configuration applied":
			case <-ctx.Done():
			}
		})
	}()
	defer func() { cancel(); err = errors.Join(err, <-done) }()
	select {
	case ok := <-state:
		if !ok {
			return errCheck
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	var grant ingest.FallbackGrant
	want := 403
	if d.TelemetryOn {
		want = 200
	}
	var dst any
	if d.TelemetryOn {
		dst = &grant
	}
	if err := internal("/api/v1/telemetry/fallback", map[string]string{"host": d.Telemetry.Host}, want, dst); err != nil {
		return err
	}
	if d.TelemetryOn {
		if grant.Host != d.Telemetry.Host || grant.Namespace != ns.Key() || grant.Agent != agent || len(grant.Token) != 64 {
			return errCheck
		}
		d.Token = grant.Token
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	defer clear(raw)
	if _, err := fmt.Fprintln(os.Stdout, base64.RawStdEncoding.EncodeToString(aead.Seal(nil, nil, raw, nil))); err != nil {
		return err
	}
	// EOF or a fixed one-byte stop request ends the check. Never accept shell
	// commands or account material through this interface.
	stopped := make(chan bool, 1)
	go func() { var b [1]byte; _, err := io.ReadFull(os.Stdin, b[:]); stopped <- err == nil && b[0] == '!' }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ok := <-stopped:
		if !ok {
			return errCheck
		}
	}
	if d.TelemetryOn {
		first, err := db.Nodes(ctx, ns.TailnetID)
		if err != nil || len(first) != 1 || first[0].ReceivedAt == nil {
			return errCheck
		}
		if err := internal("/api/v1/telemetry/batch", &d.Batch, 200, nil); err != nil {
			return err
		}
		after, err := db.Nodes(ctx, ns.TailnetID)
		if err != nil || len(after) != 1 || after[0].ReceivedAt == nil || !first[0].ReceivedAt.Equal(*after[0].ReceivedAt) {
			return errCheck
		}
	}
	return nil
}
