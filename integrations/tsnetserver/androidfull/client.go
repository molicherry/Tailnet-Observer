package androidfull

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
)

// View is the entire UI projection. Never marshal a netmap, a credential,
// raw LocalAPI error or a login URL to a status update.
type View struct {
	Version, State, Name             string
	Core, Session                    string
	LoginStage                       string `json:",omitempty"`
	KeyLogin                         bool   `json:",omitempty"`
	Network                          Network
	Plan                             *Plan
	Online, Measured, LoginAvailable bool
	Peers                            []Peer
	Report                           Report
	Receivers                        *ReceiverView `json:",omitempty"`
	Transfer                         TransferView
	Probes                           []Probe
	Paths                            []fullpath.View   `json:",omitempty"`
	Presets                          *fullpath.Presets `json:",omitempty"`
}

type engine interface {
	source
	changed()
	logout(context.Context) error
	login(context.Context) error
	close() error
}

// Client methods belong to one serial Android worker. Packet and upload paths
// do not call this worker. Each Start has an independent lifetime.
type Client struct {
	ctx              context.Context
	cancel           context.CancelFunc
	engine           engine
	device           *Device
	root             string
	session          identity
	handle           string
	login            loginAttempt
	expect           string
	transfer         transfer
	prefs            networkSettings
	sample           measurements
	plan             Plan
	serial, attached uint64
	monitor          *monitor
	discovery        receiverLookup
	lookupWorkers    sync.WaitGroup
	nextLookup       time.Time
	checked          bool
	online           bool
}

func Open(parent context.Context, root string) (*Client, error) {
	return OpenWithDocuments(parent, root, nil)
}
func OpenWithDocuments(parent context.Context, root string, store DocumentStore) (*Client, error) {
	if parent.Err() != nil || privateDir(root) != nil {
		return nil, errUnavailable
	}
	dir := filepath.Join(root, "report")
	if privateDir(dir) != nil {
		return nil, errUnavailable
	}
	d := NewDevice()
	d.shares.store = store
	eng, err := start(root, d)
	if err != nil {
		return nil, errors.Join(err, d.Close())
	}
	ctx, cancel := context.WithCancel(parent)
	return &Client{ctx: ctx, cancel: cancel, engine: eng, device: d, root: dir}, nil
}
func (c *Client) Close() error {
	if c.cancel == nil {
		return nil
	}
	c.cancel()
	c.cancelDiscovery()
	c.lookupWorkers.Wait()
	c.stopPersonal()
	c.cancel = nil
	err := c.device.Close()
	c.monitor.stop()
	return errors.Join(err, c.engine.close())
}
func (c *Client) reset() error {
	c.cancelDiscovery()
	c.stopPersonal()
	c.monitor.stop()
	c.monitor = nil
	c.checked = false
	c.session = identity{}
	c.handle = ""
	c.login = loginAttempt{}
	c.prefs = networkSettings{}
	c.sample = measurements{}
	c.plan = Plan{}
	c.attached = 0
	return c.device.replace(nil, false)
}

func (c *Client) LinkChanged(available bool) {
	c.cancelDiscovery()
	reconnected := available && !c.online
	if c.monitor != nil {
		c.monitor.sampling.permit(false)
	}
	c.online = available
	c.engine.changed()
	if reconnected && c.monitor.view().State == "reconnecting" {
		c.monitor.wakeAfterLink()
	}
}

func (c *Client) Logout() error {
	if err := c.StopReport(); err != nil {
		return err
	}
	if err := c.reset(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.ctx, 12*time.Second)
	defer cancel()
	return c.engine.logout(ctx)
}

func (c *Client) StartReport(address string) error {
	if !c.online || c.attached == 0 || c.attached != c.plan.ID {
		return errUnavailable
	}
	ctx, cancel := context.WithTimeout(c.ctx, 4*time.Second)
	defer cancel()
	s, err := c.engine.status(ctx)
	if err != nil || s.identity != c.session {
		return errUnavailable
	}
	t, err := targetFor(s, address)
	if err != nil {
		return err
	}
	// Explicitly stop before retargeting. A rejected request must not
	// silently resume the previously selected server on the next launch.
	if err = c.StopReport(); err != nil {
		return err
	}
	c.monitor = beginMonitor(c.ctx, c.root, bound{c.engine, t}, true, nil)
	return nil
}
func (c *Client) StopReport() error {
	c.cancelDiscovery()
	c.monitor.stop()
	c.monitor = nil
	c.checked = true
	return disable(c.root)
}

