package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

var errLinks = errors.New("cannot verify paired links. Check the server version, continuous sampling and reader permissions")

// Summary requests do not fetch labels. Display them only on explicit request
// and after validating the whole response, including every target and label.
func showLiteLinks(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, list bool, out io.Writer) error {
	return selectedLinks(ctx, policy, c, primarySelection(c), list, out)
}

func selectedLinks(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential, sel readSelection, list bool, out io.Writer) error {
	if c.Role != "reader" {
		return errProfile
	}
	path := sel.prefix + "links"
	if list {
		path = sel.prefix + "topology"
	}
	var view server.CurrentLinks
	if !readPinnedJSON(ctx, policy, c.Token, path, http.StatusOK, &view) {
		return errLinks
	}
	for _, l := range view.Links {
		if l.Core != sel.full {
			return errLinks
		}
	}
	report, err := formatLinks(view, sel.ns, list)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(out, report); err != nil {
		return fmt.Errorf("write link report: %w", err)
	}
	return nil
}

func formatLinks(v server.CurrentLinks, ns protocol.NamespaceBinding, list bool) (string, error) {
	if v.ServerTime.IsZero() || v.Source != ns.LocalNodeID || !ingest.ValidID(v.Source) || v.Links == nil ||
		(v.SampledAt == nil) != (v.FreshUntil == nil) {
		return "", errLinks
	}
	if v.SampledAt != nil && (v.SampledAt.IsZero() || v.FreshUntil.IsZero() ||
		v.FreshUntil.After(v.SampledAt.Add(time.Minute)) || v.FreshUntil.After(v.ServerTime.Add(time.Minute))) {
		return "", errLinks
	}
	fresh := v.FreshUntil != nil && v.ServerTime.Before(*v.FreshUntil)
	if (list && len(v.Nodes) != len(v.Links)+1) || (!list && len(v.Nodes) > 0) {
		return "", errLinks
	}
	names := make(map[string]string, len(v.Nodes))
	for _, node := range v.Nodes {
		if !ingest.ValidID(node.ID) || names[node.ID] != "" || (node.MachineName != "" && !protocol.ValidMachineName(node.MachineName)) {
			return "", errLinks
		}
		names[node.ID] = node.ID
		if node.MachineName != "" {
			names[node.ID] = node.MachineName + " (" + node.ID + ")"
		}
	}
	if list && names[v.Source] == "" {
		return "", errLinks
	}
	var active, known, idle, unknown, monitor, mixed int
	seen := map[string]bool{v.Source: true}
	var details strings.Builder
	for _, l := range v.Links {
		if !ingest.ValidID(l.Target) || seen[l.Target] || l.ObserverServer != (l.Target == ns.ServerNodeID) || !validPurpose(ns, l.Target, l.Purpose) ||
			(list && names[l.Target] == "") || !validSelection(l, v.ServerTime, v.FreshUntil) {
			return "", errLinks
		}
		seen[l.Target] = true
		label := "business"
		if l.Purpose == "mixed" {
			mixed++
			label = "mixed"
		} else if l.ObserverServer {
			monitor++
			label = "monitor"
		} else {
			switch l.Activity {
			case protocol.ActivityActive:
				active++
				if l.Path != protocol.PathTypeUnknown {
					known++
				}
			case protocol.ActivityIdle:
				idle++
			default:
				unknown++
			}
		}
		if list {
			fmt.Fprintf(&details, "%s -> %s  %s  %s  %s", names[v.Source], names[l.Target], label, l.Activity, l.Path)
			if l.RelayName != "" {
				fmt.Fprintf(&details, "  via %s", l.RelayName)
			}
			if l.ObservedAt != nil {
				fmt.Fprintf(&details, "  %s", l.ObservedAt.UTC().Format(time.RFC3339))
			}
			details.WriteByte('\n')
		}
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, "Outbound snapshot at %s. Business %d, monitor %d, mixed %d. Reverse unobserved in this outbound report.\n", v.ServerTime.UTC().Format(time.RFC3339), len(v.Links)-monitor-mixed, monitor, mixed)
	switch {
	case !fresh:
		summary.WriteString("No fresh sample. Current activity and selected paths unavailable.\n")
	case active+idle == 0:
		fmt.Fprintf(&summary, "Sampled %s. Business activity unavailable, activity unknown %d.\n", v.SampledAt.UTC().Format(time.RFC3339), unknown)
	default:
		fmt.Fprintf(&summary, "Sampled %s. Business active %d, selected path known %d, idle %d, activity unknown %d.\n",
			v.SampledAt.UTC().Format(time.RFC3339), active, known, idle, unknown)
	}
	return summary.String() + details.String(), nil
}

func validPurpose(ns protocol.NamespaceBinding, peer, purpose string) bool {
	if ns.ServerNodeID == ns.LocalNodeID {
		return purpose == "mixed"
	}
	if purpose == "" {
		return true
	} // pre-host server
	if peer == ns.ServerNodeID {
		return purpose == "monitoring" || purpose == "mixed"
	}
	return purpose == "business"
}

func validSelection(l server.DirectedLink, now time.Time, until *time.Time) bool {
	if !l.Path.ValidRelayName(l.RelayName) || l.RelayName != "" && !l.Core {
		return false
	}
	fresh := until != nil && now.Before(*until)
	if !fresh && l.Activity != protocol.ActivityUnknown {
		return false
	}
	switch l.Activity {
	case protocol.ActivityActive, protocol.ActivityIdle, protocol.ActivityUnknown:
	default:
		return false
	}
	switch l.Path {
	case protocol.PathTypeUnknown:
		return l.Evidence == protocol.SourceUnknown && l.Confidence == protocol.ConfidenceUnknown && l.ObservedAt == nil && l.PathUntil == nil
	case protocol.PathTypeDirectIPv4, protocol.PathTypeDirectIPv6, protocol.PathTypePeerRelay, protocol.PathTypeDERP:
		confidence := protocol.ConfidenceMedium
		if l.Core {
			confidence = protocol.ConfidenceHigh
		} else if l.Path == protocol.PathTypeDERP {
			return false
		}
		return fresh && l.Activity == protocol.ActivityActive && l.Evidence == protocol.SourceObserved && l.Confidence == confidence &&
			l.ObservedAt != nil && !l.ObservedAt.IsZero() && l.PathUntil != nil && now.Before(*l.PathUntil) &&
			!l.PathUntil.After(*until) && !l.PathUntil.After(l.ObservedAt.Add(time.Minute))
	default:
		return false
	}
}
