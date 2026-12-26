package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"reflect"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// checkRoundTrip runs against a fresh single-agent test database. Only stage
// names may escape this boundary: upstream errors can contain private addresses.
func checkRoundTrip(ctx context.Context, policy sdk.DialPolicyConfig, ns protocol.NamespaceBinding,
	agentID, agentToken, readerToken string, restart func(context.Context) error) error {
	node, err := lite.Collect(ctx, ns.TailnetID)
	if err != nil {
		return errors.New("local Lite snapshot unavailable")
	}
	return checkSnapshot(ctx, policy, ns, agentID, agentToken, readerToken, restart, node)
}

func checkSnapshot(ctx context.Context, policy sdk.DialPolicyConfig, ns protocol.NamespaceBinding,
	agentID, agentToken, readerToken string, restart func(context.Context) error, node protocol.NodeSnapshot) error {
	if ns.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS {
		dst, err := netip.ParseAddr(policy.ServerTailnetIP)
		if err != nil || policy.AllowTailnetHTTP {
			return errors.New("scheme C requires a pinned HTTPS connection")
		}
		if _, err := fieldTarget(ns, dst); err != nil {
			return errors.New("invalid scheme C field target")
		}
	} else if ns.Channel != protocol.TransportModeSchemeATailnetHTTP {
		return errors.New("unsupported live check transport")
	}
	if restart == nil ||
		policy.TransportMode != ns.Channel || policy.ExpectedServerNodeID != ns.ServerNodeID ||
		policy.ServerBaseURL != ns.ServerURL || policy.VerifyTailnetPeer == nil || policy.TailnetDialer == nil ||
		ns.ServerNodeID == ns.LocalNodeID || node.Binding.NodeID != ns.LocalNodeID || node.Binding.TailnetID != ns.TailnetID ||
		agentToken == "" || readerToken == "" || agentToken == readerToken {
		return errors.New("invalid live check binding or credentials")
	}
	batch := protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, TargetNamespaceKey: ns.Key(), Node: node,
		BatchID: rand.Text(), BootID: rand.Text(),
		IdempotencyKey: protocol.IdempotencyKey{
			AgentID: agentID, InstanceID: ns.InstanceID, SessionID: rand.Text(), Sequence: 1,
		},
	}
	agent := protocol.NewSecretString(agentToken)
	defer agent.Clear()
	upload := func(stage string) error {
		// Report validates the batch ID, idempotency key, sequence, schema
		// and conflicts. A snapshot has no events to contribute to counts.
		ack, err := lite.Report(ctx, policy, agent, batch)
		var certErr *tls.CertificateVerificationError
		switch {
		case errors.As(err, &certErr):
			return errors.New(stage + ": TLS certificate verification failed; check chain, hostname and validity")
		case errors.Is(err, sdk.ErrRedirectBlocked):
			return errors.New(stage + ": refused redirect from private service")
		case errors.Is(err, sdk.ErrPeerVerificationFailed):
			return errors.New(stage + ": server identity verification failed")
		case errors.Is(err, errPinnedRoute):
			return errors.New(stage + ": local Tailscale route verification failed")
		case errors.Is(err, context.DeadlineExceeded):
			return errors.New(stage + ": deadline exceeded")
		case err != nil:
			return errors.New(stage + ": Lite registration or upload failed")
		case ack.ClockExchange == nil || ack.ServerTime == nil || ack.AcceptedCount != 0 ||
			ack.DuplicateCount != 0 || ack.QuarantinedCount != 0:
			return errors.New(stage + ": invalid acknowledgement")
		}
		return nil
	}
	if err := upload("initial report"); err != nil {
		return err
	}
	read := func() time.Time {
		nodes, ok := readCheckNodes(ctx, policy, readerToken, http.StatusOK)
		if !ok || len(nodes) != 1 || nodes[0].AgentID != agentID || nodes[0].InstanceID != ns.InstanceID ||
			nodes[0].NodeID != ns.LocalNodeID || nodes[0].ReceivedAt == nil || !reflect.DeepEqual(nodes[0].Snapshot, &node) {
			return time.Time{}
		}
		return *nodes[0].ReceivedAt
	}
	first := read()
	if first.IsZero() {
		return errors.New("initial reader snapshot verification failed")
	}
	for _, token := range []string{agentToken, rand.Text()} {
		if _, ok := readCheckNodes(ctx, policy, token, http.StatusUnauthorized); !ok {
			return errors.New("reader credential isolation check failed")
		}
	}
	if err := upload("duplicate report"); err != nil {
		return err
	}
	if !read().Equal(first) {
		return errors.New("duplicate report did not retain the original snapshot and receipt")
	}
	if restart(ctx) != nil {
		return errors.New("private listener and database restart failed")
	}
	// Read before retrying so an empty database cannot be repopulated by
	// the retry and mistaken for a successful recovery.
	if !read().Equal(first) {
		return errors.New("persisted snapshot missing or changed after restart")
	}
	if err := upload("post-restart replay"); err != nil {
		return err
	}
	if !read().Equal(first) {
		return errors.New("post-restart replay did not retain the original snapshot and receipt")
	}
	return nil
}

// Every read uses a new connection and must pass the same route and identity
// checks as the upload, including the negative authorization tests.
func readCheckNodes(ctx context.Context, policy sdk.DialPolicyConfig, token string, want int) ([]storage.Node, bool) {
	var nodes []storage.Node
	if !readPinnedJSON(ctx, policy, token, "api/v1/nodes", want, &nodes) {
		return nil, false
	}
	return nodes, true
}

func readPinnedJSON(ctx context.Context, policy sdk.DialPolicyConfig, token, route string, want int, out any) bool {
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return false
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.BaseURL.JoinPath(route).String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(protocol.RelaysHeader, "1")
	if route == collectorRoute {
		req.Header.Set("X-Observer-Host-Sources", "1")
	}
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return false
	}
	const limit = protocol.MaxUncompressedBatchBytes + 8192
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if closeErr := resp.Body.Close(); err != nil || closeErr != nil || len(raw) > limit || resp.StatusCode != want {
		return false
	}
	if want == http.StatusUnauthorized {
		return resp.Header.Get("WWW-Authenticate") == "Bearer" && string(raw) == "unauthorized\n"
	}
	return json.Unmarshal(raw, out) == nil
}
