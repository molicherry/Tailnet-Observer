//go:build e2e && windows && ts_omit_logtail && migrationpeer

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	winio "github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tsnet"
)

// The attended peer speaks only a single fixed synthetic challenge. Only the
// local VM supervisor may register the guest it just observed on its console.
// No node address, stable ID, login URL or traffic is written to test output.
var migrationPipe = flag.String("migration-pipe", "", "fresh local supervisor pipe suffix")
var supervisorName = regexp.MustCompile("^[a-f0-9]{32}$")
var migrationID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,100}$")
var challengePattern = regexp.MustCompile("^O3A1 [0-9a-f]{32}\n$")

const migrationPort = 46281

type migrationGuest struct {
	addr netip.Addr
	id   string
}

func parseMigrationGuest(req string) (migrationGuest, bool) {
	f := strings.Split(req, " ")
	if len(f) != 3 || f[0] != "PAIR" || !migrationID.MatchString(f[2]) {
		return migrationGuest{}, false
	}
	a, err := netip.ParseAddr(f[1])
	if err != nil || !a.Is4() || !validFieldIP(a) {
		return migrationGuest{}, false
	}
	return migrationGuest{a, f[2]}, true
}

func (g migrationGuest) endpoint() string { return netip.AddrPortFrom(g.addr, migrationPort).String() }

type migrationPeer struct {
	s     *tsnet.Server
	local *local.Client
	self  liveNode
	v     *verifier
}

func (p *migrationPeer) matches(ctx context.Context, g migrationGuest, remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil || ap.Addr() != g.addr || ap.Port() == 0 || g.id == p.self.id || g.addr == p.self.ip {
		return false
	}
	id, err := p.v.whoIs(ctx, remote)
	return err == nil && id == g.id
}

func (p *migrationPeer) ready(ctx context.Context, g migrationGuest) bool {
	st, err := p.local.Status(ctx)
	if err != nil || !p.v.validSelf(st) {
		return false
	}
	for _, peer := range st.Peer {
		if peer != nil && string(peer.ID) == g.id && peer.Online && peer.InNetworkMap && !peer.Expired && slices.Contains(peer.TailscaleIPs, g.addr) {
			return p.matches(ctx, g, g.endpoint())
		}
	}
	return false
}

func exchangeMigration(ctx context.Context, c net.Conn, sendFirst bool) (err error) {
	closeConn := closeMigrationEndpoint(ctx, c)
	defer func() { err = errors.Join(err, closeConn()) }()
	end := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		end = d
	}
	if err := c.SetDeadline(end); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var expected string
	if sendFirst {
		var b [16]byte
		rand.Read(b[:])
		expected = "O3A1 " + hex.EncodeToString(b[:]) + "\n"
		if n, err := io.WriteString(c, expected); err != nil {
			return err
		} else if n != len(expected) {
			return io.ErrShortWrite
		}
	}
	var buf [38]byte
	if _, err := io.ReadFull(c, buf[:]); err != nil {
		return err
	}
	if !challengePattern.Match(buf[:]) || sendFirst && expected != string(buf[:]) {
		return errors.New("invalid synthetic response")
	}
	if !sendFirst {
		n, err := c.Write(buf[:])
		if err != nil || n != len(buf) {
			return errors.Join(io.ErrShortWrite, err)
		}
	}
	return ctx.Err()
}

// A deadline bounds the whole operation, but cancellation can come sooner
// during Accept, Read or Write. Close once, and join any cancellation callback
// before the next round can reuse a listener or report a successful exchange.
func closeMigrationEndpoint(ctx context.Context, endpoint io.Closer) func() error {
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { done <- endpoint.Close() })
	return func() error {
		if stop() {
			return endpoint.Close()
		}
		return <-done
	}
}

