//go:build e2e && windows && ts_omit_logtail && with_gvisor && !no_tailscale

// Overlay into the staged adapter/outbound package for attended testing only.
// The external caller is a different process. Each round has exactly one
// outbound, one private test identity and two explicit loopback forwarding rules.
package outbound

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/tailscale/client/local"
	"github.com/metacubex/tailscale/ipn"
	"github.com/metacubex/tailscale/tsnet"
	"golang.org/x/sys/windows"
)

var fieldCaller = flag.String("field-caller", "", "pinned test caller ID digest")
var fieldIDPattern = regexp.MustCompile("^[a-f0-9]{64}$")
var approvalPage = regexp.MustCompile("^https://login[.]tailscale[.]com/a/[a-zA-Z0-9_-]+$")

func fieldNodeID(id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("observer/field-reload/v1\n"+id)))
}

// The guard applies before the adapter sees a connection. It does not make
// a preflight connection to the caller and never dials a forwarding target.
type fieldProvider struct {
	ctx    context.Context
	server *tsnet.Server
	denied atomic.Int32
}
type fieldListener struct {
	net.Listener
	guard *fieldProvider
}

func (p *fieldProvider) Listen(network, addr string) (net.Listener, error) {
	if addr != ":18081" && addr != ":18082" {
		return nil, errors.New("unexpected test port")
	}
	l, err := p.server.Listen(network, addr)
	if err != nil {
		return nil, err
	}
	return &fieldListener{Listener: l, guard: p}, nil
}
func (l *fieldListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.allowed(c.RemoteAddr().String()) {
			return c, nil
		}
		l.guard.denied.Add(1)
		if err := c.Close(); err != nil {
			return nil, err
		}
	}
}
func (l *fieldListener) allowed(addr string) bool {
	ip, err := netip.ParseAddrPort(addr)
	if err != nil || !ip.Addr().Is4() {
		return false
	}
	client, err := l.guard.server.LocalClient()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(l.guard.ctx, 3*time.Second)
	defer cancel()
	who, err := client.WhoIs(ctx, addr)
	if err != nil || who == nil || who.Node == nil || who.UserProfile == nil {
		return false
	}
	n := who.Node
	if n.StableID == "" || fieldNodeID(string(n.StableID)) != *fieldCaller || n.Sharer != 0 || !n.Hostinfo.Valid() || n.Hostinfo.ShareeNode() || n.IsJailed || n.IsWireGuardOnly || n.Expired || (!n.KeyExpiry.IsZero() && !time.Now().Before(n.KeyExpiry)) {
		return false
	}
	for _, p := range n.Addresses {
		if p.IsSingleIP() && p.Addr().Unmap() == ip.Addr() {
			return true
		}
	}
	return false
}

