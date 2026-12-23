package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// OriginEndpoint describes one listener on a dedicated, internal Docker
// network. The caller must isolate the network from every other workload.
type OriginEndpoint struct {
	Host      string         `json:"host"`
	Interface string         `json:"interface"`
	Listen    netip.AddrPort `json:"listen"`
	Connector netip.Addr     `json:"connector"`
}

type OriginConfig struct {
	Web       *OriginEndpoint `json:"web,omitempty"`
	Telemetry *OriginEndpoint `json:"telemetry,omitempty"`
}

var ErrOrigin = errors.New("invalid or unavailable isolated origin")

func (e OriginEndpoint) valid(cfg PrivateConfig) bool {
	target := ingest.Target(cfg.Namespace)
	ip := e.Listen.Addr()
	return target != nil && protocol.ValidTunnelHost(e.Host) && !strings.EqualFold(target.Hostname(), e.Host) &&
		protocol.ValidMachineName(e.Interface) && len(e.Interface) <= 15 && e.Interface != "lo" &&
		ip.Is4() && ip.IsPrivate() && e.Listen.Port() >= 1024 && e.Connector.Is4() && e.Connector.IsPrivate() &&
		ip != e.Connector && netip.PrefixFrom(ip, 29).Contains(e.Connector)
}

func (o OriginConfig) Validate(cfg PrivateConfig) error {
	if cfg.HostServer {
		return ErrOrigin
	}
	w, t := o.Web, o.Telemetry
	if w != nil && !w.valid(cfg) || t != nil && !t.valid(cfg) ||
		w != nil && t != nil && (w.Listen == t.Listen || w.Host == t.Host) {
		return ErrOrigin
	}
	return nil
}

func matchesSocket(local, remote net.Addr, e OriginEndpoint) bool {
	dst, ok := local.(*net.TCPAddr)
	src, valid := remote.(*net.TCPAddr)
	return ok && valid && dst != nil && src != nil && dst.AddrPort() == e.Listen && src.Port > 0 && src.AddrPort().Addr() == e.Connector
}

// Trust the socket, never a forwarded address. Require the edge HTTPS signal
// as an additional rejection condition. It grants no identity or privileges.
func guardOrigin(e OriginEndpoint, next http.Handler, web bool) http.Handler {
	limit := webBudget{max: 300, period: time.Minute}
	if !web {
		limit.max = 300
		limit.period = time.Second
	}
	busy := make(chan struct{}, 4)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !matchesSocket(local, net.TCPAddrFromAddrPort(remote), e) ||
			r.TLS != nil || r.Host != e.Host || !singleHeader(r, "X-Forwarded-Proto", "https") ||
			r.URL.IsAbs() || r.URL.Host != "" || r.URL.User != nil || r.URL.Opaque != "" || r.URL.RawPath != "" ||
			r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.Fragment != "" || r.RequestURI != r.URL.Path ||
			path.Clean(r.URL.Path) != r.URL.Path || strings.ContainsAny(r.URL.Path, "\\%") ||
			len(r.Header.Values("Upgrade")) > 0 || len(r.Trailer) > 0 {
			http.Error(w, "origin rejected", http.StatusForbidden)
			return
		}
		if !limit.allow(time.Now()) {
			slowDown(w)
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			slowDown(w)
			return
		}
		// Forward only the headers used by application authentication and decoding.
		req := r.WithContext(r.Context())
		req.Header = make(http.Header)
		for _, key := range []string{"Authorization", "Cookie", "Origin", "X-Observer-Web", "X-CSRF-Token", "Content-Type", "Content-Encoding"} {
			for _, v := range r.Header.Values(key) {
				req.Header.Add(key, v)
			}
		}
		if r.Method != http.MethodPost && (r.ContentLength != 0 || len(r.TransferEncoding) != 0) ||
			web && r.ContentLength > 2048 || !web && r.ContentLength > protocol.MaxCompressedBatchBytes {
			http.Error(w, "invalid body", http.StatusRequestEntityTooLarge)
			return
		}
		if web {
			w.Header().Set("Strict-Transport-Security", "max-age=86400")
		}
		next.ServeHTTP(w, req)
	})
}

type connectorListener struct {
	net.Listener
	endpoint OriginEndpoint
	slots    chan struct{}
}
type originConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *originConn) Close() error {
	c.once.Do(c.release)
	return c.Conn.Close()
}
func (l *connectorListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if matchesSocket(c.LocalAddr(), c.RemoteAddr(), l.endpoint) {
			select {
			case l.slots <- struct{}{}:
				return &originConn{Conn: c, release: func() { <-l.slots }}, nil
			default:
			}
		}
		if c.Close() != nil {
			return nil, ErrOrigin
		}
	}
}

