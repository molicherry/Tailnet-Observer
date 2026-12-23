//go:build integration && observer_host_field && observer_web && ts_omit_logtail

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in paired field check. The harness uses a throwaway service root and
// never starts a second VPN. The operator supplies an out-of-band digest
// of both verified node bindings, never a token or an existing profile.
type exactFieldListener struct {
	net.Listener
	only netip.Addr
}

func (l *exactFieldListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		addr, err := netip.ParseAddrPort(c.RemoteAddr().String())
		if err == nil && addr.Addr() == l.only {
			return c, nil
		}
		if c.Close() != nil {
			return nil, errIdentity
		}
	}
}

func testHostOpener(peer liveNode, failStandalone bool) endpointOpener {
	return func(ctx context.Context, dir string, cfg *listenerConfig) (privateEndpoint, error) {
		if cfg.host == nil {
			if failStandalone {
				return privateEndpoint{}, errState
			}
			return privateEndpoint{}, errMode
		}
		ep, err := openPrivateEndpoint(ctx, dir, cfg)
		if err != nil {
			return privateEndpoint{}, err
		}
		checked := cfg.grant.WhoIs
		cfg.grant.WhoIs = func(ctx context.Context, addr string) (string, error) {
			id, e := checked(ctx, addr)
			if e != nil || id != peer.id {
				return "", errIdentity
			}
			return id, nil
		}
		ep.listener = &exactFieldListener{ep.listener, peer.ip}
		return ep, nil
	}
}

func acceptHostLab(ctx context.Context, t *testing.T, host hostSnapshot) (net.Conn, *bufio.Scanner, string, liveNode) {
	t.Helper()
	expected := os.Getenv("OBSERVER_HOST_FIELD_PIN")
	readerPin := os.Getenv("OBSERVER_HOST_READER_PIN")
	if !fieldHostSHA.MatchString(expected) || !fieldHostSHA.MatchString(readerPin) {
		t.Fatal("field check requires a preverified host/reader digest")
	}
	ln, err := listenHost(ctx, host.ip, host.index)
	if err != nil {
		t.Fatal(err)
	}
	deadline, _ := ctx.Deadline()
	if ln.(*net.TCPListener).SetDeadline(deadline) != nil {
		t.Fatal("listener deadline")
	}
	var conn net.Conn
	for {
		conn, err = ln.Accept()
		if err != nil {
			if ln.Close() != nil {
				t.Error("control listener close failed")
			}
			t.Fatal("no field peer before deadline")
		}
		check, stop := context.WithTimeout(ctx, 3*time.Second)
		addr, e := netip.ParseAddrPort(conn.RemoteAddr().String())
		peer, pe := linuxHost().api.WhoIs(check, conn.RemoteAddr().String())
		stop()
		if e == nil && pe == nil && peer != nil && peer.Node != nil && fmt.Sprintf("%x", sha256.Sum256([]byte(string(peer.Node.StableID)+"|"+addr.Addr().String()))) == readerPin {
			break
		}
		if conn.Close() != nil {
			t.Fatal("unverified peer close failed")
		}
	}
	if ln.Close() != nil {
		t.Fatal("control listener close failed")
	}
	t.Cleanup(func() {
		if conn.Close() != nil {
			t.Error("field channel close")
		}
	})
	if conn.SetDeadline(deadline) != nil {
		t.Fatal("field deadline")
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, maxFieldLine), maxFieldLine)
	if !sc.Scan() {
		t.Fatal("missing field request")
	}
	req := sc.Text()
	hello, e := servicePairing.validate(req)
	ap, e2 := netip.ParseAddrPort(conn.RemoteAddr().String())
	if e != nil || e2 != nil || hello.domain != "" || hello.node.ip != ap.Addr() {
		t.Fatal("unexpected field source")
	}
	src := hello.node
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{src.id, src.ip.String(), src.tailnet, string(host.status.Self.ID), host.ip.String()}, "|"))))
	if pin != expected {
		t.Fatal("field pair not pinned")
	}
	// No reply before the trusted pin and LocalAPI peer checks have passed.
	return conn, sc, req, src
}

func TestHostFieldServer(t *testing.T) {
	if !serviceAccount() || checkEnvironment() != nil {
		t.Fatal("dedicated non-root test account required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	sys := linuxHost()
	root := modeRoot(t)
	plan, err := planInit(root, modeAuto, detectServerMode)
	if err != nil || plan.mode != modeHost || !plan.first {
		t.Fatal("fresh host detection")
	}
	if err := run(ctx, []string{"server-mode", root, "check"}); err != nil {
		t.Fatal(err)
	}
	snap, err := sys.snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	conn, sc, req, reader := acceptHostLab(ctx, t, snap)
	in := make(chan string, 1)
	receiptDone := make(chan struct{})
	go func() {
		defer close(receiptDone)
		defer close(in)
		if sc.Scan() {
			in <- sc.Text()
		}
	}()
	if err := plan.pairHost(ctx, fieldConsole{in: in, out: conn}, req, reader, sys, probeHostBind); err != nil {
		t.Fatal("host pairing failed", err)
	}
	<-receiptDone
	checkSelection(t, root, modeSelection{active: modeHost})
	if _, err := os.Lstat(filepath.Join(root, "tsnet")); !os.IsNotExist(err) {
		t.Fatal("unexpected independent state")
	}
	if err := run(ctx, []string{"serve", root, "--origins"}); !errors.Is(err, errHostOrigins) {
		t.Fatal("host origin accepted")
	}
	receive := func(send, want string) {
		t.Helper()
		if _, e := fmt.Fprintln(conn, send); e != nil || !sc.Scan() || sc.Text() != want {
			t.Fatal("field exchange failed at", send)
		}
	}
	opener := testHostOpener(reader, false)
	stop := startTestProfile(t, ctx, root, opener)
	receive("HOST-READY", "RESTART")
	t.Log("host auto selection and paired requests verified")
	p := prepareSyntheticStandalone(t, ctx, root)
	switchTo := func(m serverMode) {
		t.Helper()
		if err := run(ctx, []string{"server-mode", root, "switch", string(m)}); err != nil {
			t.Fatal("stage", m, err)
		}
	}
	switchTo(modeStandalone)
	checkSelection(t, root, modeSelection{active: modeHost, pending: modeStandalone})
	stop()
	checkSyntheticStandalone(t, ctx, root, p)
	t.Log("standalone simulated transport and isolated empty database verified")
	switchTo(modeHost)
	stop = startTestProfile(t, ctx, root, opener)
	checkSelection(t, root, modeSelection{active: modeHost})
	receive("HOST-RESTORED", "ROLLBACK")
	switchTo(modeStandalone)
	stop()
	stop = startTestProfile(t, ctx, root, testHostOpener(reader, true))
	checkSelection(t, root, modeSelection{active: modeHost, failed: modeStandalone})
	receive("HOST-RECOVERED", "FINISH")
	stop()
	if err := probeHostBind(ctx, snap); err != nil {
		t.Fatal("test listener not released")
	}
	if _, e := fmt.Fprintln(conn, "DONE"); e != nil {
		t.Fatal("field close receipt")
	}
	t.Log("host restart and recovery from injected standalone startup failure verified")
}
