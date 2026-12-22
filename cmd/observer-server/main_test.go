package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestLocalSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	var output bytes.Buffer
	cmd := func(action, tn, body string) error {
		t.Helper()
		output.Reset()
		return run(t.Context(), []string{action, "-tailnet-id", tn, "-data-dir", dir}, strings.NewReader(body), &output)
	}
	if err := cmd("nodes", "tn", ""); err == nil {
		t.Fatal("query created a database")
	}
	s, err := lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"node","TailscaleIPs":["100.64.0.1"]},"Peer":{"hidden":{"ID":"peer","Relay":"home","Active":false}}}`), "tn")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"{}", string(raw) + "{}", strings.Replace(string(raw), `"hostname":""`, `"hostname":"tskey-secret"`, 1)} {
		if err := cmd("import-local", "tn", body); err == nil || output.Len() != 0 {
			t.Fatal("accepted an invalid snapshot")
		}
	}
	if err := cmd("import-local", "other", string(raw)); err == nil {
		t.Fatal("cross-tailnet snapshot accepted")
	}
	if err := cmd("import-local", "tn", string(raw)); err != nil {
		t.Fatal(err)
	}
	var ack protocol.BatchAck
	if err := json.Unmarshal(output.Bytes(), &ack); err != nil || ack.AckedThroughSeq != 1 {
		t.Fatal("no persistence acknowledgement")
	}
	if err := cmd("nodes", "tn", ""); err != nil {
		t.Fatal(err)
	}
	var nodes []storage.Node
	if err := json.Unmarshal(output.Bytes(), &nodes); err != nil || len(nodes) != 1 || nodes[0].Snapshot == nil || len(nodes[0].Snapshot.Peers) != 1 {
		t.Fatal("missing snapshot")
	}
	if p := nodes[0].Snapshot.Peers[0]; p.PathType != protocol.PathTypeUnknown || p.RTTMs != nil || p.Activity != protocol.ActivityIdle {
		t.Fatal("idle peer reported invented path or latency")
	}
	if err := cmd("nodes", "other", ""); err != nil || strings.TrimSpace(output.String()) != "[]" {
		t.Fatal("query crossed network boundary")
	}
}