func fieldLogin(t *testing.T, parent context.Context, lc *local.Client, prior string, round int, rt *tailscaleInboundRuntime) string {
	t.Helper()
	budget := 60 * time.Second
	if prior == "" {
		budget = 8 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	opened := false
	for {
		s, err := lc.Status(ctx)
		if err == nil && s != nil {
			if prior != "" && s.BackendState == "NeedsLogin" {
				fmt.Println("FIELD PHASE", round, "login_required")
				t.Fatal("unexpected login required")
			}
			if s.BackendState == "Running" && s.Self != nil && s.Self.ID != "" && !s.Self.Expired && s.Self.InNetworkMap {
				current := fieldNodeID(string(s.Self.ID))
				if prior == "" && !opened || prior != "" && prior != current || current == *fieldCaller {
					fmt.Println("FIELD PHASE", round, "identity_changed")
					t.Fatal("identity")
				}
				paired := false
				for _, p := range s.Peer {
					if p != nil && p.ID != "" && !p.Expired && p.InNetworkMap && fieldNodeID(string(p.ID)) == *fieldCaller {
						paired = true
					}
				}
				rt.mu.Lock()
				listening := len(rt.listeners) == 2 && !rt.closed
				rt.mu.Unlock()
				if paired && listening {
					return current
				}
			} else if prior == "" && !opened && s.AuthURL != "" {
				if !approvalPage.MatchString(s.AuthURL) {
					t.Fatal("invalid destination")
				}
				link, err := windows.UTF16PtrFromString(s.AuthURL)
				if err != nil || windows.ShellExecute(0, nil, link, nil, nil, windows.SW_SHOWNORMAL) != nil {
					t.Fatal("browser unavailable")
				}
				fmt.Println("FIELD APPROVAL")
				opened = true
			}
		}
		select {
		case <-ctx.Done():
			fmt.Println("FIELD PHASE", round, "readiness_timeout")
			t.Fatal("identity or listener timeout")
		case <-tick.C:
		}
	}
}

// Each test service emits only its fixed synthetic response. It has no
// application state, local file access, protocol handlers or upstream dials.
func fieldBackend(ln *net.TCPListener, marker byte, done chan<- error) {
	for {
		c, err := ln.AcceptTCP()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				err = nil
			}
			done <- err
			return
		}
		err = c.SetDeadline(time.Now().Add(6 * time.Second))
		var b [4096]byte
		if err == nil {
			_, err = io.ReadFull(c, b[:])
		}
		if err == nil && !bytes.Equal(b[:], bytes.Repeat([]byte{marker}, len(b))) {
			err = errors.New("unexpected synthetic request")
		}
		if err == nil {
			var n int
			n, err = c.Write(b[:])
			if n != len(b) && err == nil {
				err = io.ErrShortWrite
			}
		}
		if err = errors.Join(err, c.Close()); err != nil {
			done <- err
			return
		}
	}
}

func fieldPrivateHome(t *testing.T) string {
	t.Helper()
	// The parent creates and verifies a fresh user-only root, then pins it
	// as the child process's TEMP. Never open an existing profile.
	root := os.Getenv("OBSERVER_RELOAD_FIXTURE")
	if root == "" || !filepath.IsAbs(root) || filepath.Clean(os.TempDir()) != root || !strings.HasPrefix(filepath.Base(root), "observer-session-") {
		t.Fatal("dedicated private root required")
	}
	private := t.TempDir()
	resolved, err := filepath.EvalSymlinks(private)
	if err != nil {
		t.Fatal("cannot resolve temporary directory")
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(rel) || rel == "." {
		t.Fatal("unexpected private state parent")
	}
	return private
}

func TestFieldPrivateState(t *testing.T) {
	private := fieldPrivateHome(t)
	if err := os.WriteFile(filepath.Join(private, "fixture"), []byte("synthetic"), 0600); err != nil {
		t.Fatal("unable to prepare fixture")
	}
}

func TestFieldInboundReceiver(t *testing.T) {
	if !fieldIDPattern.MatchString(*fieldCaller) {
		t.Fatal("explicit operator test required")
	}
	for _, name := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE", "TSNET_FORCE_LOGIN"} {
		if os.Getenv(name) != "" {
			t.Fatal("implicit authentication disallowed")
		}
	}
	log.SetLevel(log.SILENT)
	private := fieldPrivateHome(t)
	home := C.Path.HomeDir()
	C.SetHomeDir(private)
	defer C.SetHomeDir(home)
	ctx, cancel := context.WithTimeout(t.Context(), 14*time.Minute)
	defer cancel()
	commands := bufio.NewScanner(io.LimitReader(os.Stdin, 512))
	id := ""
	completed := false
	for round := 0; round < 4; round++ {
		id, completed = fieldRound(t, ctx, commands, id, round)
		if t.Failed() {
			t.FailNow()
		}
		fmt.Println("FIELD RELEASED", round)
		if completed {
			break
		}
	}
	if !completed {
		t.Fatal("incomplete shutdown")
	}
	fmt.Println("FIELD FINISHED")
}

