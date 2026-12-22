//go:build (windows || android) && integration && androidapp && with_gvisor && ts_omit_logtail && !no_tailscale

// Mount into the pinned FlClash core with go test -overlay. Only the local
// fixture supplies the exact profile digest and the three loopback ports.
// No personal subscription, state directory or production control is used.
package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/metacubex/mihomo/adapter/outbound"
	"github.com/metacubex/mihomo/common/structure"
	"github.com/metacubex/mihomo/component/profile/cachefile"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/tunnel"
)

func TestObserverMobileStage(t *testing.T) {
	runMobileStage(t, false)
}

func TestObserverMobileReload(t *testing.T) {
	runMobileStage(t, true)
}

func runMobileStage(t *testing.T, reload bool) {
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(name, "")
	}
	log.SetLevel(log.SILENT)
	home := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(home)
	var source, control, echo uint16
	var digest string
	if n, err := fmt.Fscanln(os.Stdin, &source, &control, &echo, &digest); err != nil || n != 4 || len(digest) != 64 ||
		source < 1024 || control < 1024 || echo < 1024 || source == control || source == echo || control == echo {
		t.Fatal("missing private fixture input")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/observer.yaml", source), nil)
	if err != nil {
		t.Fatal("profile request")
	}
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	res, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal("fixture unavailable")
	}
	buf, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if errors.Join(err, res.Body.Close()) != nil || len(buf) > 4096 || res.StatusCode != http.StatusOK || fmt.Sprintf("%x", sha256.Sum256(buf)) != digest {
		t.Fatal("fixture mismatch")
	}
	path := filepath.Join(t.TempDir(), "observer.yaml")
	if os.WriteFile(path, buf, 0600) != nil || handleValidateConfig(PathParams{Path: path}) != nil {
		t.Fatal("profile validation")
	}
	doc, err := mergeProfileBase(&SetupBase{Path: path, Overlay: "{}"})
	if err != nil {
		t.Fatal("merge failed")
	}
	raw := config.DefaultRawConfig()
	if doc.Decode(raw) != nil || len(raw.Proxy) != 1 || len(raw.Rule) != 1 || raw.Rule[0] != "MATCH,DIRECT" || raw.AllowLan {
		t.Fatal("scope changed")
	}
	var o outbound.TailscaleOption
	decoder := structure.NewDecoder(structure.Option{TagName: "proxy", WeaklyTypedInput: true, KeyReplacer: structure.DefaultKeyReplacer})
	if decoder.Decode(raw.Proxy[0], &o) != nil || o.Hostname != "observer-app-3b" || o.Name != "ObserverApp" || !o.Ephemeral || o.StateDir != "" || o.AuthKey != "" || o.ControlURL != fmt.Sprintf("http://127.0.0.1:%d", control) || o.Observer == nil || o.Observer.Enabled || len(o.Inbounds) != 2 {
		t.Fatal("proxy changed")
	}
	for i, r := range o.Inbounds {
		if r.Listen != fmt.Sprintf(":%d", 26481+i) || r.Network != "tcp" || r.Target != fmt.Sprintf("127.0.0.1:%d", echo) || r.MaxConnections != 2 || r.IdleTimeout != 12 || r.Funnel || r.AllowLAN {
			t.Fatal("inbound changed")
		}
	}
	if reload {
		runStagedReload(t, path, buf)
		return
	}
	out, err := outbound.NewTailscale(o)
	if err != nil {
		t.Fatal("outbound startup")
	}
	defer func() {
		if out.Close() != nil {
			t.Error("outbound shutdown")
		}
	}()
	var extra [1]byte
	if n, err := os.Stdin.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatal("invalid fixture stop")
	}
}