func (p *migrationPeer) round(ctx context.Context, g migrationGuest, l net.Listener) (outcome string) {
	// An unsolicited connection cannot activate the reverse probe.
	closeListener := closeMigrationEndpoint(ctx, l)
	defer func() {
		if err := closeListener(); err != nil {
			outcome = "listener_close"
		}
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			return "inbound_expired"
		}
		if !p.matches(ctx, g, c.RemoteAddr().String()) {
			if err := c.Close(); err != nil {
				return "unexpected_close"
			}
			continue
		}
		if exchangeMigration(ctx, c, false) != nil {
			return "inbound_data"
		}
		break
	}
	if !p.matches(ctx, g, g.endpoint()) {
		return "outbound_identity"
	}
	dial, done := context.WithTimeout(ctx, 18*time.Second)
	defer done()
	c, err := p.s.Dial(dial, "tcp4", g.endpoint())
	if err != nil {
		return "outbound_connect"
	}
	if !p.matches(ctx, g, c.RemoteAddr().String()) {
		if err := c.Close(); err != nil {
			return "outbound_close"
		}
		return "outbound_identity"
	}
	if exchangeMigration(ctx, c, true) != nil {
		return "outbound_data"
	}
	return "both_38"
}

func readSupervisor(c net.Conn) (string, error) {
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(io.LimitReader(c, 160)).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(line, "\n"), nil
}

// A single supervisor owns each live round. A new registration or STOP
// cancels and joins the last round before the listener can be reused.
type activeMigrationRound struct {
	cancel context.CancelFunc
	done   <-chan string
}

func (p *migrationPeer) beginRound(parent context.Context, guest migrationGuest, l net.Listener) *activeMigrationRound {
	ctx, cancel := context.WithTimeout(parent, 150*time.Second)
	done := make(chan string, 1)
	go func() {
		defer cancel()
		done <- p.round(ctx, guest, l)
	}()
	return &activeMigrationRound{cancel: cancel, done: done}
}

func (p *migrationPeer) serve(ctx context.Context, l net.Listener) (err error) {
	var passes, attempts int
	var active *activeMigrationRound
	finish := func() {
		if active == nil {
			return
		}
		active.cancel()
		outcome := <-active.done
		if outcome == "both_38" {
			passes++
		}
		fmt.Printf("MIGRATION ROUND %d %s\n", attempts, outcome)
		active = nil
	}
	defer finish()
	closeListener := closeMigrationEndpoint(ctx, l)
	defer func() { err = errors.Join(err, closeListener()) }()
	for {
		c, e := l.Accept()
		if e != nil {
			return errors.New("supervisor ended before stop")
		}
		closePipe := closeMigrationEndpoint(ctx, c)
		line, readErr := readSupervisor(c)
		request, valid := parseMigrationGuest(line)
		response := "NO\n"
		switch {
		case readErr != nil:
			response = "NO\n"
		case line == "STOP":
			finish()
			response = "STOPPED\n"
		case line == "STATUS":
			if active != nil && len(active.done) != 0 {
				finish()
			}
			response = fmt.Sprintf("READY %d %d\n", attempts, passes)
		case valid && attempts < 16:
			check, release := context.WithTimeout(ctx, 5*time.Second)
			ok := p.ready(check, request)
			release()
			if ok {
				finish()
				listener, listenErr := p.s.Listen("tcp4", netip.AddrPortFrom(p.self.ip, migrationPort).String())
				if listenErr == nil {
					attempts++
					active = p.beginRound(ctx, request, listener)
					response = fmt.Sprintf("OK %s %s\n", p.self.ip, p.self.id)
					fmt.Println("GUEST PIN CHECKED")
				}
			}
		}
		n, writeErr := io.WriteString(c, response)
		if n != len(response) {
			writeErr = errors.Join(writeErr, io.ErrShortWrite)
		}
		if e := errors.Join(writeErr, closePipe()); e != nil {
			return errors.New("local supervisor response failed")
		}
		if response == "STOPPED\n" {
			fmt.Printf("MIGRATION COMPLETE %d/%d\n", passes, attempts)
			if passes < 4 || attempts != passes {
				return errors.New("incomplete migration checks")
			}
			return nil
		}
	}
}

