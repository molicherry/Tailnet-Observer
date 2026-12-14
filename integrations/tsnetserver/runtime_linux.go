package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"golang.org/x/sys/unix"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
	"tailscale.com/tsnet"
)

// Do not claim an existing system client or an arbitrary tsnet directory.
// A second initialization can resume only an enrollment made by this command.
func provisionNode(ctx context.Context, root string) (*tsnet.Server, bool, error) {
	dir := filepath.Join(root, "tsnet")
	receipt := filepath.Join(root, "enrolled-node")
	if _, err := os.Lstat(dir); err == nil {
		id, err := readPrivate(ctx, receipt)
		if err != nil || !ingest.ValidID(string(id)) {
			return nil, false, errState
		}
		s, err := existingServer(dir, string(id))
		return s, false, err
	} else if !os.IsNotExist(err) {
		return nil, false, errState
	}
	if _, err := os.Lstat(receipt); !os.IsNotExist(err) {
		return nil, false, errState
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, false, errState
	}
	st, err := store.NewFileStore(discardLog, filepath.Join(dir, "tailscaled.state"))
	if err != nil {
		return nil, false, errState
	}
	return &tsnet.Server{
		Dir: dir, Store: st, Hostname: "observer-server", ControlURL: ipn.DefaultControlURL,
		Logf: discardLog, UserLogf: discardLog,
		SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
	}, true, nil
}

func lockService(root string) (*os.File, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root || !localRoot(root) || !privatePath(root, true) {
		return nil, errProfile
	}
	dir, err := os.Open(root)
	if err != nil {
		return nil, errProfile
	}
	var st unix.Stat_t
	if unix.Fstat(int(dir.Fd()), &st) != nil || st.Uid != uint32(os.Geteuid()) ||
		st.Mode&07777 != 0700 || unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		if dir.Close() != nil {
			return nil, errors.New("cannot release initialization directory")
		}
		return nil, errProfile
	}
	if err := checkDatabaseFiles(dir, "private.sqlite"); err != nil {
		if dir.Close() != nil {
			return nil, errors.Join(err, errors.New("cannot release server directory"))
		}
		return nil, err
	}
	return dir, nil
}

func checkDatabaseFiles(dir *os.File, filename string) error {
	for _, suffix := range []string{"", "-shm", "-wal", "-journal"} {
		var db unix.Stat_t
		err := unix.Fstatat(int(dir.Fd()), filename+suffix, &db, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil || db.Mode&unix.S_IFMT != unix.S_IFREG || db.Uid != uint32(os.Geteuid()) || db.Nlink != 1 || db.Mode&0077 != 0 {
			return errProfile
		}
	}
	return nil
}

func initServer(parent context.Context, root string, opts fieldOptions) (err error) {
	if os.Getuid() != os.Geteuid() || os.Geteuid() == 0 || os.Geteuid() == 65534 {
		return errors.New("server-init requires a dedicated non-root service account")
	}
	ctx, stop := signal.NotifyContext(parent, syscall.SIGHUP)
	defer stop()
	lock, err := lockService(root)
	if err != nil {
		return err
	}
	defer func() {
		if lock.Close() != nil {
			err = errors.Join(err, errors.New("cannot release initialization directory"))
		}
	}()
	for _, name := range []string{"config.json", "private.sqlite", "private.sqlite-shm", "private.sqlite-wal", "private.sqlite-journal"} {
		if _, e := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(e) {
			return errWriteProfile
		}
	}
	in, err := fieldInput(ctx)
	if err != nil {
		return err
	}
	tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		return errors.New("server-init requires a trusted controlling terminal")
	}
	defer func() {
		if tty.Close() != nil {
			err = errors.Join(err, errors.New("cannot close private terminal"))
		}
	}()
	t := fieldConsole{in: in, out: tty}
	if opts.domain != "" {
		fmt.Println(fieldCTNotice)
		if _, err := serviceTLS(root, opts.domain); err != nil {
			return err
		}
	}
	req, err := t.prompt(ctx, "Paste the Windows lite-init request (TOP1W.)")
	if err != nil {
		return err
	}
	hello, err := servicePairing.validate(req)
	if err != nil || hello.domain != opts.domain || hello.node.ip.Is6() != opts.ipv6 {
		return errFieldPair
	}
	s, fresh, err := provisionNode(ctx, root)
	if err != nil {
		return err
	}
	lc, err := s.LocalClient()
	if err != nil {
		return errors.New("cannot initialize dedicated tsnet node")
	}
	defer func() {
		// Keep the approved identity for serve, including after an interrupted pairing.
		if s.Close() != nil {
			err = errors.Join(err, errors.New("cannot stop enrollment process cleanly"))
		}
	}()
	if fresh {
		login, cancel := context.WithTimeout(ctx, 10*time.Minute)
		err = awaitApprovalWith(login, lc, func(link string) error {
			if _, e := fmt.Fprintln(tty, "Authorize the persistent observer-server on the same Tailnet\n"+link); e != nil {
				return errors.New("cannot display private login link")
			}
			return nil
		})
		cancel()
		if err != nil {
			return err
		}
	}
	start, cancel := context.WithTimeout(ctx, 45*time.Second)
	st, err := s.Up(start)
	cancel()
	if err != nil {
		return errors.New("dedicated server did not reach running state")
	}
	// Record the approved identity before checking peer availability so an
	// interrupted pairing need not enroll a second node.
	if st == nil || st.Self == nil || !ingest.ValidID(string(st.Self.ID)) {
		return errState
	}
	if _, err := enrolledHost(s.Store, string(st.Self.ID)); err != nil {
		return err
	}
	if fresh {
		if err := publishPrivate(ctx, filepath.Join(root, "enrolled-node"), []byte(st.Self.ID)); err != nil {
			return err
		}
	}
	dst, err := liveIdentity(st, opts.ipv6)
	if err != nil {
		return err
	}
	response, p, err := servicePairing.accept(req, dst)
	if err != nil {
		return err
	}
	v := verifier{client: lc, ns: p.ns, serverIP: dst.ip}
	checkPeer := func() error {
		id, err := v.whoIs(ctx, netip.AddrPortFrom(p.src.ip, fieldPort).String())
		if err != nil || id != p.src.id {
			return errIdentity
		}
		return nil
	}
	if err := checkPeer(); err != nil {
		return err
	}
	receipt, err := t.prompt(ctx, "Paste this full response line on Windows\n"+response+" "+serviceProof(p, "server")+
		"\nPaste the Windows save receipt (TOP1OK.)")
	if err != nil {
		return err
	}
	cfg, err := serverGrant(p, receipt)
	if err != nil {
		return err
	}
	if err := checkPeer(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return errConfig
	}
	if err := publishPrivate(ctx, filepath.Join(root, "config.json"), raw); err != nil {
		return err
	}
	fmt.Println("Persistent server paired. Start the service after this command exits.")
	return nil
}
