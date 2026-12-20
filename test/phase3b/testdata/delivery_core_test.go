//go:build (android || windows) && integration && androidapp && observer_delivery && with_gvisor && ts_omit_logtail && !no_tailscale

// Mounted by go test -overlay into the pinned outbound package. This is an
// isolated Adapter test, not a change to production control eligibility.
// D04 / D07 / T39 / T40 / T66 / T73 / T79. No account or device VPN.
package outbound

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/mihomo/common/structure"
	"github.com/metacubex/mihomo/common/yaml"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/tailscale/ipn/ipnstate"
	"github.com/metacubex/tailscale/tailcfg"
	"github.com/molicherry/Tailnet-Observer/integrations/embedded"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Production refuses non-official control. This separate test adapter only
// accepts the disposable local controller, the expected observer, and a
// second, independent synthetic focus peer. All three use their own nodes.
type deliveryAdapter struct {
	*observerBoundCore
	controller, receiver, focus string
	address, probe              netip.Addr
	pings                       atomic.Int32
}

func (a *deliveryAdapter) state(ctx context.Context) (*ipnstate.Status, error) {
	p, err := a.client.GetPrefs(ctx)
	if err != nil || p == nil || p.ControlURL != a.controller {
		return nil, errObserverNode
	}
	st, err := a.client.Status(ctx)
	if err != nil || st == nil || st.Self == nil || st.CurrentTailnet == nil ||
		st.BackendState != "Running" || !st.HaveNodeKey || expiredObserverPeer(st.Self) ||
		string(st.Self.ID) != a.node || a.srv.Sys().MagicSock.Get() != a.ms ||
		len(st.Peer) != 2 || !verifiedObserverPeer(st, a.address, a.receiver) ||
		!verifiedObserverPeer(st, a.probe, a.focus) {
		return nil, errObserverNode
	}
	return st, nil
}

func (a *deliveryAdapter) Verify(ctx context.Context, self string, ip netip.Addr, id string) error {
	if self != a.node || !((id == a.receiver && ip == a.address) || (id == a.focus && ip == a.probe)) {
		return errObserverNode
	}
	if _, err := a.state(ctx); err != nil {
		return err
	}
	v, err := a.client.WhoIs(ctx, netip.AddrPortFrom(ip, 1).String())
	if err != nil || v == nil || v.Node == nil || string(v.Node.StableID) != id {
		return errObserverNode
	}
	return nil
}

func (a *deliveryAdapter) Status(ctx context.Context) ([]byte, error) {
	st, err := a.state(ctx)
	if err != nil {
		return nil, err
	}
	return projectObserverStatus(st)
}

func (a *deliveryAdapter) Capture(ctx context.Context) (embedded.Frame, error) {
	source, cursor, lost, events := a.ms.ObserverChoices()
	peers := a.ms.SnapshotObserverPeerTraffic()
	st, err := a.state(ctx)
	if err != nil {
		return embedded.Frame{}, err
	}
	failed := a.evidence.failed.Load()
	f := embedded.Frame{Revision: embedded.Revision, Self: a.node, Source: source, Cursor: cursor, Dropped: lost, Dials: &embedded.DialCounts{Failed: failed, Total: a.evidence.total.Load()}}
	err = projectEmbedded(st, peers, events, &f)
	return f, err
}

func (a *deliveryAdapter) Ping(ctx context.Context, id string) (protocol.PathType, time.Duration, error) {
	st, err := a.state(ctx)
	if err != nil || id != a.focus {
		return protocol.PathTypeUnknown, 0, errObserverNode
	}
	ip, err := observerPingTarget(st, id)
	if err != nil || ip != a.probe || a.Verify(ctx, a.node, ip, id) != nil {
		return protocol.PathTypeUnknown, 0, errObserverNode
	}
	a.pings.Add(1)
	r, err := a.client.Ping(ctx, ip, tailcfg.PingDisco)
	if err != nil || ctx.Err() != nil || a.Verify(ctx, a.node, ip, id) != nil {
		return protocol.PathTypeUnknown, 0, errObserverNode
	}
	return observedPingResult(r, ip)
}

