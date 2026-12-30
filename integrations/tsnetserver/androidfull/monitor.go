package androidfull

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// target is constructed from the local netmap, never from an HTTP response.
type target struct {
	Origin        identity
	Address, Node string
}

func targetFor(s status, value string) (target, error) {
	ip := strings.TrimSpace(value)
	ip = strings.TrimPrefix(ip, "http://")
	ip = strings.TrimSuffix(ip, ":8080")
	if s.state != "ready" || s.node.Binding.TailnetIPv4 == "" || !privateAddress(ip) || strings.Contains(ip, ":") ||
		ip == s.node.Binding.TailnetIPv4 || !ingest.ValidID(s.Network) || !ingest.ValidID(s.Self) {
		return target{}, errUnavailable
	}
	var id string
	for _, p := range s.node.Peers {
		if !slices.Contains(p.PeerTailnetIPs, ip) {
			continue
		}
		if id != "" || p.Presence.KeyExpired || p.PeerNodeID == s.Self || !ingest.ValidID(p.PeerNodeID) {
			return target{}, errUnavailable
		}
		id = p.PeerNodeID
	}
	if id == "" {
		return target{}, errUnavailable
	}
	return target{s.identity, ip, id}, nil
}
func (t target) key() string {
	b := sha256.Sum256([]byte(t.Origin.Network + "\x00" + t.Origin.Self + "\x00" + strconv.FormatUint(t.Origin.Owner, 10) + "\x00" + t.Address + "\x00" + t.Node))
	return hex.EncodeToString(b[:])
}
func (t target) namespace(token string) (string, protocol.NamespaceBinding) {
	return ingest.WriterIdentity(protocol.NamespaceBinding{ServerNodeID: t.Node, TailnetID: t.Origin.Network, ServerURL: "http://" + t.Address + ":8080", Channel: protocol.TransportModeSchemeATailnetHTTP}, t.Origin.Self, sha256.Sum256([]byte(token)), true)
}

type source interface {
	status(context.Context) (status, error)
	verify(context.Context, target) error
	dial(context.Context, netip.AddrPort) (net.Conn, error)
	frame(context.Context, string) (full.Frame, error)
}
type bound struct {
	src    source
	target target
}

func (b bound) check(ctx context.Context, ip netip.Addr, id string) error {
	if ctx.Err() != nil || ip.String() != b.target.Address || id != b.target.Node || b.src.verify(ctx, b.target) != nil {
		return sdk.ErrPeerVerificationFailed
	}
	return nil
}
func (b bound) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	dst, err := netip.ParseAddrPort(address)
	if err != nil || network != "tcp" || dst.Port() != 8080 || b.check(ctx, dst.Addr(), b.target.Node) != nil {
		return nil, sdk.ErrPeerVerificationFailed
	}
	conn, err := b.src.dial(ctx, dst)
	if err != nil || conn == nil || conn.RemoteAddr() == nil || conn.RemoteAddr().String() != address || b.check(ctx, dst.Addr(), b.target.Node) != nil {
		if conn != nil && conn.Close() != nil {
			return nil, errUnavailable
		}
		if err != nil && ctx.Err() == nil && b.check(ctx, dst.Addr(), b.target.Node) == nil {
			return nil, sdk.ErrTailnetUnreachable
		}
		return nil, sdk.ErrPeerVerificationFailed
	}
	return conn, nil
}
func (b bound) policy(ns protocol.NamespaceBinding) sdk.DialPolicyConfig {
	cfg := sdk.DialPolicyConfig{TransportMode: ns.Channel, ServerBaseURL: ns.ServerURL, ServerTailnetIP: b.target.Address, ExpectedServerNodeID: b.target.Node, AllowTailnetHTTP: true, TailnetDialer: b, VerifyTailnetPeer: b.check, Timeout: 10 * time.Second}
	ip, _ := netip.ParseAddr(b.target.Address)
	policy := enroll.WithProof(cfg, ns, ip, true)
	prove := policy.VerifyTailnetPeer
	policy.VerifyTailnetPeer = func(ctx context.Context, ip netip.Addr, node string) error {
		err := prove(ctx, ip, node)
		// A refusal of the anonymous challenge is not a decision about
		// this collector. No credential was sent to the receiver.
		if errors.Is(err, enroll.ErrDenied) {
			return sdk.ErrPeerVerificationFailed
		}
		return err
	}
	return policy
}

type Report struct {
	State, Address, Agent, Server string
	LastAck                       int64
	RetryAt                       int64 `json:",omitempty"`
	// In-process UI facts only. Never enter a batch or the binding store.
	MonitorRun uint64 `json:",omitempty"`
	Receipts   uint64 `json:",omitempty"`
}

