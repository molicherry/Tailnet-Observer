package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type privateWriter struct {
	clocks        *collectorClocks
	periods       *samplePeriods
	reports       *reportMeter
	reportSeconds func(context.Context) (int, error)
	ns            protocol.NamespaceBinding
	agent         string
	access        *storage.CollectorAccess
	digest        [32]byte
}

func (p privateWriter) matches(b protocol.TailnetBinding, remote string) bool {
	if b.NodeID != p.ns.LocalNodeID || b.TailnetID != p.ns.TailnetID {
		return false
	}
	if p.access == nil {
		return true
	}
	src, err := netip.ParseAddrPort(remote)
	if err != nil || src.Port() == 0 {
		return false
	}
	ip := src.Addr().Unmap().String()
	return ip == b.TailnetIPv4 || ip == b.TailnetIPv6
}

func (p privateWriter) commit(ctx context.Context, fn func() error) error {
	if p.access == nil {
		return fn()
	}
	return p.access.WithWriter(ctx, p.agent, p.ns.InstanceID, p.ns.LocalNodeID, p.digest, fn)
}

func bearer(r *http.Request) ([32]byte, bool, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" || len(r.Header.Values("Authorization")) != 1 {
		return [32]byte{}, false, false
	}
	return sha256.Sum256([]byte(token)), true, isHex(token)
}

