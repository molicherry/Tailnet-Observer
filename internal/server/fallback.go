package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// FallbackAccess is a capability shared only by this server's private issuer
// and its separately enabled batch listener. No state is saved across runs.
type FallbackAccess struct {
	db           *storage.Store
	scope, agent string
	digest       [32]byte
	collectors   *storage.CollectorAccess
	now          func() time.Time
	uploads      uploadBudget
	issueLimit   webBudget
	mu           sync.Mutex
	current      *grantSet
}

type grantSet struct {
	host     string
	byDigest map[[32]byte]accessTicket
}

type accessTicket struct {
	writer  privateWriter
	expires time.Time
}

func NewFallbackAccess(db *storage.Store, cfg PrivateConfig) *FallbackAccess {
	return &FallbackAccess{db: db, scope: WebScope(cfg), agent: cfg.AgentID, digest: cfg.AgentDigest, collectors: cfg.Collectors, now: time.Now,
		issueLimit: webBudget{max: 120, period: time.Minute}}
}

func (a *FallbackAccess) boundTo(db *storage.Store, cfg PrivateConfig) bool {
	return a != nil && db != nil && a.db == db && a.scope == WebScope(cfg) && a.agent == cfg.AgentID && a.digest == cfg.AgentDigest && a.collectors == cfg.Collectors
}

// A new listener always starts empty, including a restart on the same host.
func (a *FallbackAccess) enable(host string) *grantSet {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.current = &grantSet{host: host, byDigest: make(map[[32]byte]accessTicket)}
	return a.current
}
func (a *FallbackAccess) disable(g *grantSet) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == g {
		a.current = nil
	}
	clear(g.byDigest)
}

func (a *FallbackAccess) issue(host string, writer privateWriter) (ingest.FallbackGrant, bool) {
	var raw [32]byte
	rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
	clear(raw[:])
	digest := sha256.Sum256([]byte(token))
	a.mu.Lock()
	defer a.mu.Unlock()
	g := a.current
	if g == nil || host != g.host {
		return ingest.FallbackGrant{}, false
	}
	now := a.now()
	for key, t := range g.byDigest {
		if t.writer.agent == writer.agent || !now.Before(t.expires) {
			delete(g.byDigest, key)
		}
	}
	if len(g.byDigest) >= storage.MaxAdditionalCollectors+1 {
		return ingest.FallbackGrant{}, false
	}
	g.byDigest[digest] = accessTicket{writer: writer, expires: now.Add(ingest.FallbackLifetime)}
	return ingest.FallbackGrant{Host: host, Agent: writer.agent, Namespace: writer.ns.Key(), Token: token}, true
}

func (a *FallbackAccess) lookUp(g *grantSet, digest [32]byte) (privateWriter, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := g.byDigest[digest]
	if !ok || a.current != g || !a.now().Before(t.expires) {
		return privateWriter{}, false
	}
	return t.writer, true
}

// No public handler has this route. The sole client input is its local
// destination. All identifiers come from the already bound private writer.
func (a *privateAPI) authorizeFallback(w http.ResponseWriter, r *http.Request) {
	access := a.cfg.Fallback
	if r.URL.RawPath != "" || r.URL.ForceQuery || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Origin")) != 0 {
		http.NotFound(w, r)
		return
	}
	if !access.issueLimit.allow(access.now()) {
		slowDown(w)
		return
	}
	writer, ok := a.writer(w, r)
	if !ok {
		return
	}
	field := "host"
	if ingest.FullCollector(writer.agent) {
		http.Error(w, "private collector only", http.StatusForbidden)
		return
	}
	if ingest.EmbeddedCollector(writer.agent) {
		if writer.access == nil {
			unauthorized(w)
			return
		}
		field = "embedded_host"
	}
	host, ok := singleValue(w, r, field)
	if !ok {
		return
	}
	if !protocol.ValidTunnelHost(host) || strings.EqualFold(host, ingest.Target(writer.ns).Hostname()) {
		http.Error(w, "invalid destination", http.StatusBadRequest)
		return
	}
	var grant ingest.FallbackGrant
	err := writer.commit(r.Context(), func() error {
		ns := writer.ns
		if err := a.db.CheckRegistration(r.Context(), writer.agent, ns.InstanceID, ns.LocalNodeID, ns.TailnetID); err != nil {
			return err
		}
		if r.Context().Err() != nil {
			return r.Context().Err()
		}
		var issued bool
		grant, issued = access.issue(host, writer)
		if !issued {
			return storage.ErrCollectorDenied
		}
		return nil
	})
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, grant)
}

func (a *FallbackAccess) batchOnly(g *grantSet) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/telemetry/batch" || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Origin")) != 0 {
			http.NotFound(w, r)
			return
		}
		digest, ok, hexOK := bearer(r)
		writer, active := a.lookUp(g, digest)
		if !ok || !hexOK || !active {
			unauthorized(w)
			return
		}
		matches := func(b protocol.TailnetBinding) bool {
			return b.NodeID == writer.ns.LocalNodeID && b.TailnetID == writer.ns.TailnetID
		}
		current := func() bool { _, ok := a.lookUp(g, digest); return ok }
		submitSnapshot(w, r, a.db, &a.uploads, writer, matches, current)
	})
}
