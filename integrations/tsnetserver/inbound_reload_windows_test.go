//go:build e2e && windows && ts_omit_logtail

package main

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
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tsnet"
)

var receiverDigest = flag.String("reload-receiver-sha256", "", "checked receiver test binary digest")
var reloadDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func reloadID(id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("observer/field-reload/v1\n"+id)))
}

func verifyReceiverExecutable() (string, error) {
	bad := errors.New("expected a pinned receiver in the test directory")
	exe, err := os.Executable()
	if err != nil || !reloadDigest.MatchString(*receiverDigest) {
		return "", bad
	}
	p := filepath.Join(filepath.Dir(exe), "to-reload-receiver.test.exe")
	stat, err := os.Lstat(p)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > 160<<20 {
		return "", bad
	}
	f, err := os.Open(p)
	if err != nil {
		return "", bad
	}
	h := sha256.New()
	copied, err := io.Copy(h, f)
	if errors.Join(err, f.Close()) != nil || copied != stat.Size() || fmt.Sprintf("%x", h.Sum(nil)) != *receiverDigest {
		return "", bad
	}
	return p, nil
}

// A plain echo covers the actual application TCP path. A control-plane
// handshake, interface state or successful later socket cannot make it pass.
func fieldExchange(t *testing.T, ctx context.Context, node *tsnet.Server, lc *local.Client, ip netip.Addr, round, rule int, role string) bool {
	t.Helper()
	dial, cancel := context.WithTimeout(ctx, 12*time.Second)
	start := time.Now()
	conn, err := node.Dial(dial, "tcp", netip.AddrPortFrom(ip, uint16(18081+rule)).String())
	elapsed := time.Since(start)
	expired := errors.Is(dial.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
	cancel()
	if err != nil {
		t.Errorf("ROUND %d rule=%d role=%s dial_ms=%d expired=%t", round, rule, role, elapsed.Milliseconds(), expired)
		probe, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		st, e := lc.Status(probe)
		if e == nil && st != nil {
			for _, p := range st.Peer {
				if p == nil {
					continue
				}
				for _, a := range p.TailscaleIPs {
					if a == ip {
						if p.LastHandshake.After(start) {
							fmt.Printf("FIELD HANDSHAKE ms=%d\n", p.LastHandshake.Sub(start).Milliseconds())
						}
						fmt.Printf("FIELD STATUS map=%t engine=%t magicsock=%t newer=%t\n", p.InNetworkMap, p.InEngine, p.InMagicSock, p.LastHandshake.After(start))
					}
				}
			}
		}
		return false
	}
	cancelIO := context.AfterFunc(ctx, func() {
		if err := conn.SetDeadline(time.Now()); err != nil {
			t.Error("deadline cancellation")
		}
	})
	tx := bytes.Repeat([]byte{byte(65 + rule)}, 4096)
	var rx [4096]byte
	if err = conn.SetDeadline(time.Now().Add(6 * time.Second)); err == nil {
		var n int
		n, err = conn.Write(tx)
		if n != len(tx) && err == nil {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		_, err = io.ReadFull(conn, rx[:])
	}
	cancelIO()
	if err = errors.Join(err, conn.Close()); err != nil || !bytes.Equal(tx, rx[:]) {
		t.Errorf("ROUND %d rule=%d role=%s transport_or_content_failure", round, rule, role)
		return false
	}
	fmt.Printf("FIELD ROUND %d rule=%d role=%s dial_ms=%d verified_bytes=4096\n", round, rule, role, elapsed.Milliseconds())
	return true
}

func reloadPeer(ctx context.Context, lc *local.Client, self liveNode, id string) (netip.Addr, bool) {
	ctx, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err := lc.Status(ctx)
		if err == nil && st != nil {
			here, err := liveIdentity(st, false)
			if err != nil || here != self {
				return netip.Addr{}, false
			}
			for _, p := range st.Peer {
				if p == nil || p.ID == "" || reloadID(string(p.ID)) != id || !p.InNetworkMap || p.Expired {
					continue
				}
				for _, ip := range p.TailscaleIPs {
					if ip.Is4() && validFieldIP(ip) {
						return ip, true
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return netip.Addr{}, false
		case <-tick.C:
		}
	}
}

// Keep the receiver's file-backed state separate from both the installed
// client and the in-memory caller. Verify the directory again before cleanup.
func reloadTemp(t *testing.T) string {
	t.Helper()
	root, err := liveDir()
	if err != nil {
		t.Fatal("cannot prepare private receiver storage")
	}
	created, err := os.Lstat(root)
	if err != nil || !created.IsDir() {
		t.Fatal("cannot identify private receiver storage")
	}
	t.Cleanup(func() {
		current, err := os.Lstat(root)
		user, userErr := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil || userErr != nil || !current.IsDir() || !os.SameFile(created, current) || !sessionPrivate(root, user.User.Sid) {
			t.Error("receiver directory identity changed")
			return
		}
		// A normal child removes its own t.TempDir, including the state file.
		// Also retire the private root on an early process failure.
		if err := os.RemoveAll(root); err != nil {
			t.Error("private receiver directory cleanup")
			return
		}
		if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
			t.Error("receiver cleanup unconfirmed")
			return
		}
		fmt.Println("FIELD INBOUND DIRECTORY REMOVED")
	})
	return root
}

func TestReloadPrivateDir(t *testing.T) {
	var private string
	if !t.Run("isolated", func(t *testing.T) {
		private = reloadTemp(t)
		nested := filepath.Join(private, "fixture")
		if err := os.Mkdir(nested, 0700); err != nil {
			t.Fatal("create fixture directory")
		}
		if err := os.WriteFile(filepath.Join(nested, "test.txt"), []byte("synthetic"), 0600); err != nil {
			t.Fatal("write fixture")
		}
	}) {
		t.Fatal("private directory test failed")
	}
	if _, err := os.Lstat(private); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("temporary state remained")
	}
}

func setReceiverEnv(cmd *exec.Cmd, private string) {
	cmd.Env = append(os.Environ(), "TEMP="+private, "TMP="+private, "OBSERVER_RELOAD_FIXTURE="+private)
}

func TestReloadChildDirectory(t *testing.T) {
	exe, err := verifyReceiverExecutable()
	if err != nil {
		t.Fatal("verified test receiver required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	private := reloadTemp(t)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestFieldPrivateState$", "-test.timeout=25s", "-test.v")
	setReceiverEnv(cmd, private)
	raw, err := cmd.Output()
	if err != nil || !bytes.Contains(raw, []byte("--- PASS: TestFieldPrivateState")) {
		t.Fatal("receiver directory preflight failed")
	}
	entries, err := os.ReadDir(private)
	if err != nil || len(entries) != 0 {
		t.Fatal("receiver did not clean up its directory")
	}
}

var phaseReceipt = regexp.MustCompile("^(construct|startup|backend|login_required|identity_changed|readiness_timeout|receipt_mismatch|receipts|close_error)$")

func TestAttendedInboundReload(t *testing.T) {
	exe, err := verifyReceiverExecutable()
	if err != nil || checkEnvironment() != nil {
		t.Fatal("dedicated verified receiver and clean environment required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 24*time.Minute)
	defer cancel()
	installed := new(local.Client)
	original, err := installedNode(ctx, installed, false)
	if err != nil {
		t.Fatal("official control identity unavailable")
	}
	dir, err := liveDir()
	if err != nil {
		t.Fatal("private temporary directory")
	}
	defer func() {
		if err := clearSession(dir); err != nil {
			t.Error("temporary directory cleanup failed")
		}
	}()
	caller := &tsnet.Server{Hostname: "observer-reload-caller", Dir: dir, Store: new(mem.Store), Ephemeral: true, ControlURL: ipn.DefaultControlURL, Logf: discardLog, UserLogf: discardLog, SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext}
	lc, err := caller.LocalClient()
	if err != nil {
		t.Fatal("cannot start private caller")
	}
	defer func() {
		off, stop := context.WithTimeout(context.Background(), 14*time.Second)
		defer stop()
		if err := lc.Logout(off); err != nil {
			t.Error("caller logout unconfirmed")
		} else {
			fmt.Println("FIELD CALLER LOGOUT")
		}
		if err := caller.Close(); err != nil {
			t.Error("caller shutdown")
		}
	}()
	auth, stop := context.WithTimeout(ctx, 8*time.Minute)
	defer stop()
	if err := awaitApprovalWith(auth, lc, func(link string) error {
		if err := openApproval(link); err != nil {
			return err
		}
		fmt.Println("FIELD CALLER APPROVAL")
		return nil
	}); err != nil {
		t.Fatal("caller approval incomplete", err)
	}
	st, err := caller.Up(auth)
	if err != nil {
		t.Fatal("caller startup")
	}
	self, err := liveIdentity(st, false)
	if err != nil || self.id == original.id || self.tailnet != original.tailnet {
		t.Fatal("caller binding mismatch")
	}
	stop()
	fmt.Println("FIELD CALLER VERIFIED")

	childCtx, stopChild := context.WithTimeout(ctx, 15*time.Minute)
	defer stopChild()
	cmd := exec.CommandContext(childCtx, exe, "-test.run=^TestFieldInboundReceiver$", "-test.timeout=15m", "-field-caller="+reloadID(self.id))
	setReceiverEnv(cmd, reloadTemp(t))
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal("cannot prepare signal channel")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal("cannot prepare receipt channel")
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal("receiver start")
	}
	defer func() {
		if err := in.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error("receiver signal close")
		}
		if err := cmd.Wait(); err != nil {
			t.Error("receiver process failed")
		}
	}()
	scan := bufio.NewScanner(io.LimitReader(out, 64<<10))
	var remote string
	var peer netip.Addr
	ready, released, opened, loggedOut, finished := 0, 0, false, false, false
	for scan.Scan() {
		line := strings.Fields(scan.Text())
		if len(line) < 2 || line[0] != "FIELD" {
			continue
		}
		switch line[1] {
		case "PHASE":
			if len(line) != 4 || line[2] != strconv.Itoa(released) || released >= 4 || !phaseReceipt.MatchString(line[3]) {
				t.Fatal("unexpected progress receipt")
			}
			fmt.Printf("FIELD PHASE round=%d step=%s\n", released, line[3])
		case "APPROVAL":
			if opened || ready != 0 {
				t.Fatal("unexpected receiver enrollment")
			}
			opened = true
			fmt.Println("FIELD INBOUND APPROVAL")
		case "READY":
			if !opened || ready != released || ready >= 4 || len(line) != 4 || line[2] != strconv.Itoa(ready) || !reloadDigest.MatchString(line[3]) {
				t.Fatal("unconfirmed receiver readiness")
			}
			if ready == 0 {
				remote = line[3]
			}
			if line[3] != remote || remote == reloadID(self.id) || remote == reloadID(original.id) {
				t.Fatal("receiver changed or used a different binding")
			}
			stamp := time.Now()
			target, ok := reloadPeer(ctx, lc, self, remote)
			if !ok || peer.IsValid() && peer != target {
				t.Fatal("peer binding unavailable")
			}
			peer = target
			fmt.Printf("FIELD READY round=%d local_lookup_ms=%d\n", ready, time.Since(stamp).Milliseconds())
			counts := [2]int{}
			first := 0
			if ready == 2 {
				first = 1
			}
			if fieldExchange(t, ctx, caller, lc, peer, ready, first, "first") {
				counts[first]++
			} else if ready == 3 && fieldExchange(t, ctx, caller, lc, peer, ready, first, "diagnostic") {
				counts[first]++
			}
			if fieldExchange(t, ctx, caller, lc, peer, ready, 1-first, "other") {
				counts[1-first]++
			}
			if _, err := fmt.Fprintf(in, "done %d %d\n", counts[0], counts[1]); err != nil {
				t.Fatal("signal failed")
			}
			ready++
		case "RELEASED":
			if ready != released+1 || len(line) != 3 || line[2] != strconv.Itoa(released) {
				t.Fatal("unconfirmed release")
			}
			fmt.Printf("FIELD RELEASED round=%d\n", released)
			released++
		case "LOGOUT":
			loggedOut = true
			fmt.Println("FIELD INBOUND LOGOUT")
		case "FINISHED":
			finished = true
		default:
			t.Fatal("unknown receiver receipt")
		}
	}
	if scan.Err() != nil || !finished || !loggedOut || ready != 4 || released != 4 {
		t.Fatal("incomplete inbound evidence")
	}
	end, err := installedNode(ctx, installed, false)
	if err != nil || end != original {
		t.Fatal("installed identity changed")
	}
	fmt.Println("FIELD INSTALLED IDENTITY UNCHANGED")
}