func TestMigrationPeerProtocol(t *testing.T) {
	for _, line := range []string{"PAIR 192.0.2.1 dummy", "PAIR 127.0.0.1 dummy", "PAIR ::1 dummy", "PAIR unknown dummy", "PAIR 100.65.0.1 bad:0", "PAIR 100.65.0.1 id extra", "PAIR 100.65.0.1 id\n"} {
		if _, ok := parseMigrationGuest(line); ok {
			t.Fatal("invalid guest accepted")
		}
	}
	if _, ok := parseMigrationGuest("PAIR 100.65.0.1 dummy"); !ok {
		t.Fatal("valid guest rejected")
	}
	a, b := net.Pipe()
	ch := make(chan error, 1)
	go func() { ch <- exchangeMigration(t.Context(), a, false) }()
	if e := errors.Join(exchangeMigration(t.Context(), b, true), <-ch); e != nil {
		t.Fatal("positive echo", e)
	}
	a, b = net.Pipe()
	go func() { ch <- exchangeMigration(t.Context(), a, false) }()
	if _, e := io.WriteString(b, "O3A1 "+strings.Repeat("g", 32)+"\n"); e != nil {
		t.Fatal(e)
	}
	if e := <-ch; e == nil {
		t.Fatal("invalid challenge accepted")
	}
	if e := b.Close(); e != nil {
		t.Fatal(e)
	}
}

func TestMigrationRoundCancel(t *testing.T) {
	// A peer may pause mid-frame. Once a byte crosses the pipe, the
	// exchange has passed its initial context check in either direction.
	for _, phase := range []string{"reading", "writing"} {
		t.Run(phase, func(t *testing.T) {
			send := phase == "writing"
			a, b := net.Pipe()
			defer func() {
				if err := b.Close(); err != nil {
					t.Error(err)
				}
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- exchangeMigration(ctx, a, send) }()
			if err := b.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if send {
				if _, err := io.ReadFull(b, make([]byte, 1)); err != nil {
					t.Fatal(err)
				}
			} else if _, err := b.Write([]byte{'O'}); err != nil {
				t.Fatal(err)
			}
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("partial exchange passed on cancellation")
				}
			case <-time.After(time.Second):
				t.Fatal("partial exchange remained blocked after cancellation")
			}
		})
	}
	// Use a real local pipe as an idle listener. Cancellation must release
	// the pending Accept before another round starts under the same name.
	var raw [16]byte
	rand.Read(raw[:])
	suffix := hex.EncodeToString(raw[:])
	for i := 0; i < 3; i++ {
		l, err := listenSupervisor(suffix)
		if err != nil {
			t.Fatal("listener could not be reused", err)
		}
		active := new(migrationPeer).beginRound(t.Context(), migrationGuest{}, l)
		active.cancel()
		select {
		case result := <-active.done:
			if result != "inbound_expired" {
				t.Fatal("unexpected idle listener result")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("listener remained after cancellation")
		}
	}
}

func listenSupervisor(suffix string) (net.Listener, error) {
	if !supervisorName.MatchString(suffix) {
		return nil, errors.New("fresh supervisor suffix missing")
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := u.User.Sid.String()
	return winio.ListenPipe(`\\.\pipe\observer-migration-`+suffix, &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid + "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    512, OutputBufferSize: 512,
	})
}

