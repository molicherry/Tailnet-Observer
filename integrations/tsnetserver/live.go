package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tsnet"
)

// The authorization capability stays between this process and the local browser.
var approvalURL = regexp.MustCompile("^https://login[.]tailscale[.]com/a/[a-zA-Z0-9_-]+$")

type liveNode struct {
	id, tailnet string
	ip          netip.Addr
}

func liveIdentity(st *ipnstate.Status, ipv6 bool) (liveNode, error) {
	return boundIdentity(st, ipv6, "")
}

func boundIdentity(st *ipnstate.Status, ipv6 bool, proofTailnet string) (liveNode, error) {
	if st != nil && st.Self != nil && st.CurrentTailnet != nil {
		n := liveNode{id: string(st.Self.ID), tailnet: string(st.CurrentTailnet.StableID)}
		if proofTailnet != "" {
			if n.tailnet != "" && n.tailnet != proofTailnet {
				return liveNode{}, errIdentity
			}
			n.tailnet = proofTailnet
		}
		for _, address := range st.TailscaleIPs {
			if validFieldIP(address) && address.Is6() == ipv6 {
				n.ip = address
				break
			}
		}
		v := verifier{serverIP: n.ip, ns: protocol.NamespaceBinding{
			ServerNodeID: n.id, TailnetID: n.tailnet, Channel: protocol.TransportModeSchemeATailnetHTTP,
		}}
		if ingest.ValidID(n.id) && ingest.ValidID(n.tailnet) && n.ip.IsValid() && v.validSelfFor(st, proofTailnet != "") {
			return n, nil
		}
	}
	return liveNode{}, errors.New("running Tailscale node with the selected address family required")
}

func installedNode(ctx context.Context, client *local.Client, ipv6 bool) (liveNode, error) {
	return boundInstalledNode(ctx, client, ipv6, "")
}

func boundInstalledNode(ctx context.Context, client *local.Client, ipv6 bool, proofTailnet string) (liveNode, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	prefs, err := client.GetPrefs(ctx)
	if err != nil || prefs == nil || (prefs.ControlURL != "" && !ipn.IsLoginServerSynonym(prefs.ControlURL)) {
		return liveNode{}, errors.New("cannot confirm installed official control plane")
	}
	st, err := client.StatusWithoutPeers(ctx)
	if err != nil {
		return liveNode{}, errors.New("installed LocalAPI unavailable")
	}
	n, err := boundIdentity(st, ipv6, proofTailnet)
	if err != nil {
		return liveNode{}, err
	}
	return n, checkLiveInterface(n.ip)
}

func awaitApproval(ctx context.Context, lc *local.Client) error {
	return awaitApprovalWith(ctx, lc, openApproval)
}

func awaitApprovalWith(ctx context.Context, lc *local.Client, present func(string) error) error {
	return waitForApproval(ctx, lc.StatusWithoutPeers, present, os.Stdout)
}

// Keep progress independent of the caller's node name and of the approval URL.
// An accepted browser handoff says nothing about the result of the login.
func waitForApproval(ctx context.Context, read func(context.Context) (*ipnstate.Status, error), present func(string) error, out io.Writer) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	// Bound the initial LocalAPI read too. Once the request has been
	// presented, only the caller's original authorization deadline applies.
	poll, stop := context.WithTimeout(ctx, time.Minute)
	defer stop()
	presented := false
	last := "Tailscale status not yet received"
	for poll.Err() == nil {
		st, err := read(poll)
		if poll.Err() != nil {
			break
		}
		phase := "Tailscale status unavailable"
		if err == nil && st != nil {
			if st.BackendState == "Running" {
				if !presented {
					return errors.New("unexpected authentication without interactive approval")
				}
				return nil
			}
			if !presented && st.AuthURL != "" {
				if !approvalURL.MatchString(st.AuthURL) {
					return errors.New("unexpected Tailscale authorization destination")
				}
				if err := present(st.AuthURL); err != nil {
					return errors.New("cannot present the Tailscale sign-in request")
				}
				presented = true
				stop()
				poll = ctx
			}
			switch {
			case st.BackendState == "NeedsMachineAuth":
				phase = "Waiting for Tailscale device approval"
			case !presented:
				phase = "Waiting for the Tailscale sign-in request"
			case st.BackendState == "NeedsLogin":
				phase = "Waiting for Tailscale login confirmation"
			case st.BackendState == "Starting":
				phase = "Tailscale node starting"
			default:
				phase = "Tailscale node not running"
			}
		}
		if phase != last {
			if _, err := fmt.Fprintln(out, phase); err != nil {
				return errors.New("cannot report Tailscale approval progress")
			}
			last = phase
		}
		select {
		case <-poll.Done():
		case <-ticker.C:
		}
	}
	if !presented && ctx.Err() == nil {
		return fmt.Errorf("no interactive sign-in request received (%s): %w", last, poll.Err())
	}
	return fmt.Errorf("Tailscale approval incomplete (%s): %w", last, poll.Err())
}

