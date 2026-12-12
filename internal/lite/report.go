package lite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// Report submits one snapshot. A retry must pass the same batch (including
// BatchID, sequence and snapshot). Only the SDK refreshes transport timestamps.
// The host must supply an instance-bound dialer and an independent peer check.
func Report(ctx context.Context, policy sdk.DialPolicyConfig, token protocol.SecretString, batch protocol.TelemetryBatch) (protocol.BatchAck, error) {
	var empty protocol.BatchAck
	ns := protocol.NamespaceBinding{
		ServerNodeID: policy.ExpectedServerNodeID, TailnetID: batch.Node.Binding.TailnetID,
		LocalNodeID: batch.Node.Binding.NodeID, InstanceID: batch.IdempotencyKey.InstanceID,
		ServerURL: policy.ServerBaseURL, Channel: policy.TransportMode,
	}
	if ingest.Target(ns) == nil || policy.VerifyTailnetPeer == nil || !token.IsSet() || batch.TargetNamespaceKey != ns.Key() ||
		batch.Validate() != nil || !ingest.ValidBatch(&batch) {
		return empty, errors.New("invalid Lite report or target binding")
	}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return empty, err
	}
	defer client.CloseIdleConnections()
	reg := protocol.Registration{SchemaVersion: batch.SchemaVersion, AgentID: batch.IdempotencyKey.AgentID,
		InstanceID: ns.InstanceID, TargetNamespaceKey: ns.Key(), Binding: batch.Node.Binding}
	raw, err := json.Marshal(reg)
	if err != nil {
		return empty, errors.New("cannot encode registration")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath("api/v1/agents/register").String(), bytes.NewReader(raw))
	if err != nil {
		return empty, errors.New("cannot create registration request")
	}
	req.Header.Set("Authorization", "Bearer "+token.Value())
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return empty, protocol.RedactError(err, token.Value())
	}
	if err := resp.Body.Close(); err != nil {
		return empty, errors.New("registration response interrupted")
	}
	if resp.StatusCode != http.StatusNoContent {
		return empty, fmt.Errorf("registration rejected (HTTP %d)", resp.StatusCode)
	}
	up, err := sdk.NewHTTPUploader(sdk.HTTPUploaderConfig{
		Client: client, Credentials: protocol.CredentialInput{Token: token}, UseGzip: true,
	})
	if err != nil {
		return empty, err
	}
	defer up.Scrub()
	ack, err := up.SendBatch(ctx, batch)
	if err != nil {
		return empty, err
	}
	if ack.SchemaVersion != batch.SchemaVersion || ack.IdempotencyKey != batch.IdempotencyKey ||
		ack.BatchID != batch.BatchID || ack.AckedThroughSeq != batch.IdempotencyKey.Sequence || ack.ConflictCount != 0 {
		return empty, errors.New("server did not confirm this Lite snapshot")
	}
	return ack, nil
}