func fieldRound(t *testing.T, ctx context.Context, commands *bufio.Scanner, previous string, round int) (string, bool) {
	t.Helper()
	specs := make([]TailscaleInboundOption, 2)
	for i := range specs {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal("local service")
		}
		done := make(chan error, 1)
		go fieldBackend(ln, byte(65+i), done)
		defer func() {
			if err := ln.Close(); err != nil {
				t.Error("loopback close")
			}
			if err := <-done; err != nil {
				t.Error("loopback transaction")
			}
		}()
		specs[i] = TailscaleInboundOption{Listen: fmt.Sprintf(":%d", 18081+i), Target: ln.Addr().String(), MaxConnections: 1, IdleTimeout: 8}
	}
	if err := validateTailscaleInbounds(specs); err != nil {
		t.Fatal("invalid loopback rules")
	}
	disabled := false
	opt := TailscaleOption{Name: "attended", Hostname: "observer-reload-inbound", StateDir: "field", ControlURL: ipn.DefaultControlURL, Ephemeral: false, AcceptRoutes: &disabled}
	// Non-ephemeral registration is required across Server.Close. Only
	// the receiver uses this new private directory, for this run alone.
	// Hold automatic activation until we attach the test peer guard.
	fmt.Println("FIELD PHASE", round, "construct")
	out, err := NewTailscale(opt)
	if err != nil {
		t.Fatal("construct")
	}
	finishing := true
	defer func() {
		if finishing && out.serverStarted {
			lc, err := out.server.LocalClient()
			c, stop := context.WithTimeout(context.Background(), 12*time.Second)
			if err != nil || lc.Logout(c) != nil {
				t.Error("logout")
			} else {
				fmt.Println("FIELD LOGOUT")
			}
			stop()
		}
		if err := out.Close(); err != nil {
			fmt.Println("FIELD PHASE", round, "close_error")
			t.Error("close")
		}
		rt := out.inbounds
		if rt != nil {
			rt.mu.Lock()
			empty := rt.closed && len(rt.activeConns) == 0 && len(rt.listeners) == 0
			rt.mu.Unlock()
			if !empty {
				t.Error("resources retained")
			}
		}
	}()
	out.server.UserLogf = func(string, ...any) {}
	out.server.Logf = out.server.UserLogf
	out.option.Inbounds = specs
	out.inbounds = newTailscaleInboundRuntime(opt.Name, specs)
	guard := &fieldProvider{ctx: out.ctx, server: out.server}
	fmt.Println("FIELD PHASE", round, "startup")
	out.inbounds.startAsync(out.ctx, out.ensureStarted, guard)
	if err := out.waitBackendInitialized(ctx); err != nil {
		t.Fatal("startup")
	}
	lc, err := out.server.LocalClient()
	if err != nil {
		t.Fatal("missing owner client")
	}
	fmt.Println("FIELD PHASE", round, "backend")
	id := fieldLogin(t, ctx, lc, previous, round, out.inbounds)
	if _, err := fmt.Println("FIELD READY", round, id); err != nil {
		t.Fatal("signal")
	}
	if !commands.Scan() {
		t.Fatal("missing completion")
	}
	parts := strings.Fields(commands.Text())
	if len(parts) != 3 || parts[0] != "done" {
		t.Fatal("invalid completion")
	}
	var counts [2]uint64
	for i, v := range parts[1:] {
		if v == "1" {
			counts[i] = 1
		} else if v != "0" {
			t.Fatal("invalid count")
		}
	}
	until := time.Now().Add(4 * time.Second)
	for {
		states := out.inbounds.Stats()
		ok := len(states) == 2 && guard.denied.Load() == 0
		for i, r := range states {
			if i >= 2 || r.ActiveConns != 0 || r.AcceptedConns != counts[i] || r.RejectedConns != 0 || r.DialErrors != 0 || r.BytesIn != counts[i]*4096 || r.BytesOut != counts[i]*4096 {
				ok = false
			}
		}
		if ok {
			break
		}
		if time.Now().After(until) {
			fmt.Println("FIELD PHASE", round, "receipt_mismatch")
			t.Fatal("receipt mismatch")
		}
		select {
		case <-ctx.Done():
			t.Fatal("cancelled")
		case <-time.After(20 * time.Millisecond):
		}
	}
	fmt.Println("FIELD PHASE", round, "receipts")
	finishing = round == 3
	return id, finishing
}