// Origins contains only the resources needed by the limited listeners. It
// has no tsnet dependency and never forwards to the private HTTP handler.
type Origins struct {
	DB           *storage.Store
	Private      PrivateConfig
	Assets       fs.FS
	OpenAccounts func(context.Context, string) (*storage.WebAuth, error)
}

type originRun struct {
	endpoint OriginEndpoint
	stop     context.CancelFunc
	done     chan struct{}
	err      error
}

func (s *originRun) close() error {
	if s == nil {
		return nil
	}
	s.stop()
	<-s.done
	return s.err
}

type originBinder func(context.Context, OriginEndpoint) (net.Listener, error)

func (o *Origins) start(parent context.Context, e OriginEndpoint, web bool, bind originBinder) (*originRun, error) {
	if !e.valid(o.Private) || o.DB == nil || parent.Err() != nil {
		return nil, ErrOrigin
	}
	var next http.Handler
	var accounts *storage.WebAuth
	var err error
	if web {
		if o.OpenAccounts == nil {
			return nil, ErrOrigin
		}
		accounts, err = o.OpenAccounts(parent, e.Host)
		if err != nil || accounts == nil {
			return nil, ErrOrigin
		}
		next, err = originDashboard(parent, o.DB, o.Private, e.Host, accounts, o.Assets)
		if err != nil {
			return nil, errors.Join(ErrOrigin, accounts.Close())
		}
	} else if !o.Private.Fallback.boundTo(o.DB, o.Private) {
		return nil, ErrOrigin
	}
	ln, err := bind(parent, e)
	if err != nil {
		if accounts != nil {
			return nil, errors.Join(ErrOrigin, accounts.Close())
		}
		return nil, ErrOrigin
	}
	ctx, cancel := context.WithCancel(parent)
	run := &originRun{endpoint: e, stop: cancel, done: make(chan struct{})}
	var grants *grantSet
	if !web {
		grants = o.Private.Fallback.enable(e.Host)
		next = o.Private.Fallback.batchOnly(grants)
	}
	srv := &http.Server{Handler: guardOrigin(e, next, web), ErrorLog: log.New(io.Discard, "", 0),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10, DisableGeneralOptionsHandler: true,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		defer close(run.done)
		defer cancel()
		served := make(chan error, 1)
		go func() { served <- srv.Serve(&connectorListener{ln, e, make(chan struct{}, 32)}) }()
		select {
		case <-served:
			run.err = ErrOrigin
			cancel()
		case <-ctx.Done():
		}
		if grants != nil {
			o.Private.Fallback.disable(grants)
		}
		drain, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := srv.Shutdown(drain); err != nil {
			run.err = errors.Join(run.err, ErrOrigin, srv.Close())
		}
		if run.err == nil {
			if err := <-served; !errors.Is(err, http.ErrServerClosed) {
				run.err = ErrOrigin
			}
		}
		if accounts != nil {
			run.err = errors.Join(run.err, accounts.Close())
		}
	}()
	return run, nil
}

// Run reloads trusted, local configuration. Missing or unreadable input fails
// closed. Unchanged listeners retain their own sessions and rate limits.
// A failure is reported through notify and never cancels the private service.
func (o *Origins) Run(ctx context.Context, load func(context.Context) (OriginConfig, error), notify func(string)) error {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	return o.supervise(ctx, load, notify, tick.C, listenOrigin)
}

func (o *Origins) supervise(ctx context.Context, load func(context.Context) (OriginConfig, error), notify func(string), ticks <-chan time.Time, bind originBinder) error {
	if load == nil || notify == nil || bind == nil {
		return ErrOrigin
	}
	var active [2]*originRun
	var failed, applied bool
	for {
		changed := !applied
		cfg, err := load(ctx)
		if err != nil || cfg.Validate(o.Private) != nil {
			cfg = OriginConfig{}
			err = ErrOrigin
		}
		// Close all changed sockets before binding their replacements. This
		// also handles a port exchange without an intermediate failed reload.
		desired := [2]*OriginEndpoint{cfg.Web, cfg.Telemetry}
		for i, ep := range desired {
			if current := active[i]; current != nil {
				if ep != nil && current.endpoint == *ep {
					select {
					case <-current.done:
					default:
						continue
					}
				}
				changed = true
				if current.close() != nil {
					err = ErrOrigin
				}
				active[i] = nil
			}
		}
		for i, ep := range desired {
			if active[i] == nil && ep != nil && ctx.Err() == nil {
				changed = true
				started, e := o.start(ctx, *ep, i == 0, bind)
				if e != nil {
					err = ErrOrigin
					continue
				}
				active[i] = started
			}
		}
		if err != nil && !failed {
			notify("Origin configuration or listener unavailable")
		}
		if err == nil && (failed || changed) {
			notify("Origin configuration applied")
		}
		applied = true
		failed = err != nil
		select {
		case <-ctx.Done():
			return errors.Join(active[0].close(), active[1].close())
		case <-ticks:
		}
	}
}