func isHex(v string) bool {
	if len(v) != 64 || strings.ToLower(v) != v {
		return false
	}
	var b [32]byte
	_, err := hex.Decode(b[:], []byte(v))
	clear(b[:])
	return err == nil
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func (a *privateAPI) reader(w http.ResponseWriter, r *http.Request) bool {
	if !a.listenerOK(w, r) {
		return false
	}
	hash, ok, _ := bearer(r)
	if !ok || subtle.ConstantTimeCompare(hash[:], a.cfg.ReaderDigest[:]) != 1 {
		unauthorized(w)
		return false
	}
	node, err := a.cfg.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil || node != a.cfg.ReaderNodeID {
		http.Error(w, "peer rejected", http.StatusForbidden)
		return false
	}
	return true
}

func (a *privateAPI) writer(w http.ResponseWriter, r *http.Request) (privateWriter, bool) {
	var denied privateWriter
	if !a.listenerOK(w, r) {
		return denied, false
	}
	hash, ok, formatOK := bearer(r)
	paired := subtle.ConstantTimeCompare(hash[:], a.cfg.AgentDigest[:]) == 1
	if !ok || (!paired && (!formatOK || a.cfg.Collectors == nil || hash == a.cfg.ReaderDigest)) {
		unauthorized(w)
		return denied, false
	}
	node, err := a.cfg.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil || !ingest.ValidID(node) || node == a.cfg.Namespace.ServerNodeID || (paired && node != a.cfg.Namespace.LocalNodeID) {
		http.Error(w, "peer rejected", http.StatusForbidden)
		return denied, false
	}
	if paired {
		ns := a.cfg.Namespace
		if a.cfg.Collectors != nil {
			if err := a.cfg.Collectors.Check(r.Context(), a.cfg.AgentID, ns.InstanceID, node, hash); err != nil {
				writeError(w, err)
				return denied, false
			}
		}
		return privateWriter{ns: ns, agent: a.cfg.AgentID, digest: hash, access: a.cfg.Collectors}, true
	}
	// A request body can never choose the grant type. Each candidate must
	// match the approved identity, instance, digest and WhoIs node.
	for _, mode := range []protocol.AgentMode{protocol.AgentModeLite, protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		if mode == protocol.AgentModeLite && a.cfg.readerOnly(node) {
			continue
		}
		agent, ns := ingest.IdentityForMode(a.cfg.Namespace, node, hash, mode)
		err := a.cfg.Collectors.Check(r.Context(), agent, ns.InstanceID, node, hash)
		if err == nil {
			return privateWriter{ns: ns, agent: agent, digest: hash, access: a.cfg.Collectors}, true
		}
		if !errors.Is(err, storage.ErrCollectorDenied) {
			writeError(w, err)
			return denied, false
		}
	}
	if node == a.cfg.Namespace.LocalNodeID || node == a.cfg.ReaderNodeID {
		http.Error(w, "peer rejected", http.StatusForbidden)
	} else {
		unauthorized(w)
	}
	return denied, false
}

func singleValue(w http.ResponseWriter, r *http.Request, key string) (string, bool) {
	fields, ok := stringFields(w, r, key)
	return fields[key], ok
}

// Accept only the exact set of named strings. A duplicate JSON key must
// never silently redirect an administrator's decision to another request.
func stringFields(w http.ResponseWriter, r *http.Request, keys ...string) (map[string]string, bool) {
	data, ok := readJSON(w, r, 512, false)
	if !ok {
		return nil, false
	}
	defer clear(data)
	reject := func() (map[string]string, bool) {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if begin, err := dec.Token(); err != nil || begin != json.Delim('{') {
		return reject()
	}
	fields := make(map[string]string, len(keys))
	for dec.More() {
		k, err := dec.Token()
		key, isString := k.(string)
		if _, duplicate := fields[key]; err != nil || !isString || duplicate || !slices.Contains(keys, key) {
			return reject()
		}
		v, err := dec.Token()
		value, isString := v.(string)
		if err != nil || !isString {
			return reject()
		}
		fields[key] = value
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || len(fields) != len(keys) || dec.Decode(new(json.RawMessage)) != io.EOF {
		return reject()
	}
	return fields, true
}

// Enrollment never takes an identity from JSON, URL parameters or forwarding
// headers. Each route accepts one value, with disjoint headers and semantics.
func (a *privateAPI) enroll(w http.ResponseWriter, r *http.Request) {
	if !a.listenerOK(w, r) {
		return
	}
	if r.URL.RawPath != "" || r.URL.ForceQuery || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Origin")) != 0 {
		http.Error(w, "invalid collector request", http.StatusForbidden)
		return
	}
	mode := protocol.AgentModeLite
	if strings.HasPrefix(r.URL.Path, "/api/v1/collectors/full/") {
		mode = protocol.AgentModeFull
	} else if r.URL.Path == "/api/v1/collectors/embedded/verify" {
		mode = protocol.AgentModeEmbedded
	}
	verify := strings.HasSuffix(r.URL.Path, "/verify")
	hash, ok, canonical := bearer(r)
	if (verify && len(r.Header.Values("Authorization")) != 0) || (!verify && (!ok || !canonical || hash == a.cfg.AgentDigest || hash == a.cfg.ReaderDigest)) {
		unauthorized(w)
		return
	}
	value, ok := singleValue(w, r, "value")
	if !ok {
		return
	}
	if !isHex(value) {
		http.Error(w, "invalid enrollment value", http.StatusBadRequest)
		return
	}
	node, err := a.cfg.WhoIs(r.Context(), r.RemoteAddr)
	ns := a.cfg.Namespace
	if err != nil || !ingest.ValidID(node) || node == ns.ServerNodeID || (mode == protocol.AgentModeLite && a.cfg.readerOnly(node)) {
		http.Error(w, "peer rejected", http.StatusForbidden)
		return
	}
	if verify {
		if !a.verifyLimit.allow(time.Now()) {
			slowDown(w)
			return
		}
		respond(w, map[string]string{"proof": ingest.ProofForMode(ns, node, value, mode)})
		return
	}
	agent, binding := ingest.IdentityForMode(ns, node, hash, mode)
	if binding.Key() != value || agent == a.cfg.AgentID || binding.InstanceID == ns.InstanceID {
		http.Error(w, "binding mismatch", http.StatusForbidden)
		return
	}
	now := time.Now()
	if !a.joinLimit.allow(now) {
		slowDown(w)
		return
	}
	state, err := a.cfg.Collectors.RequestMode(r.Context(), ns, node, hash, now, mode)
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, map[string]string{"state": state, "agent_id": agent})
}

// Invitations are neither regular writers nor a way to choose an identity.
// The state endpoint can only see the machine's own pending enrollment.
func (a *privateAPI) embeddedEnrollment(w http.ResponseWriter, r *http.Request) {
	if !a.listenerOK(w, r) {
		return
	}
	if r.URL.RawPath != "" || r.URL.ForceQuery || len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Origin")) != 0 {
		http.Error(w, "invalid collector request", http.StatusForbidden)
		return
	}
	digest, ok, canonical := bearer(r)
	if !ok || !canonical || digest == a.cfg.AgentDigest || digest == a.cfg.ReaderDigest {
		unauthorized(w)
		return
	}
	query := r.URL.Path == "/api/v1/collectors/embedded/bootstrap-state"
	if query && !a.verifyLimit.allow(time.Now()) || !query && !a.joinLimit.allow(time.Now()) {
		slowDown(w)
		return
	}
	value, ok := singleValue(w, r, "value")
	if !ok {
		return
	}
	key, invitation, split := strings.Cut(value, ".")
	if !isHex(key) || query != split || query && !ingest.ValidInvitation(invitation) {
		http.Error(w, "invalid enrollment value", http.StatusBadRequest)
		return
	}
	ns := a.cfg.Namespace
	node, err := a.cfg.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil || !ingest.ValidID(node) || node == ns.ServerNodeID {
		http.Error(w, "peer rejected", http.StatusForbidden)
		return
	}
	if query {
		agent, binding := ingest.IdentityForMode(ns, node, digest, protocol.AgentModeEmbedded)
		if key != binding.Key() {
			unauthorized(w)
			return
		}
		state, err := a.cfg.Collectors.EmbeddedState(r.Context(), ns, node, invitation, digest, time.Now())
		if err != nil {
			writeError(w, err)
			return
		}
		respond(w, map[string]string{"agent_id": agent, "state": state})
		return
	}
	var machine [32]byte
	if _, err := hex.Decode(machine[:], []byte(value)); err != nil || machine == a.cfg.AgentDigest || machine == a.cfg.ReaderDigest {
		unauthorized(w)
		return
	}
	agent, err := a.cfg.Collectors.RedeemEmbedded(r.Context(), ns, node, digest, machine, time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, map[string]string{"agent_id": agent, "state": "pending"})
}
