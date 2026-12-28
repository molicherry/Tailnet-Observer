package manager

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

const (
	historyVersion = "observer-manager-history-v1"
	controlFile    = "control.json"
	maxAudit       = 96
)

// HistoryReceipt intentionally contains no approval IDs, targets or reports.
type HistoryReceipt struct {
	Operation string `json:"operation"`
	Format    string `json:"format"`
	ID        string `json:"id"`
	Nodes     int    `json:"nodes"`
	Plans     int    `json:"plans"`
	Entries   int    `json:"entries"`
}

type historyRecord struct {
	Format  string `json:"format"`
	History State  `json:"history"`
}

// The only production implementation is the local Linux service account.
// There is no backup verb on any IPC channel.
type historyFiles interface {
	read(context.Context, string) ([]byte, error)
	publish(context.Context, string, []byte) error
}

func terminal(phase string) bool {
	switch phase {
	case "cancelled", "completed", "rolled_back", "failed":
		return true
	}
	return false
}

func auditEvent(e Entry) bool {
	if e.At <= 0 || !d.Action(e.Action) || !d.ID(e.ID) || !d.Digest(e.Digest) {
		return false
	}
	change := d.Changes(e.Action)
	switch e.Actor {
	case "server":
		return e.Phase == "awaiting_approval"
	case "operator":
		return e.Phase == "approved" || e.Phase == "cancelled" || change && e.Phase == "confirming"
	case "clock":
		return e.Phase == "cancelled" || !change && e.Phase == "failed" ||
			change && (e.Phase == "rollback_pending" || e.Phase == "reconciling")
	case "runner":
		return e.Phase == "completed" || e.Phase == "cancelled" || e.Phase == "failed" ||
			change && (e.Phase == "awaiting_commit" || e.Phase == "rolled_back" ||
				e.Phase == "reconciling" || e.Phase == "rollback_pending")
	}
	return false
}

// Do not call State.next here. Even an expired request must be resolved by
// the running Manager and durably recorded before its history can be saved.
func historyOnly(s State) (State, error) {
	if !s.Data.Valid() || len(s.Data.Nodes) == 0 || len(s.Audit) > maxAudit {
		return State{}, denied
	}
	out := s.clone()
	nodes := make(map[string]bool, len(out.Data.Nodes))
	for i, n := range out.Data.Nodes {
		if strings.HasPrefix(n.Node, "tskey-") {
			return State{}, denied
		}
		nodes[n.Node] = true
		// Keep the time of the historical observation, not a fresh report.
		// Report.Allows refuses every action until this Runner checks in.
		out.Data.Nodes[i].Report = d.Report{Node: n.Node, Version: n.Version, Revision: n.Revision, State: "unavailable"}
	}
	last := make(map[string]Entry, len(out.Audit))
	for _, e := range out.Audit {
		if !nodes[e.Node] || !auditEvent(e) {
			return State{}, denied
		}
		if prev, ok := last[e.ID]; ok && (terminal(prev.Phase) || prev.Node != e.Node ||
			prev.Digest != e.Digest || prev.Action != e.Action) {
			return State{}, denied
		}
		last[e.ID] = e
	}
	// The audit ring and the plan list have different capacities. An old
	// plan may legitimately have no entries left in a full ring.
	for _, e := range last {
		if !terminal(e.Phase) {
			return State{}, denied
		}
	}
	seen := make(map[string]bool, len(out.Data.Plans))
	for _, p := range out.Data.Plans {
		if !terminal(p.Phase) || seen[p.ID] || p.Phase == "rolled_back" && !d.Changes(p.Action) {
			return State{}, denied
		}
		seen[p.ID] = true
		e, ok := last[p.ID]
		if !ok && len(out.Audit) < maxAudit || ok && (p.Node != e.Node || p.Digest != e.Digest ||
			p.Action != e.Action || p.Phase != e.Phase) {
			return State{}, denied
		}
	}
	return out, nil
}

func historyDigest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func readHistory(ctx context.Context, files historyFiles, id string) (State, error) {
	if !d.Digest(id) {
		return State{}, denied
	}
	raw, err := files.read(ctx, "history-"+id+".json")
	if err != nil {
		return State{}, err
	}
	defer clear(raw)
	var rec historyRecord
	if historyDigest(raw) != id || derpipc.Decode(raw, &rec) != nil || rec.Format != historyVersion {
		return State{}, denied
	}
	s, err := historyOnly(rec.History)
	if err != nil {
		return State{}, err
	}
	// Reject an otherwise well-formed archive containing live observations.
	for _, n := range rec.History.Data.Nodes {
		if n.State != "unavailable" || n.Counters != nil || n.Endpoint != "" || n.Checked != 0 || n.Since != 0 {
			return State{}, denied
		}
	}
	return s, ctx.Err()
}

func createHistory(ctx context.Context, files historyFiles) (string, error) {
	raw, err := files.read(ctx, controlFile)
	if err != nil {
		return "", err
	}
	defer clear(raw)
	var s State
	if derpipc.Decode(raw, &s) != nil {
		return "", denied
	}
	filtered, err := historyOnly(s)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(historyRecord{Format: historyVersion, History: filtered})
	if err != nil || len(data) > d.MaxWire {
		return "", denied
	}
	id := historyDigest(data)
	return id, files.publish(ctx, "history-"+id+".json", data)
}

func runHistory(ctx context.Context, files historyFiles, args []string) (HistoryReceipt, error) {
	var empty HistoryReceipt
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	var id string
	switch {
	case len(args) == 1 && args[0] == "create":
		var err error
		id, err = createHistory(ctx, files)
		if err != nil {
			return empty, err
		}
	case len(args) == 2 && (args[0] == "verify" || args[0] == "restore-copy") && d.Digest(args[1]):
		id = args[1]
	default:
		return empty, denied
	}
	s, err := readHistory(ctx, files, id)
	if err != nil {
		return empty, err
	}
	if args[0] == "restore-copy" {
		dst := "control-" + id + ".restore"
		data, err := json.Marshal(s)
		if err != nil || len(data) > d.MaxWire {
			return empty, denied
		}
		if err = files.publish(ctx, dst, data); err != nil {
			return empty, err
		}
		readback, err := files.read(ctx, dst)
		if err != nil {
			return empty, err
		}
		defer clear(readback)
		if !bytes.Equal(data, readback) {
			return empty, denied
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return HistoryReceipt{Operation: args[0], Format: historyVersion, ID: id,
		Nodes: len(s.Data.Nodes), Plans: len(s.Data.Plans), Entries: len(s.Audit)}, nil
}
