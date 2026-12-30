package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	webPrefix   = "/api/web/v1/"
	cookieHTTP  = "observer_private_a"
	cookieHTTPS = "__Host-observer_private_c"
)

type dashboardAPI struct {
	cfg                     PrivateConfig
	db                      *storage.Store
	accounts                *storage.WebAuth
	assets                  fs.FS
	host, origin, cookie    string
	secure                  bool
	public                  bool
	now                     func() time.Time
	sessions                webSessions
	apiLimit, passwordLimit webBudget
	historyLimit            webBudget
	topologyRead            sync.Mutex
	passwordBusy            chan struct{}
}

// WebScope pins the account store to this private target and approved reader.
func WebScope(cfg PrivateConfig) string {
	sum := sha256.Sum256([]byte("observer/web/v1/" + cfg.Namespace.Key() + "/" + cfg.ReaderNodeID))
	return hex.EncodeToString(sum[:])
}

// NewPrivateDashboard composes disjoint browser and machine routes only for
// the persistent tsnet listener. Field checks keep the machine-only handler.
func NewPrivateDashboard(db *storage.Store, cfg PrivateConfig, accounts *storage.WebAuth, assets fs.FS) (http.Handler, error) {
	if accounts != nil {
		cfg.reportSeconds = accounts.ReportSeconds
		cfg.reports = &reportMeter{}
		cfg.periods = &samplePeriods{}
		cfg.clocks = &collectorClocks{}
		if cfg.HostCollector != nil {
			cfg.periods = &cfg.HostCollector.periods
		}
	}
	machine, err := NewPrivateHandler(db, cfg)
	if err != nil {
		return nil, err
	}
	if cfg.RelayUsage != nil && (cfg.DERP == nil || !cfg.RelayUsage.BoundTo(WebScope(cfg))) {
		return nil, errors.New("unbound private relay meter")
	}
	if accounts == nil || !accounts.BoundTo(WebScope(cfg)) || assets == nil {
		return nil, errors.New("missing private dashboard resources")
	}
	if stat, err := fs.Stat(assets, "index.html"); err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return nil, errors.New("missing dashboard entry point")
	}
	if cfg.Alerts != nil {
		if err := cfg.Alerts.bind(db, cfg); err != nil {
			return nil, err
		}
	}
	target := ingest.Target(cfg.Namespace)
	a := &dashboardAPI{cfg: cfg, db: db, accounts: accounts, assets: assets,
		host: target.Host, origin: target.Scheme + "://" + target.Host, cookie: cookieHTTP,
		secure: cfg.Namespace.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS,
		now:    time.Now, passwordBusy: make(chan struct{}, 1),
		apiLimit:      webBudget{max: 60, period: time.Minute},
		historyLimit:  historyBudget(),
		passwordLimit: webBudget{max: 5, period: time.Minute}}
	if a.secure {
		a.cookie = cookieHTTPS
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			machine.ServeHTTP(w, r)
			return
		}
		a.ServeHTTP(w, r)
	}), nil
}

func (a *dashboardAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	if a.secure {
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
	}
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if !strings.EqualFold(r.Host, a.host) || (!a.public && (r.TLS != nil) != a.secure) || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		r.URL.RawPath != "" || len(r.Header.Values("Authorization")) != 0 ||
		(len(r.Header.Values("Origin")) != 0 && !singleHeader(r, "Origin", a.origin)) {
		http.Error(w, "wrong listener", http.StatusForbidden)
		return
	}
	if !a.public {
		peer, err := a.cfg.WhoIs(r.Context(), r.RemoteAddr)
		if err != nil || peer != a.cfg.ReaderNodeID {
			http.Error(w, "peer rejected", http.StatusForbidden)
			return
		}
	}
	if !strings.HasPrefix(r.URL.Path, webPrefix) {
		a.asset(w, r)
		return
	}
	// Non-simple requests only. No preflight or cross-origin read access.
	if !singleHeader(r, "X-Observer-Web", "1") || (r.Method == http.MethodPost && !singleHeader(r, "Origin", a.origin)) {
		http.Error(w, "origin rejected", http.StatusForbidden)
		return
	}
	now := a.now()
	if !a.apiLimit.allow(now) {
		slowDown(w)
		return
	}
	if a.public {
		// Keep an explicit allowlist. New private actions never become public
		// by being added to the private switch below.
		switch r.Method + " " + r.URL.Path {
		case "GET " + webPrefix + "session":
			a.session(w, r, now)
		case "POST " + webPrefix + "login", "POST " + webPrefix + "logout":
			a.authenticate(w, r, now)
		default:
			a.read(w, r, now)
		}
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET " + webPrefix + "settings", "POST " + webPrefix + "settings", "POST " + webPrefix + "accounts",
		"GET " + webPrefix + "alerts", "POST " + webPrefix + "alerts",
		"GET " + webPrefix + "derp", "POST " + webPrefix + "derp", "POST " + webPrefix + "derp-usage",
		"GET " + webPrefix + "local-full", "POST " + webPrefix + "local-full",
		"GET " + webPrefix + "host-collector", "POST " + webPrefix + "host-collector":
		a.settings(w, r, now)
	case "GET " + webPrefix + "session":
		a.session(w, r, now)
	case "POST " + webPrefix + "setup", "POST " + webPrefix + "login", "POST " + webPrefix + "logout":
		a.authenticate(w, r, now)
	case "POST " + webPrefix + "collectors/approve", "POST " + webPrefix + "collectors/deny",
		"POST " + webPrefix + "collectors/revoke", "POST " + webPrefix + "collectors/replace":
		a.decideCollector(w, r, now)
	default:
		a.read(w, r, now)
	}
}

func singleHeader(r *http.Request, name, value string) bool {
	values := r.Header.Values(name)
	return len(values) == 1 && values[0] == value
}

func (a *dashboardAPI) asset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	var contentType string
	switch {
	case name == "":
		name = "index.html"
		contentType = "text/html; charset=utf-8"
	case name == "observer.svg":
		contentType = "image/svg+xml"
	case name == "licenses.txt" || name == "notices.txt":
		contentType = "text/plain; charset=utf-8"
	case fs.ValidPath(name) && path.Dir(name) == "assets":
		switch path.Ext(name) {
		case ".js":
			contentType = "text/javascript; charset=utf-8"
		case ".css":
			contentType = "text/css; charset=utf-8"
		}
	}
	if contentType == "" {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(a.assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if r.Method == http.MethodGet {
		if _, err := w.Write(data); err != nil {
			slog.Warn("failed to serve dashboard asset")
		}
	}
}

// One approved reader per private service. The budget cannot be multiplied
// by choosing a different username, forwarded address, cookie or IP family.
type webBudget struct {
	mu     sync.Mutex
	max    int
	period time.Duration
	hits   []time.Time
}

func (b *webBudget) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.hits) > 0 && !b.hits[0].Add(b.period).After(now) {
		b.hits = b.hits[1:]
	}
	if len(b.hits) >= b.max {
		return false
	}
	b.hits = append(b.hits, now)
	return true
}

func slowDown(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	http.Error(w, "slow down", http.StatusTooManyRequests)
}
