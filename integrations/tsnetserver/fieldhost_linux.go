package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tsnet"
)

// Keep the authorization URL off stdout and stderr, even if either is
// redirected. The operator must use a trusted, non-recorded terminal.
func fieldHost(parent context.Context, transient bool) (err error) {
	if err := checkEnvironment(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(parent, syscall.SIGHUP)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		return errors.New("field-host requires a controlling terminal (use ssh -t)")
	}
	defer func() {
		if tty.Close() != nil {
			err = errors.Join(err, errors.New("field host terminal close failed"))
		}
	}()
	input, err := fieldInput(ctx)
	if err != nil {
		return err
	}
	terminal := fieldConsole{in: input, out: tty}
	req, err := terminal.prompt(ctx, "Paste Windows request (TO1W.)")
	if err != nil || req == "quit" {
		return err
	}
	hello, err := validateFieldRequest(req)
	if err != nil {
		return err
	}
	var cfg *tls.Config
	if transient && hello.domain == "" {
		return errFieldCertificate
	}
	if hello.domain != "" {
		// Fail before creating any temporary state or requesting login.
		cfg, err = checkedFieldCertificate(ctx, hello.domain, transient)
		if err != nil {
			return err
		}
	}
	return runFieldHost(ctx, terminal, req, hello.node.ip.Is6(), cfg)
}

func runFieldHost(ctx context.Context, terminal fieldConsole, req string, ipv6 bool, cfg *tls.Config) (err error) {
	dir, err := os.MkdirTemp("", "observer-field-")
	if err != nil {
		return errors.New("cannot create temporary field host directory")
	}
	defer func() {
		if clearSession(dir) != nil {
			err = errors.Join(err, errors.New("temporary check directory cleanup incomplete"))
		} else {
			fmt.Println("Temporary database and directory removed")
		}
	}()
	if !privatePath(dir, true) || !filepath.IsAbs(dir) {
		return errors.New("field host requires a private local temporary directory")
	}
	s := &tsnet.Server{
		Dir: dir, Store: new(mem.Store), Hostname: "observer-server", Ephemeral: true,
		ControlURL: ipn.DefaultControlURL, Logf: discardLog, UserLogf: discardLog,
		SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
	}
	lc, err := s.LocalClient()
	if err != nil {
		return errors.New("cannot start temporary server")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if lc.Logout(cleanup) != nil {
			err = errors.Join(err, errors.New("temporary node logout not confirmed"))
		} else {
			fmt.Println("Temporary node logout acknowledged")
		}
		if s.Close() != nil {
			err = errors.Join(err, errors.New("tsnet shutdown failed"))
		}
	}()
	login, stop := context.WithTimeout(ctx, 10*time.Minute)
	err = awaitApprovalWith(login, lc, func(link string) error {
		if _, e := fmt.Fprintln(terminal.out, "Open this private login URL on a trusted device\n"+link); e != nil {
			return errors.New("cannot show authorization link on the terminal")
		}
		return nil
	})
	stop()
	if err != nil {
		return err
	}
	startup, done := context.WithTimeout(ctx, 45*time.Second)
	st, err := s.Up(startup)
	done()
	if err != nil {
		return errors.New("temporary server failed to reach running state")
	}
	dst, err := liveIdentity(st, ipv6)
	if err != nil {
		return err
	}
	response, p, err := acceptFieldPair(req, dst)
	if err != nil {
		return err
	}
	v := &verifier{client: lc, ns: p.ns, serverIP: dst.ip}
	grant := server.PrivateConfig{
		Namespace: p.ns, AgentID: p.agentID, ReaderNodeID: p.src.id, WhoIs: v.whoIs,
		AgentDigest: sha256.Sum256([]byte(p.writer)), ReaderDigest: sha256.Sum256([]byte(p.reader)),
	}
	session := &liveSession{ts: s, path: filepath.Join(dir, "snapshot.sqlite"), ip: dst.ip, grant: grant, tls: cfg}
	if err := session.start(ctx); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.close()) }()
	if _, err := fmt.Fprintf(terminal.out, "Field host ready on private TCP 8080\n%s\nFingerprint %s\n", response, p.fingerprint); err != nil {
		return errors.New("cannot display pairing response")
	}
	return fieldCommands(ctx, terminal, p.restartCode, func() error { return restartFieldHost(ctx, session) })
}
