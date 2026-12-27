package androidfull

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/tailscale/wireguard-go/tun"
)

const synthetic = `{"BackendState":"Running","CurrentTailnet":{"StableID":"tn","MagicDNSSuffix":"lab.invalid"},
"Self":{"ID":"second","UserID":37,"OS":"android","DNSName":"mobile.lab.invalid.","TailscaleIPs":["100.64.0.4","fd7a:115c:a1e0::4"]},
"Peer":{
"a":{"ID":"srv","HostName":"alias","DNSName":"receiver.lab.invalid.","TailscaleIPs":["100.64.0.1","fd7a:115c:a1e0::1"],"Active":true,"Online":true,"Relay":"home"},
"b":{"ID":"offline","HostName":"sleep","TailscaleIPs":["100.64.0.7"],"Active":false,"Online":false},
"c":{"ID":"intern","ShareeNode":true,"TailscaleIPs":["100.64.0.8"]},
"d":{"ID":"shared","AltSharerUserID":9,"TailscaleIPs":["100.64.0.9"]},
"e":{"ID":"expired","HostName":"old","Expired":true,"TailscaleIPs":["100.64.0.10"]}}}`

func fakeStatus(t *testing.T) status {
	t.Helper()
	s, err := parseStatus([]byte(synthetic))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func sampleFrame() full.Frame {
	paths := make(map[protocol.PathType]protocol.PathCounters)
	for _, p := range protocol.CorePaths() {
		paths[p] = protocol.PathCounters{}
	}
	return full.Frame{Self: "second", Revision: ingest.AndroidFullRevision, Source: "mc-" + strings.Repeat("a", 32),
		Peers:   map[string]protocol.CorePeer{"srv": {Generation: 2, Selected: protocol.PathTypeDirectIPv4, Paths: paths}},
		Quality: map[string]full.Reading{"srv": {Path: protocol.PathTypeDirectIPv4, Received: 100, Pongs: 1, RTTUS: []uint32{5000}}}}
}

func TestPrivatePlanAndTarget(t *testing.T) {
	s := fakeStatus(t)
	if s.state != "ready" || s.Owner != 37 || s.node.Presence.MachineName != "mobile" || len(s.node.Peers) != 3 {
		t.Fatal("unexpected projection")
	}
	p, err := routing(s.node)
	if err != nil || !slices.Equal(p.Local, []string{"100.64.0.4", "fd7a:115c:a1e0::4"}) || !slices.Equal(p.Routes, []string{"100.64.0.1", "100.64.0.7", "fd7a:115c:a1e0::1"}) {
		t.Fatal(p, err)
	}
	for _, bad := range []string{"0.0.0.0", "127.0.0.1", "100.100.100.100", "::ffff:100.64.0.1", "::", "192.0.2.3", "10.0.0.1", "198.18.1.2", "fd7a:115c:a1e0::53"} {
		if privateAddress(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, bad := range []string{"", "http://not-a-server.invalid", "https://100.64.0.1", "100.64.0.1:80", "100.64.0.1:8080/", "http://user@100.64.0.1:8080", "100.64.0.4", "100.64.0.8", "100.64.0.9", "100.64.0.10", "100.64.0.11", "fd7a:115c:a1e0::1", "100.64.0.1?x"} {
		if _, err := targetFor(s, bad); err == nil {
			t.Fatal("unverified target", bad)
		}
	}
	a, err := targetFor(s, "http://100.64.0.1:8080")
	if err != nil || a.Node != "srv" {
		t.Fatal("missing target", err)
	}
	variants := []target{a, a, a, a, a}
	variants[0].Node = "different"
	variants[1].Origin.Owner++
	variants[2].Origin.Self = "new"
	variants[3].Origin.Network = "other"
	variants[4].Address = "100.64.0.2"
	for _, changed := range variants {
		if changed.key() == a.key() {
			t.Fatal("target collision")
		}
	}
	s.node.Peers = append(s.node.Peers, protocol.PeerLinkSample{PeerNodeID: "ambiguous", PeerTailnetIPs: []string{"100.64.0.1"}})
	if _, err := targetFor(s, a.Address); err == nil {
		t.Fatal("ambiguous target")
	}
	if _, err := routing(s.node); err == nil {
		t.Fatal("ambiguous routes")
	}
}
func TestNoCredentialsOrUnobservedDERP(t *testing.T) {
	s := fakeStatus(t)
	var m measurements
	rows := m.project(s, full.Frame{}, time.Now())
	if rows[0].Name != "receiver" || rows[0].Path != protocol.PathTypeUnknown || rows[0].Relay != "" ||
		rows[0].Quality != nil || rows[0].Interval != nil || !rows[len(rows)-1].Expired {
		t.Fatal("inferred data")
	}
	for _, link := range []string{"http://login.tailscale.com/a/abcdefgh", "https://login.tailscale.com.example.invalid/a/abcdefgh", "https://login.tailscale.com/a/abcdefgh?redirect=1", "https://login.tailscale.com/a/abcdefgh#s", "https://login.tailscale.com/a/../abcdefgh"} {
		raw, err := json.Marshal(map[string]string{"BackendState": "NeedsLogin", "AuthURL": link})
		if err != nil {
			t.Fatal(err)
		}
		st, err := parseStatus(raw)
		if err != nil || st.login != "" {
			t.Fatal("untrusted login")
		}
	}
	for _, raw := range []string{"{}", strings.Replace(synthetic, "android", "linux", 1), strings.Replace(synthetic, "tn", "", 1), strings.Replace(synthetic, `"ID":"second"`, `"ID":"second","Expired":true`, 1)} {
		if _, err := parseStatus([]byte(raw)); err == nil {
			t.Fatal("unverified local identity")
		}
	}
}
func TestLiveCountersAndPassiveQuality(t *testing.T) {
	now := time.Now()
	s := fakeStatus(t)
	f := sampleFrame()
	var m measurements
	if p := m.project(s, f, now)[0]; p.Interval != nil || p.Quality != nil || p.Totals == nil {
		t.Fatal("no baseline")
	}
	f = sampleFrame()
	current := f.Peers["srv"]
	current.Paths[current.Selected] = protocol.PathCounters{RxBytes: 2000, TxBytes: 1000, TxPackets: 20, RxPackets: 48}
	f.Quality["srv"] = full.Reading{Path: current.Selected, Received: 148, Missing: 2, Pongs: 4, RTTUS: []uint32{5000, 11000, 12000, 14000}}
	if !f.ValidOn("second", "android") {
		t.Fatal("test frame")
	}
	p := m.project(s, f, now.Add(16*time.Second))[0]
	if p.Interval == nil || p.Interval.TxBytes != 1000 || p.Interval.RxPackets != 48 || p.Seconds != 16 || p.Quality == nil ||
		p.Quality.LossPercent == nil || *p.Quality.LossPercent != 4 || len(p.Quality.Paths) != 1 {
		t.Fatalf("bad evidence %+v", p)
	}
	q := p.Quality.Paths[0]
	if q.Count != 3 || q.P50 != 12 || q.Jitter == nil || *q.Jitter != 1.5 {
		t.Fatal(q)
	}
	next := sampleFrame()
	old := next.Peers["srv"]
	old.Selected = protocol.PathTypeDERP
	old.RelayName = "lab/2b"
	next.Peers["srv"] = old
	next.Events = []full.Change{{Peer: "srv", Current: protocol.PathTypeDERP, CurrentRelay: "lab/2b", Previous: protocol.PathTypeDirectIPv4, At: now.Add(time.Second)}}
	p = m.project(s, next, now.Add(32*time.Second))[0]
	if p.Relay != "lab/2b" || len(p.Recent) != 1 || p.Recent[0].Relay != "lab/2b" || p.Interval != nil || p.Quality != nil {
		t.Fatal("counter reset or relay")
	}
	old.Generation++
	next = sampleFrame()
	next.Peers["srv"] = old
	if p = m.project(s, next, now.Add(48*time.Second))[0]; p.Interval != nil || p.Quality != nil {
		t.Fatal("generation changed")
	}
	s.Owner++
	if p = m.project(s, next, now.Add(64*time.Second))[0]; p.Interval != nil {
		t.Fatal("owner changed")
	}
	if p = m.project(s, next, now.Add(130*time.Second))[0]; p.Interval != nil {
		t.Fatal("late sample")
	}
}

type fakeCore struct {
	s                                   status
	f                                   full.Frame
	verifyErr                           error
	dialFn                              func(context.Context, netip.AddrPort) (net.Conn, error)
	loginCount, logoutCount, closeCount int
}

func (c *fakeCore) status(context.Context) (status, error)            { return c.s, nil }
func (c *fakeCore) frame(context.Context, string) (full.Frame, error) { return c.f, nil }
func (c *fakeCore) verify(_ context.Context, t target) error {
	current, err := targetFor(c.s, t.Address)
	if err != nil || current != t {
		return errUnavailable
	}
	return c.verifyErr
}
func (c *fakeCore) dial(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
	if c.dialFn == nil {
		return nil, errUnavailable
	}
	return c.dialFn(ctx, dst)
}
func (c *fakeCore) login(context.Context) error  { c.loginCount++; return nil }
func (c *fakeCore) logout(context.Context) error { c.logoutCount++; return nil }
func (c *fakeCore) changed()                     {}
func (c *fakeCore) close() error                 { c.closeCount++; return nil }

func TestConsentLoginAndStaleAttachments(t *testing.T) {
	f := &fakeCore{s: status{state: "login", login: "https://login.tailscale.com/a/example0"}, f: sampleFrame()}
	ctx, cancel := context.WithCancel(t.Context())
	c := &Client{ctx: ctx, cancel: cancel, engine: f, root: t.TempDir(), device: NewDevice()}
	defer cancel()
	if c.Refresh().State != "offline" {
		t.Fatal("online without network")
	}
	c.LinkChanged(true)
	v := c.Refresh()
	raw, err := json.Marshal(v)
	if err != nil || bytes.Contains(raw, []byte("https")) || !v.LoginAvailable || v.Plan != nil || v.State != "login" || f.loginCount != 0 {
		t.Fatal("leaked login")
	}
	if c.LoginPage(v.Session) != f.s.login || c.StartReport("100.64.0.1") == nil {
		t.Fatal("login flow")
	}
	f.s = fakeStatus(t)
	v = c.Refresh()
	if v.State != "attach" || v.Plan == nil || c.StartReport("100.64.0.1") == nil {
		t.Fatal("connection before VPN")
	}
	file := func() *os.File {
		tmp, err := os.CreateTemp(c.root, "tun")
		if err != nil {
			t.Fatal(err)
		}
		return tmp
	}
	old := file()
	f.s.Owner++
	if c.Attach(v.Plan.ID, old) == nil {
		t.Fatal("stale VPN plan")
	}
	// Stat can return a platform-specific invalid handle error on Windows.
	// A second Close must report os.ErrClosed on every platform.
	if err := old.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("leaked TUN descriptor", err)
	}
	v = c.Refresh()
	if c.Attach(v.Plan.ID, file()) != nil {
		t.Fatal("attach")
	}
	v = c.Refresh()
	if v.State != "connected" || len(v.Peers) != 3 || v.Report.State != "off" || !v.Measured || c.LoginPage(v.Session) != "" {
		t.Fatal("invalid connected state")
	}
	if c.Attach(v.Plan.ID, file()) == nil {
		t.Fatal("duplicate plan")
	}
	c.LinkChanged(false)
	if c.Refresh().State != "offline" {
		t.Fatal("false active")
	}
	c.LinkChanged(true)
	f.s.node.Peers = f.s.node.Peers[:1]
	if c.Refresh().State != "attach" {
		t.Fatal("did not replace routes")
	}
	if err := c.Logout(); err != nil || f.logoutCount != 1 {
		t.Fatal(err)
	}
	if c.Close() != nil || c.Close() != nil || f.closeCount != 1 {
		t.Fatal("double close")
	}
}
func TestDeviceIOAndStop(t *testing.T) {
	d := NewDevice()
	if <-d.Events() != tun.EventUp || d.BatchSize() != 1 {
		t.Fatal("device not up")
	}
	p := make([]tun.ReadPacket, 1)
	buf := make([]byte, MTU+2*tun.ReadPacketSpacing)
	if _, err := d.Read(buf[:MTU], p); !errors.Is(err, io.ErrShortBuffer) {
		t.Fatal("slab must have padding")
	}
	recv := make(chan error, 1)
	start := func() { go func() { _, err := d.Read(buf, p); recv <- err }() }
	start()
	f, err := os.CreateTemp(t.TempDir(), "read")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("test"), 0); err != nil {
		t.Fatal(err)
	}
	if d.replace(f, false) != nil {
		t.Fatal("attach")
	}
	select {
	case err := <-recv:
		if err != nil || p[0].Size != 4 || p[0].Offset != 64 || string(buf[64:68]) != "test" {
			t.Fatal("bad packet", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reader blocked")
	}
	path := filepath.Join(t.TempDir(), "reply")
	g, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.replace(g, false) != nil {
		t.Fatal("replace")
	}
	if n, err := d.Write([][]byte{[]byte("xxreply")}, 2); err != nil || n != 1 {
		t.Fatal("write", err)
	}
	if d.replace(nil, false) != nil {
		t.Fatal("retire")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "reply" {
		t.Fatal("wrong write offset")
	}
	start()
	if d.Close() != nil || d.Close() != nil {
		t.Fatal("stop")
	}
	select {
	case err := <-recv:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reader not stopped")
	}
	if _, ok := <-d.Events(); ok {
		t.Fatal("events still open")
	}
}