func runLive(parent context.Context) (err error) {
	if err := checkEnvironment(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Minute)
	defer cancel()
	installed := new(local.Client)
	src, err := installedNode(ctx, installed, false)
	if err != nil {
		return err
	}
	dir, err := liveDir()
	if err != nil {
		return err
	}
	defer func() {
		if clearSession(dir) != nil {
			err = errors.Join(err, errors.New("temporary check directory cleanup incomplete"))
		} else {
			fmt.Println("Temporary database and directory removed")
		}
	}()
	s := &tsnet.Server{
		Dir: dir, Store: new(mem.Store), Hostname: "observer-server", Ephemeral: true,
		ControlURL: ipn.DefaultControlURL, Logf: discardLog, UserLogf: discardLog,
		SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
	}
	fmt.Println("Installed client verified; starting an ephemeral test node")
	testClient, err := s.LocalClient()
	if err != nil {
		return errors.New("cannot initialize the ephemeral tsnet server")
	}
	// Only the private in-process LocalAPI can ever be logged out.
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if testClient.Logout(c) != nil {
			err = errors.Join(err, errors.New("temporary node logout not confirmed"))
		} else {
			fmt.Println("Temporary node logout acknowledged")
		}
		if s.Close() != nil {
			err = errors.Join(err, errors.New("tsnet shutdown failed"))
		}
	}()
	if err := awaitApproval(ctx, testClient); err != nil {
		return err
	}
	runCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	st, err := s.Up(runCtx)
	if err != nil {
		return errors.New("temporary server failed to reach running state")
	}
	dst, err := liveIdentity(st, false)
	if err != nil {
		return err
	}
	if dst.tailnet != src.tailnet || dst.id == src.id || dst.ip == src.ip {
		return errors.New("test requires distinct nodes in the same Tailnet")
	}
	ns := protocol.NamespaceBinding{
		ServerNodeID: dst.id, TailnetID: src.tailnet, LocalNodeID: src.id,
		InstanceID: rand.Text(), ServerURL: "http://" + dst.ip.String() + ":8080", Channel: protocol.TransportModeSchemeATailnetHTTP,
	}
	policy, err := livePolicy(installed, ns, src.ip, dst.ip)
	if err != nil {
		return errors.New("cannot establish a dedicated client policy")
	}
	v := &verifier{client: testClient, ns: ns, serverIP: dst.ip}
	ready, done := context.WithTimeout(runCtx, 30*time.Second)
	defer done()
	for {
		if policy.VerifyTailnetPeer(ready, dst.ip, dst.id) == nil {
			// Preflight only. Each real request revalidates its connection address.
			id, e := v.whoIs(ready, netip.AddrPortFrom(src.ip, 12345).String())
			if e == nil && id == src.id {
				break
			}
		}
		select {
		case <-ready.Done():
			return errors.New("both nodes could not confirm each other's identity; check device approval and Tailnet access")
		case <-time.After(time.Second):
		}
	}
	done()
	fmt.Println("Both stable node IDs and common Tailnet verified")
	agent, reader := rand.Text()+rand.Text(), rand.Text()+rand.Text()
	grant := server.PrivateConfig{
		Namespace: ns, AgentID: rand.Text(), ReaderNodeID: src.id, WhoIs: v.whoIs,
		AgentDigest: sha256.Sum256([]byte(agent)), ReaderDigest: sha256.Sum256([]byte(reader)),
	}
	session := &liveSession{ts: s, path: filepath.Join(dir, "snapshot.sqlite"), grant: grant, ip: dst.ip}
	if err := session.start(runCtx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.close()) }()
	restart := func(c context.Context) error {
		if err := session.close(); err != nil {
			return err
		}
		fmt.Println("Registration, ACK, snapshot readback, authorization and replay checks passed")
		return session.start(c)
	}
	if err := checkRoundTrip(runCtx, policy, ns, grant.AgentID, agent, reader, restart); err != nil {
		return err
	}
	fmt.Println("New listener and SQLite reopen verified; fresh read and replay passed")
	return nil
}

func clearSession(dir string) error {
	for _, name := range []string{"snapshot.sqlite-wal", "snapshot.sqlite-shm", "snapshot.sqlite-journal", "snapshot.sqlite"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Remove(dir)
}

type liveSession struct {
	ts interface {
		Listen(string, string) (net.Listener, error)
	}
	tls   *tls.Config
	db    *storage.Store
	path  string
	ip    netip.Addr
	grant server.PrivateConfig
	stop  func() error
}

func (l *liveSession) start(ctx context.Context) error {
	if l.stop != nil {
		return errors.New("session already running")
	}
	ns := l.grant.Namespace
	target, err := fieldTarget(ns, l.ip)
	if err != nil || l.ts == nil || (l.tls != nil) != (ns.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS) {
		return errors.New("invalid field listener, transport or TLS configuration")
	}
	db, err := storage.Open(ctx, l.path)
	if err != nil {
		return errors.New("cannot open temporary SQLite database")
	}
	closeDB := func() error {
		if db.Close() != nil {
			return errors.New("closing SQLite failed")
		}
		return nil
	}
	handler, err := server.NewPrivateHandler(db, l.grant)
	if err != nil {
		return errors.Join(errors.New("invalid session grant"), closeDB())
	}
	ln, err := l.ts.Listen(fieldNetwork(l.ip), target.String())
	if err != nil {
		return errors.Join(errors.New("cannot listen on private tsnet address"), closeDB())
	}
	if l.tls != nil {
		ln = tls.NewListener(ln, l.tls)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- serve(runCtx, ln, handler) }()
	l.db = db
	l.stop = func() error {
		cancel()
		return errors.Join(<-done, closeDB())
	}
	return nil
}

func (l *liveSession) close() error {
	if l.stop == nil {
		return nil
	}
	stop := l.stop
	l.stop = nil
	l.db = nil
	return stop()
}
