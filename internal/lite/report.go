package lite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// Only scheduled private sends carry attempt-local evidence. The caller
// can retain the new receipt only after validating the complete ACK.
type reportHints struct {
	version        string
	seconds        int
	queue          *protocol.QueueHealth
	previous, next *sdk.PrivateReceipt
	continuous     bool
}

// Report submits one collector batch. A retry must pass the same batch (including
// BatchID, sequence and snapshot). Only the SDK refreshes transport timestamps.
// The host must supply an instance-bound dialer and an independent peer check.
func Report(ctx context.Context, policy sdk.DialPolicyConfig, token protocol.SecretString, batch protocol.TelemetryBatch) (protocol.BatchAck, error) {
	return reportInterval(ctx, policy, token, batch, &reportHints{version: buildversion.Current})
}

func reportInterval(ctx context.Context, policy sdk.DialPolicyConfig, token protocol.SecretString, batch protocol.TelemetryBatch, hints *reportHints) (protocol.BatchAck, error) {
	var empty protocol.BatchAck
	ns := protocol.NamespaceBinding{
		ServerNodeID: policy.ExpectedServerNodeID, TailnetID: batch.Node.Binding.TailnetID,
		LocalNodeID: batch.Node.Binding.NodeID, InstanceID: batch.IdempotencyKey.InstanceID,
		ServerURL: policy.ServerBaseURL, Channel: policy.TransportMode,
	}
	if ingest.Target(ns) == nil || policy.VerifyTailnetPeer == nil || !token.IsSet() || batch.TargetNamespaceKey != ns.Key() ||
		batch.Validate() != nil || !ingest.ValidBatchForChannel(&batch, policy.TransportMode) {
		return empty, errors.New("invalid collector report or target binding")
	}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return empty, err
	}
	defer client.CloseIdleConnections()
	reg := protocol.Registration{SchemaVersion: batch.SchemaVersion, AgentID: batch.IdempotencyKey.AgentID,
		InstanceID: ns.InstanceID, TargetNamespaceKey: ns.Key(), Binding: batch.Node.Binding}
	if err := registerAt(ctx, client, token, reg); err != nil {
		return empty, err
	}
	return uploadInterval(ctx, client, token, batch, hints)
}

// ConfirmRegistration checks a new or returning receiver before committing a
// selection. It never opens a queue, allocates a sequence or submits a sample.
func ConfirmRegistration(ctx context.Context, policy sdk.DialPolicyConfig, token protocol.SecretString, reg protocol.Registration) error {
	ns := protocol.NamespaceBinding{
		ServerNodeID: policy.ExpectedServerNodeID, TailnetID: reg.Binding.TailnetID,
		LocalNodeID: reg.Binding.NodeID, InstanceID: reg.InstanceID,
		ServerURL: policy.ServerBaseURL, Channel: policy.TransportMode,
	}
	if reg.SchemaVersion != protocol.CurrentSchemaVersion || !ingest.ValidID(reg.AgentID) || !ingest.ValidID(reg.InstanceID) ||
		!ingest.ValidBinding(reg.Binding) || ingest.Target(ns) == nil || !token.IsSet() || policy.VerifyTailnetPeer == nil ||
		reg.TargetNamespaceKey != ns.Key() || ns.ServerNodeID == ns.LocalNodeID {
		return errors.New("invalid private receiver registration")
	}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	return registerAt(ctx, client, token, reg)
}

func registerAt(ctx context.Context, client *sdk.VerifiedHTTPClient, token protocol.SecretString, reg protocol.Registration) error {
	raw, err := json.Marshal(reg)
	if err != nil {
		return errors.New("cannot encode registration")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath("api/v1/agents/register").String(), bytes.NewReader(raw))
	if err != nil {
		return errors.New("cannot create registration request")
	}
	req.Header.Set("Authorization", "Bearer "+token.Value())
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return protocol.RedactError(err, token.Value())
	}
	if err := resp.Body.Close(); err != nil {
		return errors.New("registration response interrupted")
	}
	if resp.StatusCode != http.StatusNoContent {
		// Use the same retry classification as the subsequent SDK upload.
		// Never echo a server-supplied response body or URL here.
		rejected := &sdk.UploadError{
			StatusCode: resp.StatusCode, Kind: sdk.FailureServerTransient, Message: "Lite registration rejected",
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			rejected.Kind = sdk.FailureAuthRejected
		case http.StatusConflict:
			rejected.Kind = sdk.FailureConflict
		default:
			if sec, err := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 32); err == nil {
				rejected.RetryAfter = time.Duration(sec) * time.Second
			}
		}
		return rejected
	}
	return nil
}

func uploadSnapshot(ctx context.Context, client *sdk.VerifiedHTTPClient, token protocol.SecretString, batch protocol.TelemetryBatch) (protocol.BatchAck, error) {
	return uploadInterval(ctx, client, token, batch, &reportHints{})
}

func uploadInterval(ctx context.Context, client *sdk.VerifiedHTTPClient, token protocol.SecretString, batch protocol.TelemetryBatch, hints *reportHints) (protocol.BatchAck, error) {
	var empty protocol.BatchAck
	up, err := sdk.NewHTTPUploader(sdk.HTTPUploaderConfig{
		PrivateClientVersion: hints.version,
		PrivateSampleSeconds: hints.seconds,
		Client:               client, Credentials: protocol.CredentialInput{Token: token}, UseGzip: true,
	})
	if err != nil {
		return empty, err
	}
	defer up.Scrub()
	var ack protocol.BatchAck
	var receipt *sdk.PrivateReceipt
	if hints.continuous && hints.version != "" {
		ack, receipt, err = up.SendBatchWithFeedback(ctx, batch, hints.queue, hints.previous)
	} else {
		ack, err = up.SendBatch(ctx, batch)
	}
	if err != nil {
		return empty, err
	}
	if ack.SchemaVersion != batch.SchemaVersion || ack.IdempotencyKey != batch.IdempotencyKey ||
		ack.BatchID != batch.BatchID || ack.AckedThroughSeq != batch.IdempotencyKey.Sequence ||
		ack.ConflictCount != 0 || ack.AcceptedCount < 0 || ack.DuplicateCount < 0 || ack.QuarantinedCount < 0 ||
		ack.AcceptedCount > len(batch.Events) || ack.DuplicateCount > len(batch.Events) ||
		ack.QuarantinedCount > len(batch.Events) || ack.AcceptedCount+ack.DuplicateCount+ack.QuarantinedCount != len(batch.Events) {
		return empty, errors.New("server did not confirm this collector batch")
	}
	hints.next = receipt
	return ack, nil
}
