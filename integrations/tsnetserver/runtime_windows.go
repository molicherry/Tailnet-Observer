package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

func initLite(ctx context.Context, root string, opts fieldOptions) error {
	if !publicClientRoot(root) {
		return errProfile
	}
	return pairReceiver(ctx, root, opts, receiverProfile{}, nil)
}

func pairReceiver(ctx context.Context, root string, opts fieldOptions, previous receiverProfile, staged func(receiverProfile) error) error {
	in, err := fieldInput(ctx)
	if err != nil {
		return err
	}
	fmt.Println(opts.summary())
	return withNewLite(ctx, root, opts.ipv6, func(src liveNode, save func(fieldPair) error) error {
		req, finish, err := servicePairing.start(src, opts.domain)
		if err != nil {
			return err
		}
		t := fieldConsole{in: in, out: os.Stdout}
		line, err := t.prompt(ctx, "Paste this line into server-init on the trusted Linux terminal\n"+req+
			"\nPaste the entire TOP1L. response line here")
		if err != nil {
			return err
		}
		p, err := finishServicePair(line, finish)
		if err != nil {
			return err
		}
		candidate := receiverProfile{writer: p.credential("writer"), reader: p.credential("reader")}
		if previous.paired() && (!previous.canMoveTo(candidate) || staged == nil) {
			return errInvalidMove
		}
		if err := save(p); err != nil {
			return err
		}
		// Publish the protected candidate before the server can receive its
		// receipt. A restart immediately after printing it must be resumable.
		if staged != nil {
			if err := staged(candidate); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(t.out, "Profile saved. Paste this receipt into server-init\nTOP1OK."+serviceProof(p, "client")); err != nil {
			return errors.Join(errPairIncomplete, errors.New("cannot display pairing receipt"))
		}
		return nil
	})
}

func initLiteAuto(ctx context.Context, root, plugin string, target []string) error {
	if !publicClientRoot(root) {
		return errProfile
	}
	err := withNewLite(ctx, root, false, func(src liveNode, save func(fieldPair) error) error {
		fmt.Println("Windows client verified. Checking the installed service and private SSH terminal.")
		return pairLiteAuto(ctx, src, approveObserver, save, func(exchange func(fieldBridge) error) error {
			return runTalusAdapter(ctx, plugin, "service-terminal.mjs", target, exchange)
		})
	})
	if err != nil {
		return err
	}
	fmt.Println("Windows Lite profile and Linux service configuration saved. Pairing complete.")
	return nil
}

// Hold the same single-writer lock for manual and supervised initialization.
// No remote operation may start if the local directory already contains state.
func withNewLite(ctx context.Context, root string, ipv6 bool, setup func(liveNode, func(fieldPair) error) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkLiteDir(root, true); err != nil {
		return err
	}
	lock, err := lockLite(root)
	if err != nil {
		return err
	}
	defer func() {
		if lock.Close() != nil {
			err = errors.Join(err, errProfile)
		}
	}()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "lite.lock" || !entries[0].Type().IsRegular() {
		return errWriteProfile
	}
	client := new(local.Client)
	src, err := installedNode(ctx, client, ipv6)
	if err != nil {
		return err
	}
	return setup(src, func(p fieldPair) error {
		policy, err := livePolicy(client, p.ns, p.src.ip, p.dst.ip)
		if err != nil || p.src != src {
			return errProfile
		}
		if err := waitFieldPeer(ctx, policy, p.dst); err != nil {
			return err
		}
		current, err := installedNode(ctx, client, ipv6)
		if err != nil || current != src {
			return errIdentity
		}
		if _, err := pinnedIndex(src.ip, p.dst.ip); err != nil {
			return err
		}
		return saveCheckedLite(ctx, root, p)
	})
}

func saveCheckedLite(ctx context.Context, root string, p fieldPair) error {
	if err := saveCredentials(ctx, root, p); err != nil {
		return err
	}
	for _, role := range []string{"reader", "writer"} {
		saved, err := loadCredential(ctx, root, role)
		if err != nil || saved != p.credential(role) {
			return errors.Join(errPairIncomplete, errors.New("Windows credential readback failed. No receipt was sent"))
		}
	}
	return nil
}

// An offline preflight for the optional per-user scheduled task. Never
// initialize a profile or contact the installed daemon from this command.
func checkLite(ctx context.Context, root string) error {
	if err := checkLiteDir(root, false); err != nil {
		return err
	}
	w, err := loadCredential(ctx, root, "writer")
	if err != nil {
		return err
	}
	r, err := loadCredential(ctx, root, "reader")
	if err != nil {
		return err
	}
	if w.Namespace != r.Namespace || w.AgentID != r.AgentID || w.ServerIP != r.ServerIP ||
		w.LocalIP != r.LocalIP || w.Token == r.Token {
		return errProfile
	}
	fmt.Println("Local Lite profile verified. Network access was not tested.")
	return nil
}

// showWebAddress only prints the verified private origin. Don't transfer the
// DPAPI reader token, any cookie or the bootstrap credential to the browser.
func showWebAddress(parent context.Context, root string) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	if err := checkLiteDir(root, false); err != nil {
		return err
	}
	c, err := loadCredential(ctx, root, "reader")
	if err != nil {
		return err
	}
	c.Token = ""
	client := new(local.Client)
	current, err := installedNode(ctx, client, c.LocalIP.Is6())
	if err != nil || !c.matches(current) {
		return errIdentity
	}
	policy, err := livePolicy(client, c.Namespace, c.LocalIP, c.ServerIP)
	if err != nil {
		return errProfile
	}
	verified, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return errProfile
	}
	defer verified.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, verified.BaseURL.String(), nil)
	if err != nil {
		return errProfile
	}
	res, err := verified.HTTPClient.Do(req)
	if err != nil || res.Body.Close() != nil || res.StatusCode != http.StatusOK ||
		res.Header.Get("Content-Type") != "text/html; charset=utf-8" || res.Header.Get("X-Frame-Options") != "DENY" {
		return errors.New("cannot confirm the private dashboard on the paired server")
	}
	fmt.Println(c.Namespace.ServerURL)
	return nil
}

