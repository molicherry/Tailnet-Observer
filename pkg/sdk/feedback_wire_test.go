package sdk

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type feedbackTransport func(*http.Request) (*http.Response, error)

func (f feedbackTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFeedbackExchangeAcrossUploaderInstances(t *testing.T) {
	ctx := t.Context()
	fake := protocol.NewFakeClock(time.Date(2026, 12, 1, 14, 1, 0, 0, time.UTC))
	est := protocol.NewClockEstimator(fake, protocol.DefaultClockConfig())
	n := 0
	batch := protocol.TelemetryBatch{SchemaVersion: 1, BootID: "boot", TargetNamespaceKey: "target", Node: protocol.NodeSnapshot{Binding: testBinding(), AgentMode: protocol.AgentModeLite},
		IdempotencyKey: protocol.IdempotencyKey{InstanceID: "instance", SessionID: "run", AgentID: "agent"}}
	const origin = "https://server.example.test"
	base, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	token := protocol.NewSecretString(rand.Text())
	defer token.Clear()
	var prevT1, prevT4 time.Time
	client := &VerifiedHTTPClient{Channel: ChannelVerifiedTailnet, BaseURL: base, HTTPClient: &http.Client{
		Transport: feedbackTransport(func(req *http.Request) (*http.Response, error) {
			n++
			defer func() {
				if err := req.Body.Close(); err != nil {
					t.Error(err)
				}
			}()
			if req.Header.Get(protocol.QueueHealthHeader) != "1/5/7/0" {
				t.Error("missing queue report")
			}
			reply := protocol.ReportedClockReceipt(req.Header.Values(protocol.ClockReceiptHeader))
			if n == 2 {
				if reply == nil || reply.Sequence != 1 || !reply.T1.Equal(prevT1) || !reply.T4.Equal(prevT4) {
					t.Error("lost previous exchange across uploader recreation")
				}
			} else if len(req.Header.Values(protocol.ClockReceiptHeader)) != 0 {
				t.Error("unexpected measurement on first send or after invalid exchange")
			}
			var got protocol.TelemetryBatch
			raw, err := io.ReadAll(req.Body)
			if err != nil || json.Unmarshal(raw, &got) != nil || got.ClockExchange == nil || !got.SentAt.Equal(got.ClockExchange.T1) ||
				!got.ClockExchange.T2.IsZero() || !got.ClockExchange.T3.IsZero() || !got.ClockExchange.T4.IsZero() ||
				bytes.Contains(raw, []byte("sample_failures")) {
				t.Fatal("request modified the original evidence")
			}
			prevT1 = got.SentAt
			fake.Advance(10 * time.Millisecond)
			t2 := fake.Now().Add(13 * time.Second)
			fake.Advance(4 * time.Millisecond)
			t3 := fake.Now().Add(13 * time.Second)
			fake.Advance(10 * time.Millisecond)
			prevT4 = fake.Now()
			x := &protocol.ClockExchangeWire{T1: prevT1, T2: t2, T3: t3}
			if n == 2 {
				x.T1 = x.T1.Add(-time.Nanosecond)
			}
			body, err := json.Marshal(protocol.BatchAck{SchemaVersion: 1, BatchID: got.BatchID, IdempotencyKey: got.IdempotencyKey, AckedThroughSeq: got.IdempotencyKey.Sequence, ClockExchange: x})
			if err != nil {
				t.Fatal(err)
			}
			header := make(http.Header)
			header.Set(protocol.ServerVersionHeader, "25d")
			return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
		}),
	}}
	var previous *PrivateReceipt
	for i, id := range []string{"first", "second", "third"} {
		up, err := NewHTTPUploader(HTTPUploaderConfig{Client: client, Credentials: protocol.CredentialInput{Token: token}, Clock: fake, ClockEstimator: est, PrivateClientVersion: "25d"})
		if err != nil {
			t.Fatal(err)
		}
		batch.BatchID = id
		batch.IdempotencyKey.Sequence = uint64(i + 1)
		// Even a reused batch pointer cannot cause an earlier exchange to
		// be sent in the JSON on a subsequent attempt.
		batch.ClockExchange = &protocol.ClockExchangeWire{T4: fake.Now()}
		original := *batch.ClockExchange
		_, next, err := up.SendBatchWithFeedback(ctx, batch, &protocol.QueueHealth{Pending: 5, Discarded: 7}, previous)
		up.Scrub()
		if err != nil || (next == nil) != (i == 1) || *batch.ClockExchange != original ||
			(up.ClockExchangeRejectCount() == 1) != (i == 1) {
			t.Fatal("unexpected feedback result", i, err)
		}
		previous = next
		fake.Advance(15 * time.Second)
	}
	if v := est.Estimate(); !v.HasEstimate || v.ClockOffsetMs != 13000 || v.RTTMs != 20 || n != 3 {
		t.Fatal("clock measurement or request count")
	}
}
