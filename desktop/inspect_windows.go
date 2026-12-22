package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/statuspath"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

type Desktop struct {
	setup    bool // Show the optional enrollment step after VPN sign-in.
	monitor  *desktopMonitor
	sharing  atomic.Pointer[driveSession]
	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	busy     bool
	actions  *localActions
	last     *observation  // accessed exclusively while busy
	previous *linkBaseline // local counters only, never sent across the bridge
	attached atomic.Bool
	tray     atomic.Pointer[trayView] // no identifiers, signals or IPC on the native menu thread
}

type Overview struct {
	Tray        bool                        `json:"tray"`
	Setup       bool                        `json:"setup,omitempty"`
	Versions    LocalVersions               `json:"versions"`
	Monitor     *MonitorView                `json:"monitor,omitempty"`
	At          time.Time                   `json:"at"`
	Platform    windowsfull.Report          `json:"platform"`
	Service     windowsfull.ServiceSnapshot `json:"service"`
	Network     Network                     `json:"network"`
	Connections *ConnectionView             `json:"connections,omitempty"`
	Controls    *ControlView                `json:"controls,omitempty"`
}

// Paths is a partition of the active peers. Unknown means a current
// transport was not evidenced, even if the node has a preferred DERP.
type Paths struct {
	Direct4   int `json:"direct4"`
	Direct6   int `json:"direct6"`
	PeerRelay int `json:"peerRelay"`
	DERP      int `json:"derp,omitempty"`
	Unknown   int `json:"unknown"`
}

type Network struct {
	Paths   *Paths `json:"paths,omitempty"`
	State   string `json:"state"`
	Peers   *int   `json:"peers"`
	Active  *int   `json:"active"`
	Expired *int   `json:"expired"`
}

// This public summary never contains device names or identifiers. Only the
// separately verified local view may show a short label for a recent link.
func summarize(st *ipnstate.Status, now time.Time) Network {
	v := Network{State: "unknown"}
	if st == nil {
		return v
	}
	switch st.BackendState {
	case "NeedsLogin", "NeedsMachineAuth", "Starting", "Stopped", "NoState":
		v.State = st.BackendState
	case "Running":
		if st.Self == nil || st.Self.ID == "" || !st.HaveNodeKey {
			return v
		}
		v.State = "Running"
		if expired(st.Self, now) {
			v.State = "expired"
			return v
		}
		if st.Peer == nil {
			return v
		}
		seen := map[string]bool{}
		active, expiredCount := 0, 0
		var paths Paths
		for _, p := range st.Peer {
			if p == nil || p.ID == "" || p.ID == st.Self.ID || seen[string(p.ID)] {
				return v
			}
			seen[string(p.ID)] = true
			if expired(p, now) {
				expiredCount++
			} else if p.Active {
				active++
				switch statuspath.Selected(p.CurAddr, p.PeerRelay) {
				case protocol.PathTypeDirectIPv4:
					paths.Direct4++
				case protocol.PathTypeDirectIPv6:
					paths.Direct6++
				case protocol.PathTypePeerRelay:
					paths.PeerRelay++
				default:
					paths.Unknown++
				}
			}
		}
		n := len(seen)
		v.Paths = &paths
		v.Peers, v.Active, v.Expired = &n, &active, &expiredCount
	}
	return v
}

func expired(p *ipnstate.PeerStatus, now time.Time) bool {
	return p.Expired || p.KeyExpiry != nil && !p.KeyExpiry.IsZero() && !p.KeyExpiry.After(now)
}

func (d *Desktop) start(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ctx, d.cancel = context.WithCancel(ctx)
}
func (d *Desktop) stop(context.Context) {
	d.mu.Lock()
	cancel := d.cancel
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	d.stopSharing()
	if d.monitor != nil {
		select {
		case <-d.monitor.exited():
		case <-time.After(10 * time.Second):
			// The parent process closing will also close the inherited pipe.
		}
	}
}

// Inspect only reads local state and invalidates the previous view.
func (d *Desktop) Inspect() (Overview, error) {
	ctx, finish, err := d.begin(7 * time.Second)
	if err != nil {
		return Overview{}, err
	}
	defer finish()
	d.last = nil
	platform, err := windowsfull.Inspect(ctx)
	if err != nil {
		return d.withoutService("local platform unavailable")
	}
	service, err := windowsfull.LocalService(ctx)
	if err != nil {
		return d.withoutService("local service unavailable")
	}
	out := Overview{Platform: platform, Service: service, Network: Network{State: "unknown"}, Versions: localVersions("")}
	if service.State == "running" {
		lc := &local.Client{UseSocketOnly: true}
		if st, err := lc.Status(ctx); err == nil {
			out.Network = summarize(st, time.Now())
			if st != nil {
				out.Versions = localVersions(st.Version)
			}
		}
	}
	if eligible(platform, service) {
		out.Controls = d.preview(ctx, out.Network)
	}
	if out.Controls == nil {
		d.stopSharing()
	}
	if out.Controls != nil && d.last != nil && d.last.state.links != nil {
		out.Network = d.last.state.links.network
		out.Connections, d.previous = linkView(d.last.state, d.previous)
		if out.Connections != nil {
			out.Network.Paths = &out.Connections.paths
		}
	} else {
		d.previous = nil
	}
	if ctx.Err() != nil {
		return d.withoutService("local check timed out")
	}
	out.Monitor = d.monitorView()
	if out.Connections != nil {
		out.Connections.Measuring = d.measuring()
	}
	out.Setup = d.setup
	out.Tray = d.attached.Load()
	out.At = time.Now().UTC()
	d.tray.Store(&trayView{out.At, out.Network.State, out.Controls})
	return out, nil
}
