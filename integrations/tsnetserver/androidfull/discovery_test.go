package androidfull

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/receivers"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func discoveryStatus(t *testing.T) status {
	t.Helper()
	raw := strings.Replace(synthetic, `"ID":"srv",`, `"ID":"srv","InNetworkMap":true,`, 1)
	s, err := parseStatus([]byte(strings.Replace(raw, "receiver.lab.invalid", "observer-server.lab.invalid", 1)))
	if err != nil {
		t.Fatal(err)
	}
	candidates := s.candidates()
	if len(candidates) != 1 || candidates[0].Name != "observer-server" {
		t.Fatal("default receiver unavailable")
	}
	return s
}
func pickerClient(t *testing.T, f *fakeCore) *Client {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	c := &Client{ctx: ctx, cancel: cancel, root: t.TempDir(), session: f.s.identity, handle: "example", engine: f, device: NewDevice(), online: true, checked: true, plan: Plan{ID: 7}, attached: 7}
	t.Cleanup(func() {
		if e := c.Close(); e != nil {
			t.Error(e)
		}
	})
	return c
}
func TestReceiverHintsAndAmbiguity(t *testing.T) {
	s := discoveryStatus(t)
	for _, change := range []func(*peerOptions){
		func(p *peerOptions) { p.ShareeNode = true }, func(p *peerOptions) { p.AltSharerUserID = 1 }, func(p *peerOptions) { p.Expired = true },
		func(p *peerOptions) { p.KeyExpiry = time.Unix(1, 0) }, func(p *peerOptions) { p.Online = false }, func(p *peerOptions) { p.InNetworkMap = false },
		func(p *peerOptions) { p.DNSName = "observer-server-lookalike.lab.invalid." }, func(p *peerOptions) { p.TailscaleIPs = []netip.Addr{netip.MustParseAddr("192.0.2.1")} },
	} {
		p := s.options["srv"]
		change(&p)
		s.receivers = receiverPeers(s, map[string]peerOptions{"first": p}, time.Now())
		if len(s.candidates()) != 0 {
			t.Fatal("ambiguous or ineligible candidate")
		}
	}
	p := s.options["srv"]
	p.DNSName = "authorized.lab.invalid."
	p.Tags = []string{"tag:observer-server"}
	s.receivers = receiverPeers(s, map[string]peerOptions{"one": p}, time.Now())
	if len(s.candidates()) != 1 {
		t.Fatal("missing tagged receiver")
	}
	other := p
	other.ID, other.Online, other.ShareeNode = "unknown", false, true
	s.receivers = receiverPeers(s, map[string]peerOptions{"one": p, "two": other}, time.Now())
	if len(s.candidates()) != 0 {
		t.Fatal("ignored duplicate claim")
	}
}
func TestReceiverLookupLimitsAndCancellation(t *testing.T) {
	var calls atomic.Int32
	items := make([]selection, receivers.Limit)
	for i := range items {
		items[i].target.Node = string(rune('a' + i))
	}
	check := func(ctx context.Context, key target) error {
		calls.Add(1)
		until, ok := ctx.Deadline()
		if !ok || time.Until(until) > 2500*time.Millisecond {
			t.Error("unbounded lookup")
		}
		if key.Node == "b" {
			return errUnavailable
		}
		return nil
	}
	out := lookupCandidates(t.Context(), items, check)
	if calls.Load() != 4 || len(out) != 3 || out[0] != items[0] || out[1] != items[2] || out[2] != items[3] {
		t.Fatal("unstable receiver order")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if len(lookupCandidates(ctx, items, check)) != 0 || len(lookupCandidates(t.Context(), append(items, selection{}), check)) != 0 || calls.Load() != 4 {
		t.Fatal("work escaped bound")
	}
}
func TestDiscoveryCloseDrainsDetachedDial(t *testing.T) {
	started, finished := make(chan struct{}), make(chan struct{})
	f := &fakeCore{s: discoveryStatus(t)}
	f.dialFn = func(ctx context.Context, _ netip.AddrPort) (net.Conn, error) {
		close(started)
		defer close(finished)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			t.Error("lookup left a pending dial")
			return nil, errUnavailable
		}
	}
	c := pickerClient(t, f)
	if err := c.findReceivers(f.s, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no proof dial")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	default:
		t.Fatal("engine released before pending dial drained")
	}
	if f.closeCount != 1 || c.discovery.requested {
		t.Fatal("picker not stopped")
	}
}

