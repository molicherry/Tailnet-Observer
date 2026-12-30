package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/statuspath"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

type Desktop struct {
	updates         *updateController
	measurementKind string             // mu
	surveyLast      *surveyResult      // serialized foreground tasks
	packetCancel    context.CancelFunc // mu, bound to one foreground request
	packetRevision  string             // mu
	packetLast      *packetResult      // accessed only by a serialized foreground task
	setup           bool               // Show the optional enrollment step after VPN sign-in.
	monitor         *desktopMonitor
	startup         *monitorStartup
	sharing         atomic.Pointer[driveSession]
	mu              sync.Mutex
	ctx             context.Context
	cancel          context.CancelFunc
	busy            bool
	serial          uint64       // invalidates in-flight tray reads before foreground work
	closing         bool         // protected by mu, disallow new children once quit starts
	panel           *devicePanel // d.mu guards attachment. Its message loop owns all native controls.
	actions         *localActions
	pathSalt        string        // renderer handles scoped to this desktop lifetime
	pathPresets     presetStore   // local-only, serialized with foreground reads
	last            *observation  // accessed exclusively while busy
	previous        *linkBaseline // local counters only, never sent across the bridge
	trail           linkHistory   // foreground while busy, otherwise under mu
	attached        atomic.Bool
	tray            atomic.Pointer[trayView] // no identifiers, signals or IPC on the native menu thread
}

type Overview struct {
	Updates     *UpdatePanel                `json:"updates,omitempty"`
	Background  *BackgroundPanel            `json:"background,omitempty"`
	Survey      *SurveyPanel                `json:"survey,omitempty"`
	Environment *full.CachedNetwork         `json:"environment,omitempty"`
	Packet      *PacketPanel                `json:"packet,omitempty"`
	Transport   *PathPanel                  `json:"transport,omitempty"`
	LocalName   string                      `json:"localName,omitempty"`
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
	Online  *int   `json:"online"`
	Offline *int   `json:"offline"`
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
		active, expiredCount, online, offline := 0, 0, 0, 0
		var paths Paths
		for _, p := range st.Peer {
			if p == nil || p.ID == "" || p.ID == st.Self.ID || seen[string(p.ID)] {
				return v
			}
			seen[string(p.ID)] = true
			if expired(p, now) {
				expiredCount++
				continue
			}
			// Match the native device list. Presence and recent traffic are
			// independent, including while a peer is going offline.
			if p.Online {
				online++
			} else {
				offline++
			}
			if p.Active {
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
		v.Online, v.Offline = &online, &offline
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
	if d.updates != nil && d.updates.client != nil {
		go d.updates.periodic(d.ctx)
	}
	if d.startup != nil && !d.setup && d.monitor != nil && d.actions != nil {
		d.startup.pending.Store(true)
		done := make(chan struct{})
		d.startup.done = done
		go func(ctx context.Context) {
			defer close(done)
			d.resumeOnStart(ctx)
		}(d.ctx)
	}
}
func (d *Desktop) stop(context.Context) {
	d.hideDirectory()
	d.mu.Lock()
	cancel := d.cancel
	var startupDone <-chan struct{}
	if d.startup != nil {
		startupDone = d.startup.done
	}
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	d.stopSharing()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	if done := d.updates.stopping(); done != nil {
		select {
		case <-done:
		case <-deadline.C:
			return
		}
	}
	if startupDone != nil {
		select {
		case <-startupDone:
		case <-deadline.C:
			return
		}
	}
	if d.monitor != nil {
		select {
		case <-d.monitor.exited():
		case <-deadline.C:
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
	defer d.refreshDirectory()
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
	} else if d.last != nil {
		out.LocalName = d.last.state.localName
	}
	if out.Controls != nil && d.last != nil && d.last.state.links != nil {
		out.Network = d.last.state.links.network
		if env := d.last.state.links.environment; env.ValidAt(time.Now()) {
			out.Environment = env
		}
		out.Connections, d.previous = d.trail.collect(d.last.state, d.previous, true)
		if out.Connections != nil {
			out.Network.Paths = &out.Connections.paths
			s := &d.last.state
			out.Transport = d.pathPanel(d.last, d.previous.slots)
			s.devices = directoryConnections(s.devices, s.links.links, d.previous.peers)
		}
	} else {
		d.previous = nil
		d.trail = linkHistory{}
	}
	if ctx.Err() != nil {
		return d.withoutService("local check timed out")
	}
	out.Monitor = d.monitorSnapshot(out.Connections)
	bg := wc.Inspect()
	out.Background = d.backgroundPanel(bg)
	if !desktopAllowed(bg) && out.Monitor != nil && out.Monitor.Action == "monitor-start" {
		out.Monitor = nil
	}
	out.Packet = d.packetPanel(d.last, out.Monitor)
	out.Survey = d.surveyPanel(d.last, out.Packet)
	d.showStartup(ctx, out.Monitor)
	out.Setup = d.setup
	out.Tray = d.attached.Load()
	out.At = time.Now().UTC()
	out.Updates = d.updates.view(out.At)
	d.tray.Store(&trayView{out.At, out.Network.State, out.Controls})
	return out, nil
}
