package androidfull

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

// No VPN, system TCP listener or network access. Use the actual receiver,
// approval store, outbox, sender, private HTTP policy and version handshake.
func TestFullAndroidPrivateReceiver(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	cfg := server.PrivateConfig{
		Namespace: protocol.NamespaceBinding{ServerNodeID: "srv", LocalNodeID: "sender", TailnetID: "tn", InstanceID: "inst", ServerURL: "http://100.64.0.1:8080", Channel: protocol.TransportModeSchemeATailnetHTTP},
		AgentID:   "agent", AgentDigest: sha256.Sum256([]byte(rand.Text())), ReaderDigest: sha256.Sum256([]byte(rand.Text())), ReaderNodeID: "reader", ServerIP: "100.64.0.1",
		WhoIs: func(_ context.Context, remote string) (string, error) {
			if remote == "100.64.0.4:3333" {
				return "second", nil
			}
			return "", errUnavailable
		},
	}
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "synthetic.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	cfg.Collectors, err = storage.OpenCollectorAccess(ctx, filepath.Join(dir, "approvals.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cfg.Collectors.Close(); err != nil {
			t.Error(err)
		}
	}()
	handler, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var invalid, failOnce, refuseProof, busyProof atomic.Bool
	var credentials, registrations, posts, proofs atomic.Int32
	var first atomic.Pointer[string]
	h := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			credentials.Add(1)
		}
		switch r.URL.Path {
		case "/api/v1/collectors/full/verify":
			proofs.Add(1)
			if r.Header.Get("Authorization") != "" {
				t.Error("credential sent during proof")
			}
			if busyProof.Swap(false) {
				w.Header().Set("Retry-After", "17")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if refuseProof.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if invalid.Load() {
				w.Header().Set("Content-Type", "application/json")
				if _, err := w.Write([]byte(`{"proof":"wrong"}`)); err != nil {
					t.Error(err)
				}
				return
			}
		case "/api/v1/collectors/full/request":
		case "/api/v1/agents/register":
			registrations.Add(1)
		case "/api/v1/telemetry/batch":
			posts.Add(1)
			// Each attempt registers before sending a batch. Fail the batch,
			// then require the exact same queued sample on the next attempt.
			raw, err := io.ReadAll(io.LimitReader(r.Body, protocol.MaxCompressedBatchBytes+1))
			if closeErr := r.Body.Close(); err != nil || closeErr != nil || len(raw) > protocol.MaxCompressedBatchBytes {
				t.Error("cannot read upload")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			gz, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Error("missing compressed sample")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			batch, err := protocol.DecodeBatchJSON(gz)
			if closeErr := gz.Close(); err != nil || closeErr != nil {
				t.Error("invalid sample")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			digest, err := batch.ComputeContentDigest()
			if err != nil || digest != batch.PayloadSHA256 || !first.CompareAndSwap(nil, &digest) && *first.Load() != digest {
				t.Error("retry did not preserve queued sample")
			}
			if failOnce.Swap(false) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		default:
			t.Error("unexpected receiver endpoint")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		handler.ServeHTTP(w, r)
	})}
	ln := memnet.Listen("100.64.0.1:8080")
	ln.NewConn = func(_, _ string, max int) (memnet.Conn, memnet.Conn) {
		return memnet.NewTCPConn(netip.MustParseAddrPort("100.64.0.4:3333"), netip.MustParseAddrPort("100.64.0.1:8080"), max)
	}
	done := make(chan error, 1)
	go func() { done <- h.Serve(ln) }()
	defer func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	f := &fakeCore{s: fakeStatus(t), f: sampleFrame(), dialFn: func(ctx context.Context, addr netip.AddrPort) (net.Conn, error) {
		return ln.Dial(ctx, "tcp", addr.String())
	}}
	dest, err := targetFor(f.s, "100.64.0.1")
	if err != nil {
		t.Fatal(err)
	}
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(entropy[:])
	agent, ns := dest.namespace(token)
	b := bound{f, dest}
	policy := b.policy(ns)
	request := func() (string, error) { return enroll.Request(ctx, policy, ns, agent, token) }
	invalid.Store(true)
	if _, err := request(); err == nil || credentials.Load() != 0 || proofs.Load() != 1 {
		t.Fatal("unverified proof received a token", err, proofs.Load())
	}
	invalid.Store(false)
	f.verifyErr = errUnavailable
	if _, err := request(); err == nil || credentials.Load() != 0 || proofs.Load() != 1 {
		t.Fatal("invalid WhoIs not enforced")
	}
	f.verifyErr = nil
	refuseProof.Store(true)
	if _, err := request(); err == nil || errors.Is(err, enroll.ErrDenied) || credentials.Load() != 0 || proofs.Load() != 2 {
		t.Fatal("anonymous proof failure confused with a revoked writer")
	}
	refuseProof.Store(false)
	// The native picker can verify an actual Server over this in-memory
	// Tailnet without issuing an enrollment request. A deliberate second
	// action and an unchanged live map are required to proceed.
	display := &fakeCore{s: discoveryStatus(t), f: sampleFrame(), dialFn: f.dialFn}
	picker := pickerClient(t, display)
	now := time.Now()
	if err := picker.Control(`{"Session":"example","Kind":"findReceivers"}`); err != nil {
		t.Fatal("start discovery", err)
	}
	if picker.findReceivers(display.s, now) == nil {
		t.Fatal("no lookup rate limit")
	}
	var choice ReceiverChoice
	for {
		view := picker.receiverView(display.s, time.Now())
		if view == nil {
			t.Fatal("receiver picker disabled")
		}
		if view.State != "checking" {
			if view.State != "choose" || len(view.Choices) != 1 {
				t.Fatal("expected the privately verified receiver", view.State, proofs.Load())
			}
			choice = view.Choices[0]
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("discovery timeout")
		case <-time.After(time.Millisecond):
		}
	}
	if choice.Name != "observer-server" || choice.Address != dest.Address || choice.Key == "" || choice.Key == dest.Node || !emptyMonitorRoot(picker.root) || credentials.Load() != 0 || proofs.Load() != 3 || picker.monitor != nil {
		t.Fatal("discovery changed enrollment state")
	}
	picker.cancelDiscovery()
	if picker.useReceiver(display.s, choice.Key, now) == nil {
		t.Fatal("canceled picker accepted")
	}
	busyProof.Store(true)
	var temporary *enroll.Temporary
	if _, err := request(); !errors.As(err, &temporary) || temporary.After != 17*time.Second || credentials.Load() != 0 || posts.Load() != 0 {
		t.Fatal("private service retry did not survive the verified transport", err)
	}
	if state, err := request(); err != nil || state != "pending" || posts.Load() != 0 {
		t.Fatal("not pending", state, err)
	}
	if err := cfg.Collectors.Decide(ctx, agent, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	if state, err := request(); err != nil || state != "active" {
		t.Fatal("not approved", state, err)
	}
	failOnce.Store(true)
	reportCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var ack, delayed atomic.Bool
	cfgWriter := lite.ContinuousConfig{
		AgentID: agent, Namespace: ns, Token: protocol.NewSecretString(token), Policy: policy, QueuePath: filepath.Join(dir, "queue.sqlite"),
		Collect: func(context.Context) (protocol.NodeSnapshot, error) {
			n := f.s.node
			n.Peers = append([]protocol.PeerLinkSample(nil), n.Peers...)
			return n, nil
		},
		ReadCore: func(context.Context) (full.Frame, error) { return f.f, nil },
		Acknowledged: func(v string) {
			if v != buildversion.Current {
				t.Error("missing receipt version")
			}
			ack.Store(true)
			cancel()
		},
		Notify: func(string) { delayed.Store(true) },
	}
	defer cfgWriter.Token.Clear()
	err = lite.RunContinuous(reportCtx, cfgWriter)
	if !errors.Is(err, context.Canceled) || !ack.Load() || !delayed.Load() || registrations.Load() != 2 || posts.Load() != 2 || first.Load() == nil {
		t.Fatalf("delivery failed %v ack=%v delayed=%v registrations=%d posts=%d", err, ack.Load(), delayed.Load(), registrations.Load(), posts.Load())
	}
	nodes, err := db.Nodes(ctx, "tn")
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != dest.Origin.Self || nodes[0].AgentID != agent ||
		nodes[0].Snapshot == nil || nodes[0].Snapshot.OS != "android" || nodes[0].Snapshot.AgentVersion != ingest.AndroidFullVersion ||
		nodes[0].ClientVersion != buildversion.Current {
		t.Fatal("Android Full sample not recorded with version", err, len(nodes))
	}
	if err := cfg.Collectors.Decide(ctx, agent, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	// Replay the still-running writer path, with no new enrollment check.
	// A revoked grant must stop sampling before it can post another batch.
	cfgWriter.StopOnRejection = true
	cfgWriter.Token = protocol.NewSecretString(token)
	defer cfgWriter.Token.Clear()
	cfgWriter.Notify = func(string) { t.Error("revocation presented as a delay") }
	cfgWriter.Acknowledged = func(string) { t.Error("revoked writer received a receipt") }
	if err := lite.RunContinuous(ctx, cfgWriter); !errors.Is(err, lite.ErrAuthorizationRejected) || posts.Load() != 2 {
		t.Fatal("revocation did not stop an existing writer", err, posts.Load())
	}
	if _, err := request(); !errors.Is(err, enroll.ErrDenied) {
		t.Fatal("revocation not enforced", err)
	}
	replacement, fresh, renewed, err := openGrant([]byte(retiredCredential), nil, true)
	if err != nil || !fresh || !renewed {
		t.Fatal("cannot prepare a new request after an explicit action")
	}
	defer clear(replacement)
	nextToken := hex.EncodeToString(replacement)
	nextAgent, nextNS := dest.namespace(nextToken)
	if nextAgent == agent || nextNS.InstanceID == ns.InstanceID {
		t.Fatal("old grant reused")
	}
	if state, err := enroll.Request(ctx, b.policy(nextNS), nextNS, nextAgent, nextToken); err != nil || state != "pending" || posts.Load() != 2 {
		t.Fatal("new request must await a new approval", state, err)
	}
	if _, err := request(); !errors.Is(err, enroll.ErrDenied) {
		t.Fatal("reapplication resurrected the original grant")
	}
	before := credentials.Load()
	f.s.Owner++
	if _, err := request(); err == nil || credentials.Load() != before {
		t.Fatal("authorization followed owner change")
	}
	if _, err := b.DialContext(ctx, "tcp", "100.64.0.9:8080"); !errors.Is(err, sdk.ErrPeerVerificationFailed) {
		t.Fatal("unpinned dial")
	}
}