func runLite(ctx context.Context, root, command, argument, source string, filter historyFilter) (err error) {
	if err := checkLiteDir(root, false); err != nil {
		return err
	}
	role := "reader"
	switch command {
	case "lite-run":
		role = "writer"
	case "lite-status", "lite-history", "lite-links", "lite-collectors", "lite-diagnostics", "doctor":
	default:
		return errProfile
	}
	c, err := loadCredential(ctx, root, role)
	if err != nil {
		return err
	}
	client := new(local.Client)
	policy, err := livePolicy(client, c.Namespace, c.LocalIP, c.ServerIP)
	if err != nil {
		return errProfile
	}
	// This check also runs on recovered batches, including when the
	// collector could not yet take a new sample after a restart.
	verify := policy.VerifyTailnetPeer
	policy.VerifyTailnetPeer = func(ctx context.Context, ip netip.Addr, id string) error {
		current, err := installedNode(ctx, client, c.LocalIP.Is6())
		if err != nil || !c.matches(current) {
			return sdk.ErrPeerVerificationFailed
		}
		return verify(ctx, ip, id)
	}
	if role == "reader" {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if command == "doctor" {
			c.Token = ""
			return doctor(ctx, policy, false, argument == "--browser-dns", os.Stdout)
		}
		if command == "lite-collectors" {
			return showCollectors(ctx, policy, c, argument == "--list", os.Stdout)
		}
		selection, err := readerSource(ctx, policy, c, source)
		if err != nil {
			return err
		}
		if command == "lite-history" {
			return historyFor(ctx, policy, c, selection, argument, filter)
		}
		if command == "lite-diagnostics" {
			return selectedDiagnostics(ctx, policy, c, selection, os.Stdout)
		}
		if command == "lite-links" {
			return selectedLinks(ctx, policy, c, selection, argument == "--list", os.Stdout)
		}
		return showLiteStatus(ctx, policy, c)
	}
	lock, err := lockLite(root)
	if err != nil {
		return err
	}
	defer func() {
		if lock.Close() != nil {
			err = errors.Join(err, errProfile)
		}
	}()
	if err := originalReceiver(ctx, root); err != nil {
		return err
	}
	return streamLite(ctx, root, client, c, policy, "", argument)
}

func showLiteStatus(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential) error {
	nodes, ok := readCheckNodes(ctx, policy, c.Token, http.StatusOK)
	if !ok {
		return errors.New("cannot read paired server status. Check route, identity and reader permissions")
	}
	if len(nodes) == 0 {
		return errors.New("server reached, no registered Lite snapshot yet")
	}
	n := nodes[0]
	if len(nodes) != 1 || n.AgentID != c.AgentID || n.InstanceID != c.Namespace.InstanceID || n.NodeID != c.Namespace.LocalNodeID ||
		n.ReceivedAt == nil || n.Snapshot == nil || n.Snapshot.Binding.NodeID != n.NodeID || n.Snapshot.Binding.TailnetID != c.Namespace.TailnetID {
		return errors.New("server did not return the expected committed snapshot")
	}
	d := n.Snapshot.LatestDiagnostic
	if d == nil || d.NodeID != n.NodeID || d.TransportMode != c.Namespace.Channel || d.CapturedAt.IsZero() {
		return errors.New("no paired continuous sample on server yet")
	}
	switch d.OfflineCacheStatus {
	case protocol.OfflineCacheEmpty, protocol.OfflineCacheBuffering, protocol.OfflineCacheDegradedDropped:
	default:
		return errors.New("invalid cache status")
	}
	fmt.Printf("Last committed snapshot. Captured %s, received %s, peers %d, cache at capture %s. Current VPN status unknown.\n",
		d.CapturedAt.UTC().Format(time.RFC3339), n.ReceivedAt.UTC().Format(time.RFC3339), len(n.Snapshot.Peers), d.OfflineCacheStatus)
	var named, online, offline, expired int
	for _, p := range n.Snapshot.Peers {
		if p.Presence.MachineName != "" {
			named++
		}
		if p.Presence.Online != nil {
			if *p.Presence.Online {
				online++
			} else {
				offline++
			}
		}
		if p.Presence.KeyExpired {
			expired++
		}
	}
	fmt.Printf("Peers at capture. Named %d, online %d, offline %d, unknown %d, marked key expired %d.\n",
		named, online, offline, len(n.Snapshot.Peers)-online-offline, expired)
	return nil
}
