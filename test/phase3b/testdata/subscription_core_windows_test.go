//go:build windows && integration && androidapp && with_gvisor && ts_omit_logtail && observer_subscription && !no_tailscale

// Offline control for the uninstrumented Android app. The fixture passes a
// short-lived loopback capability over stdin, never a user subscription.
package core

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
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

// An application can refresh an ordinary ephemeral outbound without any
// inbound. Exercise the full executor, then deterministically invoke the
// same Close the old wrapper's finalizer would run. No authentication link
// or raw log line is exported. All profiles are local synthetic fixtures.
func TestObserverEphemeralRefresh(t *testing.T) {
	for _, k := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(k, "")
	}
	var port uint16
	var ip string
	if n, err := fmt.Fscanln(os.Stdin, &port, &ip); err != nil || n != 2 || port < 1024 {
		t.Fatal("control endpoint")
	}
	dst, err := netip.ParseAddr(ip)
	if err != nil || !netip.MustParsePrefix("100.64.0.0/10").Contains(dst) {
		t.Fatal("synthetic endpoint")
	}
	log.SetLevel(log.SILENT)
	events := log.Subscribe()
	var exits, failed atomic.Int32
	barriers := make(chan struct{}, 8)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for ev := range events {
			switch {
			case ev.Payload == "fixture: drained":
				barriers <- struct{}{}
			case strings.HasSuffix(ev.Payload, "logged out ephemeral node on shutdown"):
				exits.Add(1)
			case strings.Contains(ev.Payload, "failed to log out ephemeral node on shutdown"):
				failed.Add(1)
			}
		}
	}()
	defer func() { log.UnSubscribe(events); <-drained }()
	check := func(want int32) {
		t.Helper()
		log.Debugln("fixture: drained")
		select {
		case <-barriers:
		case <-time.After(3 * time.Second):
			t.Fatal("undrained observer")
		}
		if want == 0 && exits.Load() > 0 {
			fmt.Println("EPHEMERAL unexpected_logout=true")
		}
		if exits.Load() != want || failed.Load() != 0 {
			t.Fatal("premature or missing logout")
		}
	}
	home := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(home)
	stopped := false
	defer func() {
		if !stopped {
			handleShutdown()
		}
		if c := cachefile.Cache(); c.DB != nil && (c.DB.Path() != C.Path.Cache() || c.Close() != nil) {
			t.Error("private cache cleanup")
		}
	}()
	const base = `mode: rule
allow-lan: false
log-level: silent
proxies:
  - name: ObserverApp
    type: tailscale
    hostname: observer-app-3b
    ephemeral: true
    accept-routes: false
    control-url: "http://127.0.0.1:%d"
%srules:
  - MATCH,DIRECT
`
	const enabled = "    observer:\n      enabled: true\n      mode: passive\n      server: https://observer.invalid\n"
	path := filepath.Join(t.TempDir(), "profile.yaml")
	probe := func(p C.Proxy, seq int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 14*time.Second)
		defer cancel()
		tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != net.JoinHostPort(ip, "8080") {
				return nil, errors.New("unapproved endpoint")
			}
			return p.DialContext(ctx, &C.Metadata{NetWork: C.TCP, DstIP: dst, DstPort: 8080})
		}}
		defer tr.CloseIdleConnections()
		req, e := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s:8080/check/%d", ip, seq), nil)
		if e != nil {
			t.Fatal("check request")
		}
		resp, e := tr.RoundTrip(req)
		if e != nil || resp.Body.Close() != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("profile probe %d", seq)
		}
	}
	var old C.Proxy
	for i, observer := range []string{"", enabled, ""} {
		if os.WriteFile(path, []byte(fmt.Sprintf(base, port, observer)), 0600) != nil {
			t.Fatal("local profile")
		}
		params := &SetupParams{Base: &SetupBase{Path: path, Overlay: "log-level: silent"}}
		if err := applyConfig(params); err != nil {
			t.Fatal("refresh failed")
		}
		active := requireLocalProfile(t, currentConfig)
		if active == old || tunnel.Proxies()["ObserverApp"] != active {
			t.Fatal("refresh not committed")
		}
		if i == 0 {
			probe(active, 0)
		} else {
			probe(active, i*2-1)
			if err := old.Close(); err != nil {
				t.Fatal("late close")
			}
			check(0)
			probe(active, i*2)
		}
		old = active
	}
	handleShutdown()
	stopped = true
	check(1)
	fmt.Println("EPHEMERAL early_logout=0 final_logout=1")
}