func TestStaleReceiverChoiceNeverRegisters(t *testing.T) {
	now := time.Now()
	for _, scenario := range []string{"time", "name", "pin", "owner", "account", "storage", "link", "plan", "unknown", "stopped"} {
		t.Run(scenario, func(t *testing.T) {
			f := &fakeCore{s: discoveryStatus(t)}
			c := pickerClient(t, f)
			s := f.s
			o := s.candidates()[0]
			target, err := targetFor(s, o.IP.String())
			if err != nil {
				t.Fatal(err)
			}
			key := "once"
			c.discovery = receiverLookup{options: []selection{{ReceiverChoice{key, o.Name, target.Address}, target, o.Pin}}, expires: now.Add(time.Minute), requested: true}
			if v := c.receiverView(s, now); v == nil || len(v.Choices) != 1 {
				t.Fatal("valid selection")
			}
			when := now
			switch scenario {
			case "time":
				when = when.Add(time.Minute)
			case "pin":
				c.discovery.options[0].pin[1]++
			case "owner":
				s.Owner++
			case "account":
				c.handle = ""
				c.session = identity{}
			case "storage":
				if err := os.WriteFile(filepath.Join(c.root, "enabled.json"), []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			case "link":
				c.LinkChanged(false)
			case "plan":
				c.plan.ID++
			case "unknown":
				key = "other"
			case "name":
				for i := range s.receivers {
					s.receivers[i].DNSName = "observer-server-3.lab.invalid."
				}
			case "stopped":
				if err := c.StopReport(); err != nil {
					t.Fatal(err)
				}
			}
			if c.useReceiver(s, key, when) == nil || c.monitor != nil {
				t.Fatal("stale destination applied")
			}
		})
	}
}
func TestRegistrationBackoffAndPermanentFailures(t *testing.T) {
	var delays []time.Duration
	var mayWake []bool
	var events []string
	r := newReport("example")
	wait := func(ctx context.Context, d time.Duration, link bool) error {
		delays = append(delays, d)
		mayWake = append(mayWake, link)
		return ctx.Err()
	}
	emit := func(s string) {
		if (s == "reconnecting") != (r.RetryAt > 0) {
			t.Fatal("missing retry hint")
		}
		events = append(events, s)
	}
	tries := 0
	err := retryEnrollment(t.Context(), &r, emit, wait, func(context.Context) (string, error) {
		tries++
		switch tries {
		case 1, 2, 3, 4, 5, 6, 7:
			return "", &enroll.Temporary{}
		case 8:
			return "", &enroll.Temporary{After: 4 * time.Minute}
		case 9:
			return "pending", nil
		case 10:
			return "", &enroll.Temporary{}
		default:
			return "active", nil
		}
	})
	seconds := []time.Duration{5, 10, 20, 40, 80, 120, 120, 240, 15, 5}
	for i := range seconds {
		seconds[i] *= time.Second
	}
	if err != nil || tries != 11 || !slices.Equal(delays, seconds) || mayWake[7] || mayWake[8] || !mayWake[9] || events[8] != "pending" || r.RetryAt != 0 {
		t.Fatal("wrong retry policy", delays, events)
	}
	for _, failure := range []error{enroll.ErrJoin, enroll.ErrDenied, enroll.ErrIdentity, sdk.ErrPeerVerificationFailed, os.ErrPermission} {
		if !errors.Is(retryEnrollment(t.Context(), &r, emit, wait, func(context.Context) (string, error) { return "", failure }), failure) || len(delays) != 10 {
			t.Fatal("retried permanent failure")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(retryEnrollment(ctx, &r, emit, wait, func(context.Context) (string, error) { t.Fatal("cancelled attempt"); return "", nil }), context.Canceled) {
		t.Fatal("cancel ignored")
	}
}
func TestPreviousActiveOnlyExtendsNetworkWait(t *testing.T) {
	pending, end := context.WithCancel(t.Context())
	end()
	long, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := newReport("example")
	calls := 0
	emit := func(s string) {
		if s != "reconnecting" {
			t.Fatal("waited for approval on previously active grant")
		}
	}
	wait := func(ctx context.Context, _ time.Duration, _ bool) error { return ctx.Err() }
	check := func(context.Context) (string, error) {
		calls++
		if calls < 9 {
			return "", &enroll.Temporary{}
		}
		return "active", nil
	}
	if !errors.Is(reconnectEnrollment(long, pending, false, &r, emit, wait, check), context.Canceled) || calls != 0 {
		t.Fatal("pending application extended")
	}
	if err := reconnectEnrollment(long, pending, true, &r, emit, wait, check); err != nil || calls != 9 {
		t.Fatal("unable to recover prior approval")
	}
	for _, item := range []struct {
		state     string
		err, want error
	}{
		{"pending", nil, enroll.ErrJoin}, {"", enroll.ErrDenied, enroll.ErrDenied}, {"", enroll.ErrIdentity, enroll.ErrIdentity},
	} {
		if err := reconnectEnrollment(long, pending, true, &r, emit, wait, func(context.Context) (string, error) { return item.state, item.err }); !errors.Is(err, item.want) {
			t.Fatal("previous success overrode current response")
		}
	}
	cancel()
	if !errors.Is(reconnectEnrollment(long, pending, true, &r, emit, wait, check), context.Canceled) || calls != 9 {
		t.Fatal("resumed after disconnect")
	}
}

func TestMonitorWakeRespectsServerLimits(t *testing.T) {
	m := monitor{resume: make(chan struct{}, 1)}
	m.wakeAfterLink()
	m.wakeAfterLink()
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if e := m.wait(ctx, time.Minute, true); e != nil {
		t.Fatal("missed link recovery")
	}
	m.wakeAfterLink()
	stop()
	if !errors.Is(m.wait(ctx, time.Minute, false), context.Canceled) || len(m.resume) != 1 {
		t.Fatal("link reset server delay")
	}
}
func TestDiscoveryNoPriorDestinationOrImplicitScan(t *testing.T) {
	f := &fakeCore{s: discoveryStatus(t)}
	c := pickerClient(t, f)
	if v := c.receiverView(f.s, time.Now()); v == nil || v.State != "ready" || c.discovery.requested {
		t.Fatal("implicit request")
	}
	for _, kind := range []string{"network", "paths-v1"} {
		if err := os.WriteFile(filepath.Join(c.root, kind+"-"+strings.Repeat("a", 64)+".json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !c.canSearch(f.s) {
		t.Fatal("local preferences mistaken for an enrollment")
	}
	if err := os.Mkdir(filepath.Join(c.root, "network-"+strings.Repeat("b", 64)+".json"), 0700); err != nil {
		t.Fatal(err)
	}
	if c.canSearch(f.s) {
		t.Fatal("directory accepted in place of a regular preference file")
	}
	if err := os.Remove(filepath.Join(c.root, "network-"+strings.Repeat("b", 64)+".json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.root, "old"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, a := range []action{{Session: c.handle, Kind: "findReceivers"}, {Session: "stale", Kind: "findReceivers"}, {Session: c.handle, Kind: "useReceiver", Key: "other"}} {
		raw, e := json.Marshal(a)
		if e != nil || c.Control(string(raw)) == nil || c.monitor != nil || c.discovery.requested {
			t.Fatal("ignored existing setup")
		}
	}
}
