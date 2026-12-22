package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

var errReceiptUnavailable = errors.New("embedded approval receipt unavailable")

func resolveGrant(ctx context.Context, c Config, a Adapter, poll time.Duration) (ingest.EmbeddedGrant, error) {
	var empty ingest.EmbeddedGrant
	in := protocol.CredentialInput{Token: c.Token, BootstrapToken: c.BootstrapToken, TokenRef: c.TokenRef}
	defer in.Scrub()
	mode, err := in.Mode()
	if err != nil || mode == protocol.CredentialModeNone || strings.TrimSpace(c.TokenRef) != c.TokenRef || a == nil || poll <= 0 {
		return empty, ingest.ErrEmbeddedBinding
	}
	if mode == protocol.CredentialModeToken {
		return ingest.BindEmbedded(c.Token, c.Server, c.ServerNodeID, c.ServerTailnetIP, c.Self)
	}
	id := c.TokenRef
	var ticket ingest.EmbeddedGrant
	if mode == protocol.CredentialModeBootstrapToken {
		ticket, err = ingest.BindInvitation(c.BootstrapToken, c.Server, c.ServerNodeID, c.ServerTailnetIP, c.Self)
		if err != nil {
			return empty, ingest.ErrEmbeddedBinding
		}
		defer ticket.Bearer.Clear()
		id = ingest.InvitationID(ticket.Namespace, c.Self, sha256.Sum256([]byte(ticket.Bearer.Value())))
	}
	if !ingest.ValidInvitation(id) {
		return empty, ingest.ErrEmbeddedBinding
	}
	if _, busy := active.LoadOrStore(id, struct{}{}); busy {
		return empty, ingest.ErrEmbeddedBinding
	}
	defer active.Delete(id)
	if ticket.Bearer.IsSet() {
		ip, err := netip.ParseAddr(ticket.Address)
		check, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err != nil || a.Verify(check, c.Self, ip, c.ServerNodeID) != nil || check.Err() != nil {
			return empty, ingest.ErrEmbeddedBinding
		}
		cancel()
	}
	g, err := machineGrant(ctx, c, id, ticket)
	if err != nil {
		return empty, err
	}
	if err := awaitApproval(ctx, a, id, g, ticket.Bearer, poll); err != nil {
		g.Bearer.Clear()
		return empty, err
	}
	return g, nil
}

// Even a response lost after commit is recovered using only the device's
// credential. Never replay the ticket in the same attempt, or send it to
// check whether the operator has approved a pending identity.
func awaitApproval(parent context.Context, a Adapter, id string, g ingest.EmbeddedGrant, proof protocol.SecretString, poll time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	defer proof.Clear()
	canClaim := proof.IsSet()
	policy := privatePolicy(a, g)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := receipt(ctx, policy, g.Agent, g.Bearer, "bootstrap-state", g.Namespace.Key()+"."+id)
		if err == nil {
			switch state {
			case "active":
				return nil
			case "pending":
				canClaim = false
			case "missing":
				if !canClaim {
					return ingest.ErrEmbeddedBinding
				}
				canClaim = false
				m := sha256.Sum256([]byte(g.Bearer.Value()))
				state, err = receipt(ctx, policy, g.Agent, proof, "bootstrap", hex.EncodeToString(m[:]))
				proof.Clear()
				if err == nil && state != "pending" {
					return ingest.ErrEmbeddedBinding
				}
			default:
				return ingest.ErrEmbeddedBinding
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !errors.Is(err, errReceiptUnavailable) {
			return ingest.ErrEmbeddedBinding
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// A new private client per operation forces a fresh peer check and anonymous
// challenge, including on pooled-connection capable platforms.
func receipt(ctx context.Context, policy sdk.DialPolicyConfig, agent string, bearer protocol.SecretString, route, value string) (string, error) {
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return "", ingest.ErrEmbeddedBinding
	}
	defer client.CloseIdleConnections()
	body, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		return "", ingest.ErrEmbeddedBinding
	}
	defer clear(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath("api/v1/collectors/embedded", route).String(), bytes.NewReader(body))
	if err != nil {
		return "", ingest.ErrEmbeddedBinding
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer.Value())
	res, err := client.HTTPClient.Do(req)
	if err != nil {
		if errors.Is(err, sdk.ErrRedirectBlocked) || errors.Is(err, sdk.ErrUntrustedTransport) ||
			errors.Is(err, sdk.ErrPeerVerificationFailed) && !errors.Is(err, sdk.ErrTailnetUnreachable) {
			return "", ingest.ErrEmbeddedBinding
		}
		return "", errReceiptUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 513))
	defer clear(raw)
	closeErr := res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return "", errReceiptUnavailable
	}
	if res.StatusCode != http.StatusOK || len(raw) > 512 {
		return "", ingest.ErrEmbeddedBinding
	}
	if errors.Join(err, closeErr, ctx.Err()) != nil {
		return "", errReceiptUnavailable
	}
	for _, state := range []string{"pending", "active", "missing"} {
		want, err := json.Marshal(map[string]string{"agent_id": agent, "state": state})
		if err == nil && bytes.Equal(bytes.TrimSpace(raw), want) {
			return state, nil
		}
	}
	return "", ingest.ErrEmbeddedBinding
}