// Attach consumes f even on failure. A VPN created for a superseded plan
// must not attach to a new network or session.
func (c *Client) Attach(id uint64, f *os.File) error {
	if f == nil {
		return errUnavailable
	}
	if c.ctx.Err() != nil || id == 0 || id != c.plan.ID || id == c.attached {
		return errors.Join(errUnavailable, f.Close())
	}
	ctx, cancel := context.WithTimeout(c.ctx, 4*time.Second)
	defer cancel()
	s, err := c.engine.status(ctx)
	p, planErr := c.networkPlan(s)
	if err != nil || planErr != nil || s.identity != c.session || !p.same(c.plan) {
		return errors.Join(errUnavailable, f.Close())
	}
	if err = c.device.replace(f, false); err != nil {
		return err
	}
	c.attached = id
	return nil
}

func (c *Client) Refresh() View {
	v := View{Version: buildversion.Current, Core: "1.106.6", State: "unavailable", Online: c.online, Report: c.monitor.view()}
	if !c.online {
		v.State = "offline"
		// Do not claim activity in a gap or discard earlier minute cells.
		c.sample.last = nil
		c.sample.frame.Peers = nil
		return v
	}
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	s, err := c.engine.status(ctx)
	if err != nil {
		if c.reset() != nil {
			v.State = "failed"
		}
		v.Report = Report{State: "off"}
		return v
	}
	if s.state != "login" && !(s.state == "starting" && !c.login.submitted.IsZero()) && !c.login.started.IsZero() {
		c.handle = ""
		c.login = loginAttempt{}
	}
	if s.state != "ready" {
		v.State = s.state
		if c.session.Self != "" && c.reset() != nil {
			v.State = "failed"
		}
		v.Report = Report{State: "off"}
		if v.State == "login" {
			c.expect = ""
			c.projectLogin(&v, s.login)
			v.KeyLogin = s.keyLogin && c.login.opened.IsZero() && !c.login.offered && c.login.submitted.IsZero()
		}
		return v
	}
	if c.expect != "" && c.expect != s.Self {
		v.State = "profileMismatch"
		return v
	}
	c.expect = ""
	if c.session != s.identity {
		if c.reset() != nil {
			v.State = "failed"
			return v
		}
		c.session = s.identity
		if err := c.restoreNetwork(ctx); err != nil {
			v.State = "settingsError"
			if c.reset() != nil {
				v.State = "failed"
			}
			return v
		}
		c.handle = rand.Text()
	}
	v.Session = c.handle
	v.Transfer = c.transfer.view()
	v.Network = c.networkView(s)
	p, err := c.networkPlan(s)
	if err != nil {
		v.State = "configuring"
		if c.monitor != nil {
			c.monitor.sampling.permit(false)
		}
		return v
	}
	v.Network.AppliedDNS = len(p.DNS)
	v.Network.AppliedSubnets = p.subnets
	if !p.same(c.plan) {
		c.cancelDiscovery()
		if c.monitor != nil {
			c.monitor.sampling.permit(false)
		}
		c.serial++
		p.ID = c.serial
		c.plan = p
		c.attached = 0
		// Keep Android's current VPN until the new descriptor is verified.
	}
	plan := c.plan
	v.Plan = &plan
	v.Name = s.node.Presence.MachineName
	if v.Name == "" {
		v.Name = s.node.Hostname
	}
	v.State = "attach"
	if c.attached == plan.ID {
		v.State = "connected"
		if !c.checked {
			c.checked = true
			if t, err := remembered(c.root, s); err == nil {
				c.monitor = beginMonitor(c.ctx, c.root, bound{c.engine, t}, false, nil)
			} else if !errors.Is(err, os.ErrNotExist) {
				c.monitor = new(monitor)
				c.monitor.current.Store(&Report{State: "mismatch"})
			}
		}
		v.Receivers = c.receiverView(s, time.Now())
		f, err := c.engine.frame(ctx, s.Self)
		if err != nil {
			f = full.Frame{}
			c.sample = measurements{}
		} else {
			v.Measured = true
		}
		v.Peers = c.sample.project(s, f, time.Now())
		for i := range v.Peers {
			v.Peers[i].Key = c.ref("peer", v.Peers[i].id)
		}
		c.pathView(ctx, s, &v)
		c.probeView(s, &v)
	}
	v.Report = c.monitor.view()
	return v
}