// No network. Exercise the real user-restricted pipe without authorizing a
// guest or opening a browser. Only a fixed, synthetic status is exchanged.
func TestMigrationLocalPipe(t *testing.T) {
	var raw [16]byte
	rand.Read(raw[:])
	suffix := hex.EncodeToString(raw[:])
	l, err := listenSupervisor(suffix)
	if err != nil {
		t.Fatal("restricted pipe unavailable", err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() {
		conn, e := l.Accept()
		if e != nil {
			done <- e
			return
		}
		s, e := readSupervisor(conn)
		if s != "STATUS" || e != nil {
			done <- errors.Join(errors.New("bad handshake"), e, conn.Close())
			return
		}
		_, e = io.WriteString(conn, "READY 0 0\n")
		done <- errors.Join(e, conn.Close())
	}()
	c, err := winio.DialPipeContext(ctx, `\\.\pipe\observer-migration-`+suffix)
	if err != nil {
		t.Fatal(errors.Join(err, l.Close()))
	}
	_, w := io.WriteString(c, "STATUS\n")
	reply, r := readSupervisor(c)
	if err := errors.Join(w, r, c.Close(), <-done, l.Close()); err != nil || reply != "READY 0 0" {
		t.Fatal("pipe check", err)
	}

	t.Run("incomplete-command", func(t *testing.T) {
		listener, err := listenSupervisor(suffix)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		served := make(chan error, 1)
		go func() { served <- new(migrationPeer).serve(ctx, listener) }()
		client, err := winio.DialPipeContext(ctx, `\\.\pipe\observer-migration-`+suffix)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := client.Close(); err != nil {
				t.Error(err)
			}
		}()
		if n, err := io.WriteString(client, "STAT"); n != 4 || err != nil {
			t.Fatal("could not write partial command", err)
		}
		cancel()
		select {
		case err := <-served:
			if err == nil {
				t.Fatal("partial command completed a migration")
			}
		case <-time.After(time.Second):
			t.Fatal("supervisor remained blocked after cancellation")
		}
	})
}

func TestAttendedMigrationPeer(t *testing.T) {
	if checkEnvironment() != nil || !supervisorName.MatchString(*migrationPipe) {
		t.Fatal("explicit local migration check required")
	}
	ctx, stop := context.WithTimeout(t.Context(), 65*time.Minute)
	defer stop()
	dir, err := liveDir()
	if err != nil {
		t.Fatal("user-restricted temporary path failed")
	}
	defer func() {
		if clearSession(dir) != nil {
			t.Error("temporary directory cleanup failed")
		} else {
			fmt.Println("TEMPORARY DIRECTORY REMOVED")
		}
	}()
	s := &tsnet.Server{Dir: dir, Store: new(mem.Store), Hostname: "observer-migrate-peer", Ephemeral: true, ControlURL: ipn.DefaultControlURL, Logf: discardLog, UserLogf: discardLog, SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext}
	lc, err := s.LocalClient()
	if err != nil {
		t.Fatal("ephemeral client unavailable")
	}
	defer func() {
		off, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if lc.Logout(off) != nil {
			t.Error("temporary logout not confirmed")
		} else {
			fmt.Println("PEER LOGOUT CONFIRMED")
		}
		if s.Close() != nil {
			t.Error("peer close failed")
		}
	}()
	wait, end := context.WithTimeout(ctx, 8*time.Minute)
	defer end()
	if err := awaitApprovalWith(wait, lc, func(link string) error {
		if err := openApproval(link); err != nil {
			return err
		}
		fmt.Println("BROWSER OPENED FOR OBSERVER-MIGRATE-PEER")
		return nil
	}); err != nil {
		t.Fatal("operator login not completed", err)
	}
	st, err := s.Up(wait)
	if err != nil {
		t.Fatal("temporary node unavailable")
	}
	end()
	self, err := liveIdentity(st, false)
	if err != nil || !migrationID.MatchString(self.id) {
		t.Fatal("unconfirmed test identity")
	}
	v := &verifier{client: lc, ns: protocol.NamespaceBinding{ServerNodeID: self.id, TailnetID: self.tailnet, Channel: protocol.TransportModeSchemeATailnetHTTP}, serverIP: self.ip}
	p := &migrationPeer{s: s, local: lc, self: self, v: v}
	pipe, err := listenSupervisor(*migrationPipe)
	if err != nil {
		t.Fatal("unable to bind local supervisor")
	}
	fmt.Println("LOCAL SUPERVISOR READY")
	if err := p.serve(ctx, pipe); err != nil {
		t.Fatal(err)
	}
}