var monitorRun atomic.Uint64

func newReport(address string) Report {
	return Report{State: "verifying", Address: address, MonitorRun: monitorRun.Add(1)}
}

func (r *Report) acknowledge(version string, at time.Time) {
	r.Server = version
	r.LastAck = at.UnixMilli()
	r.Receipts++
}

type monitor struct {
	target   target
	sampling *sampling
	current  atomic.Pointer[Report]
	cancel   context.CancelFunc
	done     chan struct{}
	resume   chan struct{}
}

func (m *monitor) view() Report {
	if m != nil {
		if r := m.current.Load(); r != nil {
			return *r
		}
	}
	return Report{State: "off"}
}
func (m *monitor) stop() {
	if m != nil && m.cancel != nil {
		m.sampling.permit(false)
		m.cancel()
		<-m.done
	}
}

// Each directory is scoped to application, owner, network, local node and
// verified receiver. Neither credentials nor queues can follow an IP reuse.
func privateFile(path string) ([]byte, error) {
	return privateFileLimit(path, 2048)
}
func privateFileLimit(path string, limit int64) ([]byte, error) {
	if limit <= 0 || limit > 8<<10 {
		return nil, errUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	meta, e := f.Stat()
	link, l := os.Lstat(path)
	if e != nil || l != nil || !meta.Mode().IsRegular() || meta.Mode().Perm()&0077 != 0 || !os.SameFile(meta, link) || meta.Size() > limit {
		return nil, errors.Join(errUnavailable, f.Close())
	}
	data, e := io.ReadAll(io.LimitReader(f, limit+1))
	if closeErr := f.Close(); e != nil || closeErr != nil || int64(len(data)) > limit {
		clear(data)
		return nil, errors.Join(errUnavailable, e, closeErr)
	}
	return data, nil
}
func atomicFile(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".next-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func remembered(root string, s status) (target, error) {
	data, err := privateFile(filepath.Join(root, "enabled.json"))
	if err != nil {
		return target{}, err
	}
	var t target
	if json.Unmarshal(data, &t) != nil {
		return target{}, errUnavailable
	}
	live, err := targetFor(s, t.Address)
	if err != nil || live != t {
		return target{}, errUnavailable
	}
	return t, nil
}
func disable(root string) error {
	err := os.Remove(filepath.Join(root, "enabled.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

const (
	retiredCredential = "retired-v1"
	renewedCredential = "reissued-v1:"
)

// The original private file contains 32 random bytes. Preserve its queue
// across upgrades. A new grant after an explicit rejection can never open
// that queue, even if the receiver and phone have exactly the same address.
func openGrant(raw []byte, readErr error, explicit bool) (key []byte, write, renewed bool, err error) {
	switch {
	case errors.Is(readErr, os.ErrNotExist) && explicit:
		write = true
	case readErr != nil:
		return nil, false, false, errUnavailable
	case len(raw) == 32:
		return raw, false, false, nil
	case len(raw) == len(renewedCredential)+32 && bytes.HasPrefix(raw, []byte(renewedCredential)):
		return raw[len(renewedCredential):], false, true, nil
	case bytes.Equal(raw, []byte(retiredCredential)):
		if !explicit {
			return nil, false, false, enroll.ErrDenied
		}
		write, renewed = true, true
	default:
		return nil, false, false, errUnavailable
	}
	key = make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		clear(key)
		return nil, false, false, errUnavailable
	}
	return key, write, renewed, nil
}

func storeGrant(path string, key []byte, renewed bool) error {
	if len(key) != 32 {
		return errUnavailable
	}
	if !renewed {
		return atomicFile(path, key)
	}
	data := append([]byte(renewedCredential), key...)
	defer clear(data)
	return atomicFile(path, data)
}

func grantQueue(dir string, ns protocol.NamespaceBinding, renewed bool) string {
	if !renewed {
		return filepath.Join(dir, "pending.sqlite")
	}
	// InstanceID is derived locally in target.namespace.
	return filepath.Join(dir, "pending-"+ns.InstanceID+".sqlite")
}

func (m *monitor) rejected(root string, err error) string {
	m.sampling.permit(false)
	disabled := disable(root)
	if errors.Is(err, lite.ErrDeliveryRejected) {
		if disabled != nil {
			return "storageError"
		}
		return "rejected"
	}
	path := filepath.Join(root, m.target.key(), "credential")
	if retireErr := atomicFile(path, []byte(retiredCredential)); retireErr != nil || disabled != nil {
		return "storageError"
	}
	return "denied"
}

func beginMonitor(ctx context.Context, root string, b bound, explicit bool, sampling *sampling) *monitor {
	ctx, cancel := context.WithCancel(ctx)
	m := &monitor{target: b.target, sampling: sampling, cancel: cancel, done: make(chan struct{}), resume: make(chan struct{}, 1)}
	progress := newReport(b.target.Address)
	emit := func(state string) { progress.State = state; v := progress; m.current.Store(&v) }
	emit("verifying")
	go func() {
		defer close(m.done)
		defer cancel()
		if err := m.run(ctx, root, b, explicit, &progress, emit); err != nil && ctx.Err() == nil {
			switch {
			case errors.Is(err, enroll.ErrDenied), errors.Is(err, lite.ErrAuthorizationRejected), errors.Is(err, lite.ErrDeliveryRejected):
				emit(m.rejected(root, err))
			case errors.Is(err, sdk.ErrPeerVerificationFailed) || errors.Is(err, enroll.ErrIdentity):
				emit("mismatch")
			default:
				emit("unavailable")
			}
		}
	}()
	return m
}

func (m *monitor) run(ctx context.Context, root string, b bound, explicit bool, r *Report, emit func(string)) error {
	t := b.target
	dir := filepath.Join(root, t.key())
	if err := privateDir(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, "credential")
	raw, readErr := privateFile(path)
	defer clear(raw)
	key, fresh, renewed, err := openGrant(raw, readErr, explicit)
	if err != nil {
		return err
	}
	defer clear(key)
	token := hex.EncodeToString(key)
	agent, ns := t.namespace(token)
	policy := b.policy(ns)
	// One deadline covers proof, storage and waiting for approval. A matching
	// receipt only permits a longer network wait on restart, never collection.
	// Only the receiver can confirm an active grant. Never share this hint
	// across reissues, receivers or accounts.
	approvedPath := filepath.Join(dir, "approved")
	approved, readErr := privateFile(approvedPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return errUnavailable
	}
	matched := readErr == nil && ns.InstanceID != "" && string(approved) == ns.InstanceID
	pending, stop := context.WithTimeout(ctx, 10*time.Minute)
	defer stop()
	// Proof precedes both the first credential write and every HTTP dial.
	if explicit {
		ip, parseErr := netip.ParseAddr(t.Address)
		if parseErr != nil {
			return sdk.ErrPeerVerificationFailed
		}
		if err := retryEnrollment(pending, r, emit, m.wait, func(ctx context.Context) (string, error) {
			attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if e := policy.VerifyTailnetPeer(attempt, ip, t.Node); e != nil {
				return "", e
			}
			if attempt.Err() != nil {
				return "", sdk.ErrPeerVerificationFailed
			}
			return "active", nil
		}); err != nil {
			return err
		}
		if fresh {
			if err := storeGrant(path, key, renewed); err != nil {
				return err
			}
		}
		data, err := json.Marshal(t)
		if err != nil || ctx.Err() != nil || atomicFile(filepath.Join(root, "enabled.json"), data) != nil {
			return errUnavailable
		}
	}
	r.Agent = agent
	if err := reconnectEnrollment(ctx, pending, matched && !explicit, r, emit, m.wait, func(ctx context.Context) (string, error) {
		return enroll.Request(ctx, policy, ns, agent, token)
	}); err != nil {
		return err
	}
	stop()
	if !matched {
		if err := atomicFile(approvedPath, []byte(ns.InstanceID)); err != nil {
			return errUnavailable
		}
	}
	emit("approved")
	cfg := lite.ContinuousConfig{
		Diagnostics:     m.sampling.diagnostics(root, b),
		StopOnRejection: true,
		QueuePath:       grantQueue(dir, ns, renewed), Namespace: ns, AgentID: agent, Token: protocol.NewSecretString(token), Policy: policy,
		Collect: func(ctx context.Context) (protocol.NodeSnapshot, error) {
			s, err := b.src.status(ctx)
			if err != nil || s.identity != t.Origin || s.state != "ready" {
				return protocol.NodeSnapshot{}, errUnavailable
			}
			return s.node, nil
		},
		ReadCore:     func(ctx context.Context) (full.Frame, error) { return b.src.frame(ctx, t.Origin.Self) },
		Notify:       func(string) { emit("delayed") },
		Acknowledged: func(v string) { r.acknowledge(v, time.Now()); emit("reporting") },
	}
	defer cfg.Token.Clear()
	return lite.RunContinuous(ctx, cfg)
}
