package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const fixture = `{
	"BackendState":"Running",
	"AuthURL":"https://auth.example.invalid/login/secret",
	"Health":["tskey-private", "obs_tok_private", "-----BEGIN PRIVATE KEY-----dummy-----END PRIVATE KEY-----","business-content"],
	"Self":{"ID":"node-1","TailscaleIPs":["100.64.0.1"]},
	"Peer":{"nodekey:hidden":{"ID":"node-2","Active":true,"CurAddr":"192.0.2.1:1234"}}
}`

func TestSnapshotStdin(t *testing.T) {
	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"snapshot", "-stdin", "-tailnet-id", "tn"}, io.NopCloser(strings.NewReader(fixture)), &out, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("snapshot returned %d and stderr %q", code, stderr.String())
	}
	var node protocol.NodeSnapshot
	if err := json.Unmarshal(out.Bytes(), &node); err != nil {
		t.Fatal(err)
	}
	if node.Binding.NodeID != "node-1" || node.Binding.TailnetID != "tn" || node.ProbeMode != protocol.ProbeModePassive ||
		len(node.Peers) != 1 || node.Peers[0].PathType != protocol.PathTypeDirectIPv4 || node.Peers[0].RTTMs != nil {
		t.Fatal("expected one passive snapshot with observed path and unknown RTT")
	}
	for _, forbidden := range []string{"secret", "tskey-", "obs_tok", "PRIVATE KEY", "business-content", "nodekey:", "192.0.2."} {
		if strings.Contains(out.String(), forbidden) {
			t.Fatalf("snapshot leaked %q", forbidden)
		}
	}
}

func TestArgsCheckedBeforeReadingStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("ProgramFiles", dir)
	for _, tc := range []struct {
		args string
		want int
	}{
		{"", 2}, {"--help", 0}, {"snapshot -h", 0}, {"unknown", 2},
		{"snapshot", 2}, {"snapshot -stdin", 2},
		{"snapshot -tailnet-id tskey-private", 2},
		{"snapshot -tailnet-id tn -token obs_tok_private", 2},
		{"snapshot -tailnet-id tn -tailnet-id other", 2},
		{"snapshot -tailnet-id tn -stdin=false", 2},
		{"snapshot -tailnet-id tn -stdin -stdin", 2},
		{"snapshot -tailnet-id tn extra", 2},
		{"snapshot -tailnet-id tn", 1}, // no CLI in the temporary search path
	} {
		in := strings.NewReader(fixture)
		var buf bytes.Buffer
		code := run(t.Context(), strings.Fields(tc.args), io.NopCloser(in), &buf, &buf)
		if code != tc.want || in.Len() != len(fixture) || strings.Contains(buf.String(), "private") ||
			(tc.want != 1 && !strings.Contains(buf.String(), "Usage:")) {
			t.Fatalf("unexpected handling of %q, code %d", tc.args, code)
		}
	}
}

type failingIO struct{}

func (failingIO) Read([]byte) (int, error)  { return 0, errors.New("tskey-private") }
func (failingIO) Write([]byte) (int, error) { return 0, errors.New("tskey-private") }

func TestStdinFailures(t *testing.T) {
	oversize := strings.NewReader(strings.Repeat(" ", protocol.MaxUncompressedBatchBytes+32))
	for _, tc := range []struct {
		in  io.Reader
		out io.Writer
	}{
		{strings.NewReader(`{"AuthURL":"tskey-private"}`), io.Discard},
		{oversize, io.Discard},
		{failingIO{}, io.Discard},
		{strings.NewReader(fixture), failingIO{}},
	} {
		var stderr bytes.Buffer
		code := run(t.Context(), []string{"snapshot", "-tailnet-id=tn", "-stdin"}, io.NopCloser(tc.in), tc.out, &stderr)
		if code != 1 || stderr.Len() == 0 || strings.Contains(stderr.String(), "private") {
			t.Fatal("failed input or output must return 1 without echoing private data")
		}
	}
	if oversize.Len() != 31 {
		t.Fatal("read past the status size limit")
	}
}

func TestCancelBlockedStdin(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, w := io.Pipe()
	defer w.Close()
	done := make(chan error, 1)
	go func() {
		_, err := fromStdin(ctx, r, "tn")
		done <- err
	}()
	// Make sure the reader has started and remains blocked awaiting EOF.
	if _, err := w.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected error %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation failed to interrupt stdin")
	}
}
