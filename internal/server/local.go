package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// ImportLocal accepts one snapshot from the operator's stdin, never from a
// socket. Local imports have a separate database and identity namespace.
func ImportLocal(ctx context.Context, db *storage.Store, tailnetID string, input io.Reader) (protocol.BatchAck, error) {
	limited := &io.LimitedReader{R: input, N: protocol.MaxUncompressedBatchBytes + 1}
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	var node protocol.NodeSnapshot
	if dec.Decode(&node) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || limited.N == 0 ||
		!ingest.ValidSnapshot(node) || node.Binding.TailnetID != tailnetID {
		return protocol.BatchAck{}, errors.New("expected one passive Lite snapshot for the configured Tailnet")
	}
	key := protocol.IdempotencyKey{
		AgentID: "local-" + node.Binding.NodeID, InstanceID: "local-cli",
		SessionID: rand.Text(), Sequence: 1,
	}
	if err := db.Register(ctx, key.AgentID, key.InstanceID, node.Binding); err != nil {
		return protocol.BatchAck{}, err
	}
	return db.Ingest(ctx, &protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, BatchID: rand.Text(),
		IdempotencyKey: key, SentAt: time.Now().UTC(), Node: node,
	})
}