// Check the effective, merged settings before using the app's apply path,
// including controller and proxy listeners that the executor can recreate.
func requireLocalProfile(t *testing.T, cfg *config.Config) C.Proxy {
	t.Helper()
	if cfg == nil || cfg.General == nil || cfg.Controller == nil {
		t.Fatal("missing profile settings")
	}
	g, c := cfg.General, cfg.Controller
	if g.AllowLan || g.Tun.Enable || g.GeoAutoUpdate || g.Port != 0 || g.SocksPort != 0 ||
		g.RedirPort != 0 || g.TProxyPort != 0 || g.MixedPort != 0 || g.TuicServer.Enable ||
		g.ShadowSocksConfig != "" || g.VmessConfig != "" || c.ExternalController != "" ||
		c.ExternalControllerTLS != "" || c.ExternalControllerPipe != "" || c.ExternalControllerUnix != "" ||
		c.ExternalUI != "" || c.ExternalDohServer != "" || cfg.DNS.Enable || cfg.NTP.Enable ||
		cfg.IPTables.Enable || len(cfg.Tunnels) != 0 || len(cfg.Listeners) != 0 || isRunning.Load() {
		t.Fatal("unexpected reload scope")
	}
	p := cfg.Proxies["ObserverApp"]
	if p == nil || p.Type() != C.Tailscale {
		t.Fatal("missing profile outbound")
	}
	return p
}

func runStagedReload(t *testing.T, path string, profile []byte) {
	t.Helper()
	const disabled = "    observer:\n      enabled: false\n"
	const enabled = "    observer:\n      enabled: true\n      mode: passive\n      server: https://observer.invalid\n"
	if bytes.Count(profile, []byte(disabled)) != 1 {
		t.Fatal("unexpected monitor fixture")
	}
	// applyConfig opens the process-wide selector cache. Shutdown releases
	// inbound ownership but leaves this file open for subsequent profiles.
	// This isolated test process owns only the cache in its temporary home.
	stopped := false
	defer func() {
		if !stopped {
			handleShutdown()
		}
		c := cachefile.Cache()
		if c.DB == nil || c.DB.Path() != C.Path.Cache() {
			t.Error("unexpected staged cache")
			return
		}
		if err := c.Close(); err != nil {
			t.Error("staged cache close")
		}
	}()
	ack := func(round int) {
		if _, err := fmt.Println("OBSERVER_RELOAD", round); err != nil {
			t.Fatal("reload receipt")
		}
	}
	step := func(round int) {
		var data [1]byte
		if _, err := io.ReadFull(os.Stdin, data[:]); err != nil || data[0] != byte(round) {
			t.Fatal("reload order")
		}
	}
	retired := func(old C.Proxy) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := old.DialContext(ctx, &C.Metadata{}); err == nil || err.Error() != "tailscale profile is not active" {
			t.Fatal("profile not retired")
		}
		if err := old.Close(); err != nil {
			t.Fatal("stale profile cleanup")
		}
	}
	var previous C.Proxy
	for round, replacement := range []string{disabled, enabled, disabled, ""} {
		step(round)
		text := bytes.Replace(profile, []byte(disabled), []byte(replacement), 1)
		if os.WriteFile(path, text, 0600) != nil {
			t.Fatal("profile refresh")
		}
		// The discarded parse must be inert. Commit via FlClash's real
		// setup routine, without starting an app listener or system VPN.
		params := &SetupParams{Base: &SetupBase{Path: path, Overlay: "log-level: silent"}}
		candidate, err := loadSetupConfig(params)
		if err != nil {
			t.Fatal("profile preview")
		}
		preview := requireLocalProfile(t, candidate)
		retired(preview)
		if err := applyConfig(params); err != nil {
			t.Fatal("app rejected profile")
		}
		next := requireLocalProfile(t, currentConfig)
		if next == previous || next == preview || tunnel.Proxies()["ObserverApp"] != next {
			t.Fatal("profile did not commit")
		}
		if previous != nil {
			retired(previous)
		}
		previous = next
		ack(round)
	}
	step(4)
	handleShutdown()
	stopped = true
	if currentConfig != nil || isRunning.Load() {
		t.Fatal("app retained profile")
	}
	retired(previous)
	ack(4)
	var extra [1]byte
	if n, err := os.Stdin.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatal("unexpected reload command")
	}
}
