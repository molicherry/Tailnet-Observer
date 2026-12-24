package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

const collectorRoute = "api/v1/collectors"

var errRoster = errors.New("cannot confirm the paired collector list or selected source")

func readRoster(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential) (server.CollectorRoster, error) {
	var roster server.CollectorRoster
	if c.Role != "reader" || !readPinnedJSON(ctx, policy, c.Token, collectorRoute, http.StatusOK, &roster) || !validRoster(roster, c) {
		return server.CollectorRoster{}, errRoster
	}
	return roster, nil
}

func validRoster(r server.CollectorRoster, c liteCredential) bool {
	if r.ServerTime.IsZero() || r.Target != nil || len(r.Pending) > 0 || len(r.Sources) < 1 || len(r.Sources) > storage.MaxAdditionalCollectors+1 {
		return false
	}
	nodes, agents := map[string]bool{}, map[string]bool{}
	haveHost := false
	for i, s := range r.Sources {
		mode := ingest.WriterMode(s.AgentID)
		identity := string(mode) + "/" + s.NodeID
		if !ingest.ValidID(s.AgentID) || !ingest.ValidID(s.InstanceID) || !ingest.ValidID(s.NodeID) ||
			s.Local != (s.NodeID == c.Namespace.ServerNodeID) || nodes[identity] || agents[s.AgentID] || s.Primary != (i == 0) ||
			(s.Mode != "" && s.Mode != mode) || (ingest.CoreCollector(s.AgentID) && (s.Mode != mode || s.Primary)) ||
			(s.MachineName != "" && !protocol.ValidMachineName(s.MachineName)) ||
			(s.SampledAt == nil) != (s.FreshUntil == nil) || (!s.Registered && (s.SampledAt != nil || s.ReportingUntil != nil || s.MachineName != "")) {
			return false
		}
		if s.Local {
			if haveHost || s.Primary || mode == protocol.AgentModeEmbedded {
				return false
			}
			haveHost = true
		}
		if s.Primary {
			if s.AgentID != c.AgentID || s.InstanceID != c.Namespace.InstanceID || s.NodeID != c.Namespace.LocalNodeID {
				return false
			}
		} else if !ingest.ValidCollectorID(s.AgentID) {
			return false
		}
		nodes[identity], agents[s.AgentID] = true, true
	}
	return true
}

func showCollectors(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, list bool, w io.Writer) error {
	r, err := readRoster(ctx, policy, c)
	if err != nil {
		return err
	}
	var details strings.Builder
	registered, fresh, reporting := 0, 0, 0
	for _, s := range r.Sources {
		state := "not registered"
		if s.Registered {
			registered++
			state = "no current report"
			if s.ReportingUntil != nil && r.ServerTime.Before(*s.ReportingUntil) {
				reporting++
				state = "reporting"
			}
			if s.FreshUntil != nil && r.ServerTime.Before(*s.FreshUntil) {
				fresh++
				state = "fresh"
			}
		}
		if list {
			label := "additional"
			if s.Local {
				label = "local-lite"
				if s.Mode == protocol.AgentModeFull {
					label = "local-full"
				}
			} else if s.Primary {
				label = "primary"
			} else if s.Mode == protocol.AgentModeEmbedded {
				label = "embedded"
			} else if s.Mode == protocol.AgentModeFull {
				label = "full"
			}
			fmt.Fprintf(&details, "%s  %s  %s  %s  %s\n", label, s.AgentID, s.NodeID, s.MachineName, state)
		}
	}
	if _, err := fmt.Fprintf(w, "Approved %d, registered %d, reporting %d, fresh %d.\n%s", len(r.Sources), registered, reporting, fresh, details.String()); err != nil {
		return fmt.Errorf("write collector list: %w", err)
	}
	return nil
}

// Keep the reader's actual credential and transport binding unchanged. Only
// the expected response direction and the private route change.
type readSelection struct {
	ns       protocol.NamespaceBinding
	prefix   string
	full     bool
	embedded bool
}

func primarySelection(c liteCredential) readSelection {
	return readSelection{ns: c.Namespace, prefix: "api/v1/"}
}

func readerSource(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, id string) (readSelection, error) {
	if c.Role != "reader" {
		return readSelection{}, errProfile
	}
	if id == "" || id == c.AgentID {
		return primarySelection(c), nil
	}
	if !ingest.ValidCollectorID(id) {
		return readSelection{}, errRoster
	}
	r, err := readRoster(ctx, policy, c)
	if err != nil {
		return readSelection{}, err
	}
	for _, s := range r.Sources {
		if s.AgentID == id {
			ns := c.Namespace
			ns.LocalNodeID, ns.InstanceID = s.NodeID, s.InstanceID
			return readSelection{ns: ns, prefix: collectorRoute + "/" + id + "/", full: ingest.CoreCollector(s.AgentID), embedded: ingest.EmbeddedCollector(s.AgentID)}, nil
		}
	}
	return readSelection{}, errRoster
}