// Check the merged observer fields independently of the successful port
// change. Silence by itself cannot distinguish refusal from a lost option.
func requireSubscriptionBinding(t *testing.T, base *SetupBase, stage int, control, echo uint16, digest string) {
	t.Helper()
	doc, err := mergeProfileBase(base)
	raw := config.DefaultRawConfig()
	if err != nil || doc.Decode(raw) != nil || raw.AllowLan || len(raw.Proxy) != 1 || len(raw.Rule) != 1 || raw.Rule[0] != "MATCH,DIRECT" {
		t.Fatal("unexpected merged subscription scope")
	}
	var o outbound.TailscaleOption
	d := structure.NewDecoder(structure.Option{TagName: "proxy", WeaklyTypedInput: true, KeyReplacer: structure.DefaultKeyReplacer})
	if d.Decode(raw.Proxy[0], &o) != nil || o.Name != "ObserverApp" || o.Hostname != "observer-app-3b" || !o.Ephemeral ||
		o.StateDir != "" || o.AuthKey != "" || o.DialerProxy != "" || o.ExitNode != "" || o.AcceptRoutes == nil || *o.AcceptRoutes ||
		o.ControlURL != fmt.Sprintf("http://127.0.0.1:%d", control) || o.Observer == nil {
		t.Fatal("unexpected merged subscription outbound")
	}
	ports := []string{":26481", ":26482"}
	switch stage {
	case 1:
		ports[1] = ":26483"
	case 3:
		ports = ports[:1]
	}
	if len(o.Inbounds) != len(ports) {
		t.Fatal("unexpected inbound count")
	}
	for i, rule := range o.Inbounds {
		if rule.Network != "tcp" || rule.Listen != ports[i] || rule.Target != fmt.Sprintf("127.0.0.1:%d", echo) ||
			rule.Funnel || rule.AllowLAN || rule.MaxConnections != 2 || rule.IdleTimeout != 12 {
			t.Fatal("unexpected merged inbound")
		}
	}
	if stage != 1 {
		if *o.Observer != (outbound.TailscaleObserverOption{}) || digest != fmt.Sprintf("%x", [32]byte{}) {
			t.Fatal("disabled profile retained observer settings")
		}
		return
	}
	a := o.Observer
	if !a.Enabled || a.Validate() != nil || a.Mode != "passive" || a.Transport != "tailnet" || a.Token == "" ||
		a.TokenRef != "" || a.BootstrapToken != "" || a.PublicFallbackEnabled || a.PublicFallbackURL != "" || a.PublicBackupURL != "" {
		t.Fatal("direct profile delivery options changed")
	}
	got := sha256.Sum256([]byte(strings.Join([]string{a.Server, a.ServerNodeID, a.ServerTailnetIP, a.Token}, "\x00")))
	if fmt.Sprintf("%x", got) != digest {
		t.Fatal("direct binding changed during merge")
	}
}

func TestObserverSubscription(t *testing.T) {
	for _, k := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(k, "")
	}
	log.SetLevel(log.SILENT)
	home := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(home)
	defer func() {
		handleShutdown()
		c := cachefile.Cache()
		if c.DB != nil && (c.DB.Path() != C.Path.Cache() || c.Close() != nil) {
			t.Error("private cache cleanup")
		}
	}()
	in := bufio.NewReader(os.Stdin)
	var port, control, target uint16
	var capability string
	if n, err := fmt.Fscanln(in, &port, &control, &target, &capability); n != 4 || err != nil || min(port, control, target) < 1024 || !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(capability) {
		t.Fatal("private fixture input")
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/%s/observer.yaml", port, capability)
	path := filepath.Join(t.TempDir(), "observer.yaml")
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	var prev C.Proxy
	for i := 0; i < 4; i++ {
		var want int
		var digest, binding string
		if n, err := fmt.Fscanln(in, &want, &digest, &binding); n != 3 || err != nil || want != i {
			t.Fatal("profile order")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		r, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			cancel()
			t.Fatal("profile request")
		}
		res, err := tr.RoundTrip(r)
		if err != nil {
			cancel()
			t.Fatal("private source unavailable")
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, 4097))
		err = errors.Join(err, res.Body.Close())
		cancel()
		if err != nil || res.StatusCode != http.StatusOK || len(raw) > 4096 || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest || os.WriteFile(path, raw, 0600) != nil {
			t.Fatal("profile download")
		}
		clear(raw)
		if handleValidateConfig(PathParams{Path: path}) != nil {
			t.Fatal("profile validation")
		}
		params := &SetupParams{Base: &SetupBase{Path: path, Overlay: "log-level: silent"}}
		requireSubscriptionBinding(t, params.Base, i, control, target, binding)
		candidate, err := loadSetupConfig(params)
		if err != nil {
			t.Fatal("profile preview")
		}
		preview := requireLocalProfile(t, candidate)
		if preview.Close() != nil {
			t.Fatal("preview cleanup")
		}
		if err := applyConfig(params); err != nil {
			t.Fatal("apply profile")
		}
		active := requireLocalProfile(t, currentConfig)
		if active == prev || active == preview || tunnel.Proxies()["ObserverApp"] != active {
			t.Fatal("profile not committed")
		}
		prev = active
		if _, err := fmt.Fprintln(os.Stdout, "APPLIED", i); err != nil {
			t.Fatal("profile confirmation")
		}
	}
	if _, err := in.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected input")
	}
}
