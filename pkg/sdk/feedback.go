package sdk

import (
	"context"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// PrivateReceipt is an opaque, process-local completion of a private exchange.
// Only SendBatchWithFeedback can consume it, on a later batch for the same
// registered agent, uploader endpoint, target, boot and session.
type PrivateReceipt struct {
	endpoint, namespace, boot string
	key                       protocol.IdempotencyKey
	receipt                   protocol.ClockReceipt
}

type privateFeedback struct {
	queue          *protocol.QueueHealth
	previous, next *PrivateReceipt
}

// SendBatchWithFeedback submits one attempt's structured delivery evidence.
// Nothing is appended to the durable batch. Pass the returned receipt at most
// once, on the next private send by this process. Never persist the receipt.
func (u *HTTPUploader) SendBatchWithFeedback(ctx context.Context, batch protocol.TelemetryBatch, queue *protocol.QueueHealth, previous *PrivateReceipt) (protocol.BatchAck, *PrivateReceipt, error) {
	if u.clientVersion == "" || u.client.Channel != ChannelVerifiedTailnet {
		return protocol.BatchAck{}, nil, fmt.Errorf("%w: feedback requires a versioned private uploader", ErrInvalidDialPolicy)
	}
	feedback := privateFeedback{queue: queue, previous: previous}
	ack, err := u.sendBatch(ctx, batch, &feedback)
	return ack, feedback.next, err
}

func (p *PrivateReceipt) header(endpoint string, b protocol.TelemetryBatch, now time.Time) string {
	k := b.IdempotencyKey
	if p == nil || p.endpoint != endpoint || p.namespace != b.TargetNamespaceKey || p.boot != b.BootID ||
		p.key.SessionID != k.SessionID || p.key.AgentID != k.AgentID || p.key.InstanceID != k.InstanceID ||
		k.Sequence <= p.key.Sequence || now.Before(p.receipt.T4) || now.Sub(p.receipt.T1) >= protocol.ClockReceiptLifetime {
		return ""
	}
	return p.receipt.HeaderValue()
}

func matchesExchange(batch protocol.TelemetryBatch, ack protocol.BatchAck, t1, t4 time.Time) bool {
	x := ack.ClockExchange
	if x == nil || !x.T1.Equal(t1) || !x.T4.IsZero() || !batch.SentAt.Equal(t1) ||
		ack.SchemaVersion != batch.SchemaVersion || ack.BatchID != batch.BatchID ||
		ack.IdempotencyKey != batch.IdempotencyKey || ack.AckedThroughSeq != batch.IdempotencyKey.Sequence ||
		ack.ConflictCount != 0 || ack.QuarantinedCount != 0 || ack.DuplicateCount != 0 || ack.AcceptedCount != len(batch.Events) {
		return false
	}
	// With real timestamps Go keeps a local monotonic reading in addition to
	// the UTC value. An intervening suspending clock step invalidates t4.
	wall := t4.UTC().Sub(t1.UTC())
	return (wall-t4.Sub(t1)).Abs() <= time.Millisecond && wall >= 0 && wall < protocol.ClockReceiptLifetime
}

func privateReceipt(endpoint string, b protocol.TelemetryBatch, ack protocol.BatchAck, t1, t4 time.Time) *PrivateReceipt {
	k := b.IdempotencyKey
	if ack.ServerVersion == "" || endpoint == "" || b.BootID == "" || b.TargetNamespaceKey == "" ||
		k.InstanceID == "" || k.SessionID == "" || k.AgentID == "" || !matchesExchange(b, ack, t1, t4) {
		return nil
	}
	sample := ack.ClockExchange.Sample()
	sample.T1, sample.T4 = t1.UTC(), t4.UTC()
	if !protocol.ComputeExchange(sample, protocol.DefaultClockConfig().MaxValidRTT).Valid {
		return nil
	}
	receipt := protocol.ClockReceipt{Sequence: k.Sequence, T1: sample.T1, T4: sample.T4}
	if receipt.HeaderValue() == "" {
		return nil
	}
	return &PrivateReceipt{endpoint: endpoint, namespace: b.TargetNamespaceKey, boot: b.BootID, key: k, receipt: receipt}
}
