package derpipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestFrameRejectsAmbiguousAndUnboundedInput(t *testing.T) {
	type message struct {
		Node string `json:"node"`
	}
	var req message
	for _, input := range []string{`{}`, `null`, `{"Node":"east"}`, `{"node":"east","node":"west"}`, `{"node":"east","command":"exec"}`, `{"node":"east"}{}`, `{"node": "east"}`} {
		if Decode([]byte(input), &req) == nil {
			t.Fatal("accepted a noncanonical message", input)
		}
	}
	var buf bytes.Buffer
	if err := Write(&buf, message{"east"}); err != nil {
		t.Fatal(err)
	}
	b, err := Read(&buf)
	if err != nil || Decode(b, &req) != nil || req.Node != "east" {
		t.Fatal("invalid round trip")
	}
	if Write(&buf, make([]byte, d.MaxWire)) == nil || buf.Len() != 0 {
		t.Fatal("oversized write")
	}
	for _, length := range []uint32{0, 1, d.MaxWire + 1, 1 << 31} {
		if err := binary.Write(&buf, binary.BigEndian, length); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(&buf); err == nil {
			t.Fatal("zero, truncated or oversized frame")
		}
	}
}

func TestCancelUnblocksBothEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan error, 1)
	go func() { done <- Exchange(ctx, a, struct{}{}, &struct{}{}) }()
	if _, err := Read(b); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("request passed on cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not interrupt read")
	}
}

// A service owns resources used by its workers. In particular, the bridge
// clears its application identity as soon as Serve returns.
func TestShutdownDrainsAcceptedHandlers(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release, entered := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, l, func(ctx context.Context, c net.Conn) error {
			close(entered)
			<-ctx.Done()
			<-release
			return nil
		})
	}()
	c, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	select {
	case <-done:
		t.Fatal("listener returned while an accepted handler was still using its resources")
	case <-time.After(80 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("drain blocked")
	}
}