// A bounded request over the very same outbound produces real byte and
// packet deltas on the focus link. Its payload never enters telemetry.
func (a *deliveryAdapter) echo(ctx context.Context) error {
	c, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	if a.Verify(c, a.node, a.probe, a.focus) != nil {
		return errObserverNode
	}
	conn, err := a.Dial(c, "tcp", netip.AddrPortFrom(a.probe, 23417).String())
	if err != nil {
		return errObserverNode
	}
	deadline, _ := c.Deadline()
	buf := make([]byte, 4096)
	rand.Read(buf)
	reply := make([]byte, len(buf))
	if err = conn.SetDeadline(deadline); err == nil {
		var n int
		n, err = conn.Write(buf)
		if err == nil && n != len(buf) {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		_, err = io.ReadFull(conn, reply)
	}
	if errors.Join(err, conn.Close()) != nil || !bytes.Equal(buf, reply) {
		return errObserverNode
	}
	return a.Verify(c, a.node, a.probe, a.focus)
}

// Decode a single synthetic proxy in memory through the pinned Mihomo
// YAML and proxy decoders. No profile or invitation is written to disk.
func (a *deliveryAdapter) profile(t *testing.T, role, value string) embedded.Config {
	t.Helper()
	server := "http://" + a.address.String() + ":8080"
	observer := map[string]any{
		"enabled": true, "mode": "adaptive", "server": server,
		"server-node-id": a.receiver, "server-tailnet-ip": a.address.String(),
		"focus-peer-ids": a.focus,
	}
	if value == "" || (role != "bootstrap-token" && role != "token-ref" && role != "token") {
		t.Fatal("expected one synthetic credential")
	}
	observer[role] = value
	proxy := map[string]any{
		"type": "tailscale", "name": "DeliveryLab", "hostname": "delivery-phone",
		"ephemeral": true, "control-url": a.controller, "observer": observer,
	}
	raw, err := yaml.Marshal(map[string]any{"proxies": []any{proxy}})
	defer clear(raw)
	var doc map[string][]map[string]any
	if err != nil || yaml.Unmarshal(raw, &doc) != nil || len(doc) != 1 || len(doc["proxies"]) != 1 {
		t.Fatal("invalid synthetic subscription")
	}
	var opts TailscaleOption
	d := structure.NewDecoder(structure.Option{TagName: "proxy", WeaklyTypedInput: true, KeyReplacer: structure.DefaultKeyReplacer})
	if d.Decode(doc["proxies"][0], &opts) != nil || opts.Name != "DeliveryLab" || !opts.Ephemeral || opts.ControlURL != a.controller || opts.AuthKey != "" || opts.Observer == nil {
		t.Fatal("unexpected synthetic proxy")
	}
	cfg, err := observerWriterConfig(opts.Observer)
	if err != nil || cfg.Server != server || cfg.ServerNodeID != a.receiver || cfg.ServerTailnetIP != a.address.String() || cfg.Mode != protocol.ProbeModeAdaptive ||
		len(cfg.FocusPeers) != 1 || cfg.FocusPeers[0] != a.focus || cfg.PublicFallbackEnabled {
		t.Fatal("unexpected writer profile")
	}
	for key, got := range map[string]string{"token": cfg.Token.Value(), "token-ref": cfg.TokenRef, "bootstrap-token": cfg.BootstrapToken.Value()} {
		if key == role && got != value || key != role && got != "" {
			t.Fatal("credential fields changed in the proxy decoder")
		}
	}
	return cfg
}

// These configurations must fail before the writer consults any peer.
// Count attempts as failures even when a transport would also reject them.
type noContact struct {
	*deliveryAdapter
	calls atomic.Int32
}

func (g *noContact) Verify(context.Context, string, netip.Addr, string) error {
	g.calls.Add(1)
	return errObserverNode
}

func (g *noContact) Dial(context.Context, string, string) (net.Conn, error) {
	g.calls.Add(1)
	return nil, errObserverNode
}

func (a *deliveryAdapter) checkPendingBinding(t *testing.T, ctx context.Context, state string, base embedded.Config) {
	t.Helper()
	defer base.Token.Clear()
	// The new server is also a valid lab peer. Do not leave it in the
	// focus list, where it would be rejected before the grant is checked.
	base.Self, base.StateDir, base.FocusPeers = a.node, state, nil
	for _, change := range []func(*embedded.Config){
		func(c *embedded.Config) { c.Self = a.focus },
		func(c *embedded.Config) { c.ServerNodeID = a.focus },
		func(c *embedded.Config) { c.ServerTailnetIP = a.probe.String() },
		func(c *embedded.Config) {
			c.ServerNodeID, c.ServerTailnetIP = a.focus, a.probe.String()
			c.Server = "http://" + a.probe.String() + ":8080"
		},
	} {
		cfg := base
		change(&cfg)
		a.rejectMisdirected(t, ctx, cfg)
	}
}

func (a *deliveryAdapter) rejectMisdirected(t *testing.T, ctx context.Context, cfg embedded.Config) {
	t.Helper()
	defer cfg.Token.Clear()
	guard := &noContact{deliveryAdapter: a}
	check, stop := context.WithTimeout(ctx, 5*time.Second)
	err := embedded.Run(check, cfg, guard)
	expired := check.Err()
	stop()
	if err == nil || expired != nil || guard.calls.Load() != 0 {
		t.Fatal("pending writer followed a changed binding")
	}
}

// A direct credential has no invitation receipt to check. Revocation is
// observed at registration. Keep the writer running past the next sample,
// while the host independently rejects any request after the first 401.
func (a *deliveryAdapter) checkDirectRevocation(t *testing.T, ctx context.Context, cfg embedded.Config) {
	t.Helper()
	defer cfg.Token.Clear()
	attempt, stop := context.WithCancel(ctx)
	defer stop()
	var paused time.Time
	var timer *time.Timer
	cfg.Notify = func(s string) {
		if s != "Embedded delivery paused: authorization rejected" || !paused.IsZero() {
			t.Error("unexpected delivery notification after revocation")
			stop()
			return
		}
		paused = time.Now()
		timer = time.AfterFunc(34*time.Second, stop)
	}
	err := embedded.Run(attempt, cfg, a)
	if timer != nil {
		timer.Stop()
	}
	if !errors.Is(err, context.Canceled) || ctx.Err() != nil || paused.IsZero() || time.Since(paused) < 34*time.Second {
		t.Fatal("direct writer did not remain paused")
	}
}

func TestObserverLabDelivery(t *testing.T) {
	log.SetLevel(log.SILENT)
	home := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	defer C.SetHomeDir(home)
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE"} {
		t.Setenv(name, "")
	}
	ctx, stop := context.WithTimeout(t.Context(), 175*time.Second)
	defer stop()
	in := bufio.NewReaderSize(os.Stdin, 1024)
	line := func() string {
		buf, err := in.ReadSlice('\n')
		if err != nil || len(buf) > 900 {
			t.Fatal("invalid fixture input")
		}
		v := strings.TrimSpace(string(buf))
		clear(buf)
		return v
	}
	receipt := func(stage string) {
		if _, err := fmt.Println("LAB_DELIVERY", stage); err != nil {
			t.Fatal("fixture output")
		}
	}
	var port uint16
	if n, err := fmt.Sscanln(line(), &port); n != 1 || err != nil || port < 1024 {
		t.Fatal("nonlocal control port")
	}
	control := fmt.Sprintf("http://127.0.0.1:%d", port)
	o, err := NewTailscale(TailscaleOption{Name: "DeliveryLab", Hostname: "delivery-phone", ControlURL: control, Ephemeral: true, Observer: &TailscaleObserverOption{Enabled: true, Mode: "passive", Server: "https://observer.invalid"}})
	if err != nil {
		t.Fatal("fixture outbound")
	}
	defer func() {
		if o.Close() != nil {
			t.Error("close outbound")
		}
	}()
	if o.ensureStarted(ctx) != nil {
		t.Fatal("outbound startup")
	}
	self, err := o.server.Up(ctx)
	if err != nil || self == nil || self.Self == nil || self.Self.ID == "" || self.BackendState != "Running" {
		t.Fatal("outbound membership")
	}
	lc, err := o.server.LocalClient()
	if err != nil || lc == nil || o.observer.evidence == nil {
		t.Fatal("outbound client")
	}
	a := &deliveryAdapter{controller: control, observerBoundCore: &observerBoundCore{srv: o.server, client: lc, ms: o.server.Sys().MagicSock.Get(), node: string(self.Self.ID), evidence: o.observer.evidence}}
	if a.ms == nil {
		t.Fatal("missing socket state")
	}
	receipt("joined")
	var addr, probe, role, proof, ref string
	if n, err := fmt.Sscanln(line(), &a.receiver, &addr, &a.focus, &probe, &role, &proof, &ref); n != 7 || err != nil || a.receiver == a.focus || a.focus == a.node {
		t.Fatal("invalid peer assignment")
	}
	direct := role == "token"
	if (!direct && role != "bootstrap-token") || direct != (ref == "-") {
		t.Fatal("unexpected credential assignment")
	}
	a.address, err = netip.ParseAddr(addr)
	if err != nil || !a.address.Is4() || !protocol.IsTailnetIP(a.address) {
		t.Fatal("invalid receiver address")
	}
	a.probe, err = netip.ParseAddr(probe)
	if err != nil || !a.probe.Is4() || !protocol.IsTailnetIP(a.probe) || a.probe == a.address {
		t.Fatal("invalid focus address")
	}
	check, release := context.WithTimeout(ctx, 18*time.Second)
	defer release()
	for {
		if a.Verify(check, a.node, a.address, a.receiver) == nil && a.Verify(check, a.node, a.probe, a.focus) == nil {
			break
		}
		select {
		case <-check.Done():
			t.Fatal("missing pinned peers")
		case <-time.After(80 * time.Millisecond):
		}
	}
	release()
	// Exercise the production rejection first. The fixture never passes
	// the local controller to the deployed writer's official-only adapter.
	if _, err := a.observerBoundCore.live(ctx); !errors.Is(err, errObserverNode) {
		t.Fatal("production control boundary")
	}
	receipt("verified")
	if a.echo(ctx) != nil {
		t.Fatal("initial focus echo")
	}
	state := t.TempDir()
	run := func(cfg embedded.Config, want, failures int) {
		t.Helper()
		defer cfg.Token.Clear()
		defer cfg.BootstrapToken.Clear()
		cfg.Self, cfg.StateDir = a.node, state
		attempt, cancel := context.WithCancel(ctx)
		defer cancel()
		acked, delayed := 0, 0
		cfg.Notify = func(s string) {
			switch s {
			case "Embedded snapshot acknowledged":
				acked++
				if acked == 1 && want == 3 {
					if a.echo(attempt) != nil {
						t.Error("focus echo after acknowledgment")
						cancel()
						return
					}
				}
				if acked == want {
					cancel()
				}
			case "Embedded delivery delayed: pending snapshots retained":
				delayed++
				if want == 0 {
					cancel()
				}
			default:
				if strings.Contains(s, "paused") || strings.Contains(s, "gap") || strings.Contains(s, "disabled") {
					t.Error("unexpected writer stop or gap")
					cancel()
				}
			}
		}
		err := embedded.Run(attempt, cfg, a)
		if !errors.Is(err, context.Canceled) || ctx.Err() != nil || acked != want || delayed != failures {
			t.Fatal("unexpected delivery result")
		}
	}
	run(a.profile(t, role, proof), 3, 2)
	resume := func() embedded.Config {
		if direct {
			return a.profile(t, "token", proof)
		}
		return a.profile(t, "token-ref", ref)
	}
	if !direct {
		proof = ""
	}
	if a.pings.Load() != 1 {
		t.Fatal("expected one focus probe")
	}
	receipt("replayed")
	run(resume(), 1, 0)
	if a.pings.Load() != 1 {
		t.Fatal("focus repeated on reload")
	}
	receipt("resumed")
	if line() != "interrupt" {
		t.Fatal("pending test order")
	}
	// Stop the writer with one unacknowledged snapshot. A fresh writer
	// must deliver the old snapshot before its new startup sample.
	pending := resume()
	pending.FocusPeers = nil
	run(pending, 0, 1)
	a.checkPendingBinding(t, ctx, state, resume())
	receipt("isolated")
	// On direct delivery both destinations are real, independently granted
	// peers of this outbound. Build B's config through the same decoder and
	// run both writers in the very same private directory.
	var secondary func() embedded.Config
	if direct {
		var command, token string
		if n, err := fmt.Sscanln(line(), &command, &token); n != 2 || err != nil || command != "alternate" || token == proof {
			t.Fatal("expected distinct secondary grant")
		}
		other := &deliveryAdapter{
			observerBoundCore: a.observerBoundCore, controller: a.controller,
			receiver: a.focus, address: a.probe, focus: a.receiver, probe: a.address,
		}
		secondary = func() embedded.Config {
			cfg := other.profile(t, "token", token)
			cfg.FocusPeers = nil
			cfg.Mode = protocol.ProbeModePassive
			return cfg
		}
		// Neither valid grant can be transplanted to the other destination.
		mismatch := secondary()
		mismatch.Token.Clear()
		mismatch.Token = protocol.NewSecretString(proof)
		mismatch.Self, mismatch.StateDir = a.node, state
		a.rejectMisdirected(t, ctx, mismatch)
		mismatch = resume()
		mismatch.Token.Clear()
		mismatch.Token = protocol.NewSecretString(token)
		mismatch.Self, mismatch.StateDir = a.node, state
		a.rejectMisdirected(t, ctx, mismatch)
		run(secondary(), 0, 1)
		receipt("alternate-queued")
	}
	if line() != "drain" {
		t.Fatal("pending recovery order")
	}
	run(resume(), 2, 0)
	if a.pings.Load() != 1 {
		t.Fatal("focus repeated on pending recovery")
	}
	receipt("drained")
	if direct {
		if line() != "drain-alternate" {
			t.Fatal("secondary drain order")
		}
		// The original pending sample must arrive first. Lose the ACK for
		// the new session's next sample, then require an identical replay.
		run(secondary(), 2, 1)
		receipt("alternate-drained")
		if line() != "revoke-alternate" {
			t.Fatal("secondary revocation order")
		}
		cfg := secondary()
		cfg.Self, cfg.StateDir = a.node, state
		a.checkDirectRevocation(t, ctx, cfg)
		secondary = nil
		receipt("alternate-revoked")
	}
	if line() != "revoked" {
		t.Fatal("revocation order")
	}
	cfg := resume()
	proof = ""
	cfg.Self, cfg.StateDir = a.node, state
	if direct {
		a.checkDirectRevocation(t, ctx, cfg)
	} else if embedded.Run(ctx, cfg, a) == nil || ctx.Err() != nil {
		t.Fatal("revocation not enforced")
	}
	if a.pings.Load() != 1 {
		t.Fatal("focus repeated after revocation")
	}
	receipt("revoked")
}
