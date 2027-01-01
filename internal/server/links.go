package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// CurrentLinks is a single-source adjacency list. Only /topology includes
// labels. An absent source means that the authorized collector has not registered.
type CurrentLinks struct {
	ServerTime time.Time      `json:"server_time"`
	Source     string         `json:"source"`
	SampledAt  *time.Time     `json:"sampled_at"`
	FreshUntil *time.Time     `json:"fresh_until"`
	Links      []DirectedLink `json:"links"`
	Nodes      []LinkNode     `json:"nodes,omitempty"`
}

// DirectedLink is always outbound from CurrentLinks.Source. A visible target
// does not imply a current path or an observation in the opposite direction.
type DirectedLink struct {
	Mode           protocol.AgentMode        `json:"mode,omitempty"`
	Core           bool                      `json:"core,omitempty"`
	Selection      *SelectionView            `json:"selection,omitempty"`
	Target         string                    `json:"target"`
	ObserverServer bool                      `json:"observer_server"`
	Purpose        string                    `json:"traffic_purpose,omitempty"`
	Activity       protocol.ActivityState    `json:"activity"`
	Path           protocol.PathType         `json:"path"`
	RelayName      string                    `json:"relay_name,omitempty"`
	Evidence       protocol.EvidenceSource   `json:"evidence"`
	Confidence     protocol.CausalConfidence `json:"confidence"`
	ObservedAt     *time.Time                `json:"observed_at"`
	PathUntil      *time.Time                `json:"path_until"`
}

// LinkNode is the allowlist of labels for one node in the topology.
type LinkNode struct {
	ID          string `json:"id"`
	MachineName string `json:"machine_name,omitempty"`
}

func projectLinks(v dashboardView, topology bool) CurrentLinks {
	out := CurrentLinks{ServerTime: v.ServerTime, Links: make([]DirectedLink, 0, len(v.Links))}
	c := v.Collector
	if c == nil {
		return out
	}
	out.Source, out.SampledAt, out.FreshUntil = c.NodeID, c.SampledAt, c.FreshUntil
	if topology {
		name := c.MachineName
		if name == "" {
			name = c.Hostname
		}
		out.Nodes = make([]LinkNode, 0, len(v.Links)+1)
		out.Nodes = append(out.Nodes, LinkNode{ID: c.NodeID, MachineName: name})
	}
	for _, link := range v.Links {
		out.Links = append(out.Links, directed(link))
		if topology {
			out.Nodes = append(out.Nodes, LinkNode{ID: link.Target, MachineName: link.MachineName})
		}
	}
	return out
}

func directed(link dashboardLink) DirectedLink {
	var mode protocol.AgentMode
	if link.mode == protocol.AgentModeEmbedded {
		mode = link.mode
	}
	return DirectedLink{Mode: mode, Target: link.Target, ObserverServer: link.ObserverServer, Purpose: link.Purpose, Core: link.Core, Selection: link.Selection,
		Activity: link.Activity, Path: link.Path, RelayName: link.RelayName, Evidence: link.Source, Confidence: link.Confidence,
		ObservedAt: link.ObservedAt, PathUntil: link.PathUntil}
}

func (a *privateAPI) currentLinks(w http.ResponseWriter, r *http.Request) {
	if !a.reader(w, r) {
		return
	}
	if r.Method != http.MethodGet || r.URL.RawPath != "" || r.URL.ForceQuery {
		http.NotFound(w, r)
		return
	}
	agent := r.PathValue("agent")
	if agent == "" && a.cfg.Collectors != nil {
		// A legacy unscoped reader must never be redirected to someone else.
		agent = a.cfg.AgentID
	}
	v, err := sourceSnapshotWithRelays(r.Context(), a.db, a.cfg, agent, time.Now, false, singleHeader(r, protocol.RelaysHeader, "1"))
	if err != nil {
		writeError(w, err)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/diagnostics") {
		respond(w, v.Diagnostics)
		return
	}
	respond(w, projectLinks(v, strings.HasSuffix(r.URL.Path, "/topology")))
}
