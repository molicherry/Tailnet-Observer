// Package enroll implements the private, writer-only enrollment handshake.
// Android Full and desktop/CLI adapters share the exact same proof and
// response validation. Callers provide a locally authenticated peer policy.
package enroll

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"regexp"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

var (
	ErrJoin     = errors.New("cannot confirm the private collector service or enrollment response")
	ErrDenied   = errors.New("collector request rejected or expired. Check the request on the paired administrator device")
	ErrIdentity = errors.New("unable to confirm private peer")
	digest      = regexp.MustCompile("^[0-9a-f]{64}$")
)

func WithProof(base sdk.DialPolicyConfig, ns protocol.NamespaceBinding, address netip.Addr, full bool) sdk.DialPolicyConfig {
	policy := base
	policy.VerifyTailnetPeer = func(ctx context.Context, ip netip.Addr, id string) error {
		if ip != address || id != ns.ServerNodeID || base.VerifyTailnetPeer == nil {
			return sdk.ErrPeerVerificationFailed
		}
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return sdk.ErrPeerVerificationFailed
		}
		challenge := hex.EncodeToString(nonce[:])
		var reply struct {
			Proof string `json:"proof"`
		}
		if err := postCollector(ctx, base, "verify", "", challenge, &reply, full); err != nil {
			return err
		}
		if reply.Proof != ingest.WriterProof(ns, ns.LocalNodeID, challenge, full) {
			return sdk.ErrPeerVerificationFailed
		}
		return base.VerifyTailnetPeer(ctx, ip, id)
	}
	return policy
}

func postCollector(ctx context.Context, policy sdk.DialPolicyConfig, action, token, value string, out any, full bool) error {
	if !digest.MatchString(value) || !(action == "verify" && token == "" || action == "request" && digest.MatchString(token)) {
		return ErrIdentity
	}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return ErrJoin
	}
	defer client.CloseIdleConnections()
	data, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		return ErrJoin
	}
	prefix := "api/v1/collectors"
	if full {
		prefix += "/full"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath(prefix, action).String(), bytes.NewReader(data))
	if err != nil {
		return ErrJoin
	}
	req.Header.Set("Content-Type", "application/json")
	if action == "request" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		// Preserve temporary failure of the separate, anonymous request. An
		// existing outbox may still buffer locally while the server is down.
		if errors.Is(err, ErrJoin) {
			return ErrJoin
		}
		if errors.Is(err, ErrDenied) {
			return ErrDenied
		}
		if errors.Is(err, sdk.ErrPeerVerificationFailed) {
			return ErrIdentity
		}
		return ErrJoin
	}
	const limit = 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.Body.Close() != nil || err != nil || len(raw) > limit {
		return ErrJoin
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict:
		return ErrDenied
	case http.StatusOK:
	default:
		return ErrJoin
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if resp.Header.Get("Content-Type") != "application/json" || dec.Decode(out) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return ErrJoin
	}
	return nil
}

func Request(ctx context.Context, policy sdk.DialPolicyConfig, ns protocol.NamespaceBinding, agent, token string) (string, error) {
	if ingest.Target(ns) == nil || !ingest.ValidCollectorID(agent) || ingest.EmbeddedCollector(agent) || policy.ExpectedServerNodeID != ns.ServerNodeID || policy.ServerBaseURL != ns.ServerURL || policy.TransportMode != ns.Channel {
		return "", ErrIdentity
	}
	var reply struct {
		Agent string `json:"agent_id"`
		State string `json:"state"`
	}
	if err := postCollector(ctx, policy, "request", token, ns.Key(), &reply, ingest.FullCollector(agent)); err != nil {
		return "", err
	}
	if reply.Agent != agent || (reply.State != "pending" && reply.State != "active") {
		return "", ErrJoin
	}
	return reply.State, nil
}
