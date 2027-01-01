//go:build linux || windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

var (
	errPendingReceiver = errors.New("receiver approval still pending. No change to the current destination")
	errInvalidMove     = errors.New("expected a different receiver on this Tailnet, the same collector role and no HTTPS downgrade")
	errReceiverBusy    = errors.New("stop only the collector process before applying a receiver change")
	errRebindUsage     = errors.New("expected status | stage SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN] | pair [--https DOMAIN [--ipv6]] | apply | cancel | rollback")
)

// The same private registration used by normal reporting is the commit
// barrier. Verify only the local binding. No historical batch, peer inventory
// or old credential is used as a test message to a new destination.
func confirmReceiver(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential) error {
	if !c.valid("writer") {
		return errProfile
	}
	b := protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: c.Namespace.TailnetID, NodeID: c.Namespace.LocalNodeID}
	if c.LocalIP.Is4() {
		b.TailnetIPv4 = c.LocalIP.String()
	} else {
		b.TailnetIPv6 = c.LocalIP.String()
	}
	token := protocol.NewSecretString(c.Token)
	defer token.Clear()
	err := lite.ConfirmRegistration(ctx, policy, token, protocol.Registration{
		SchemaVersion: protocol.CurrentSchemaVersion, AgentID: c.AgentID, InstanceID: c.Namespace.InstanceID,
		TargetNamespaceKey: c.Namespace.Key(), Binding: b,
	})
	if err != nil {
		return errors.New("private receiver did not confirm the new registration")
	}
	return nil
}

func proveReceiver(ctx context.Context, p receiverProfile) error {
	c := p.writer
	full := ingest.FullCollector(c.AgentID)
	lc := installedCollector(full)
	src, err := boundInstalledNode(ctx, lc, c.LocalIP.Is6(), proofTailnet(c.Namespace.TailnetID))
	if err != nil || !c.matches(src) {
		return errIdentity
	}
	if full {
		if _, err := readFullCore(ctx, lc, src.id); err != nil {
			return err
		}
	}
	var policy sdk.DialPolicyConfig
	if p.paired() {
		policy, err = livePolicy(lc, c.Namespace, c.LocalIP, c.ServerIP)
		if err != nil {
			return err
		}
		if _, err := readRoster(ctx, policy, p.reader); err != nil {
			return err
		}
	} else {
		policy, err = collectorPolicy(ctx, lc, c)
		if err != nil {
			return err
		}
		state, err := requestCollector(ctx, policy, c)
		if err != nil {
			return err
		}
		if state != "active" {
			return errPendingReceiver
		}
	}
	if err := confirmReceiver(ctx, policy, c); err != nil {
		return err
	}
	current, err := boundInstalledNode(ctx, lc, c.LocalIP.Is6(), proofTailnet(c.Namespace.TailnetID))
	if err != nil || src != current {
		return errIdentity
	}
	return ctx.Err()
}

func lockReceiverChange(root string) (*os.File, error) {
	dir := filepath.Join(root, receiverDir)
	if err := checkLiteDir(dir, true); err != nil {
		return nil, err
	}
	return lockLite(dir)
}

// The active writer may continue to report throughout staging and approval.
// Only apply and rollback take its lifetime lock.
func changeReceiver(ctx context.Context, root string, s receiverSelection, rollback bool, prove func(context.Context, receiverProfile) error) (err error) {
	next, err := s.next(rollback)
	if err != nil {
		return err
	}
	lock, err := lockLite(root)
	if err != nil {
		return errReceiverBusy
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	current, err := receiverState(ctx, root)
	if err != nil || current != s {
		return errProfile
	}
	from, err := s.Active.load(ctx, root)
	if err != nil {
		return err
	}
	to, err := next.Active.load(ctx, root)
	if err != nil {
		return err
	}
	// A return to the explicitly selected, previously used profile may
	// restore its original private HTTP channel. Never infer a downgrade
	// from a failed TLS request or accept one while staging a new target.
	if !from.canMoveTo(to) && !(rollback && to.canMoveTo(from)) {
		return errInvalidMove
	}
	if err := prove(ctx, to); err != nil {
		return err
	}
	// Re-open the exact protected profile after the network round trip.
	saved, err := next.Active.load(ctx, root)
	if err != nil || saved != to {
		return errProfile
	}
	current, err = receiverState(ctx, root)
	if err != nil || current != s {
		return errProfile
	}
	return saveReceiverState(ctx, root, next)
}

func stageReceiver(ctx context.Context, root string, s receiverSelection, active receiverProfile, action string, args []string) error {
	if s.Pending.valid() {
		return errors.New("an application is already staged. Use apply or cancel first")
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errProfile
	}
	ref := receiverRef{Slot: hex.EncodeToString(nonce[:])}
	dir := ref.path(root)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return errProfile
	}
	c := active.writer
	stage := func(expected receiverProfile) error {
		candidate, err := loadReceiver(ctx, dir)
		if err != nil || candidate != expected {
			return errProfile
		}
		if !active.canMoveTo(candidate) {
			return errInvalidMove
		}
		if err := syncReceiverDir(dir); err != nil {
			return err
		}
		ref.ID = candidate.fingerprint()
		s.Pending = ref
		return saveReceiverState(ctx, root, s)
	}
	switch action {
	case "stage":
		target, err := parseJoin(args)
		if err != nil || active.paired() {
			return errRebindUsage
		}
		target.full = ingest.FullCollector(c.AgentID)
		lc := installedCollector(target.full)
		src, err := boundInstalledNode(ctx, lc, target.ip.Is6(), proofTailnet(c.Namespace.TailnetID))
		if err != nil || src.id != c.Namespace.LocalNodeID || src.tailnet != c.Namespace.TailnetID || target.ns.TailnetID != src.tailnet ||
			(target.ns.ServerNodeID == c.Namespace.ServerNodeID && target.ip == c.ServerIP && target.ns.ServerURL == c.Namespace.ServerURL) ||
			(c.Namespace.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS && target.ns.Channel != c.Namespace.Channel) {
			return errInvalidMove
		}
		if target.full {
			if _, err := readFullCore(ctx, lc, src.id); err != nil {
				return err
			}
		}
		if checkLiteDir(dir, true) != nil {
			return errProfile
		}
		writer, policy, err := prepareWriter(ctx, dir, lc, target, src, false)
		if err != nil {
			return err
		}
		// Save before enrollment. A lost response can be retried via
		// apply with the same identity and the original deadline.
		if err := stage(receiverProfile{writer: writer}); err != nil {
			return err
		}
		fmt.Println("Application staged for collector", writer.AgentID)
		state, err := requestCollector(ctx, policy, writer)
		if err != nil {
			return err
		}
		fmt.Println("Application", state)
	case "pair":
		opts, err := parseFieldOptions(args)
		if err != nil || !active.paired() {
			return errRebindUsage
		}
		if c.Namespace.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS && opts.domain == "" {
			return errInvalidMove
		}
		if err := pairReceiver(ctx, dir, opts, active, stage); err != nil {
			return err
		}
	default:
		return errRebindUsage
	}
	fmt.Println("Current receiver unchanged. Once approved and reachable, stop the collector and use apply.")
	return nil
}

func receiverCommand(parent context.Context, root string, args []string, full bool) (err error) {
	if len(args) < 1 || full && runtime.GOOS == "windows" && !windowsFullBuild || !full && windowsFullBuild ||
		!publicClientRoot(root) {
		return errRebindUsage
	}
	action := args[0]
	switch action {
	case "status", "apply", "cancel", "rollback":
		if len(args) != 1 {
			return errRebindUsage
		}
	case "stage":
		if _, err := parseJoin(args[1:]); err != nil {
			return errRebindUsage
		}
	case "pair":
		if _, err := parseFieldOptions(args[1:]); err != nil || full || runtime.GOOS != "windows" {
			return errRebindUsage
		}
	default:
		return errRebindUsage
	}
	if err := checkEnvironment(); err != nil {
		return err
	}
	if err := checkLiteDir(root, false); err != nil {
		return err
	}
	wait := 60 * time.Second
	if action == "pair" {
		wait = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	var lock *os.File
	if action != "status" {
		base, loadErr := loadReceiver(ctx, root)
		if loadErr != nil {
			return loadErr
		}
		if ingest.FullCollector(base.writer.AgentID) != full || action == "pair" && !base.paired() || action == "stage" && base.paired() {
			return errRebindUsage
		}
		lock, err = lockReceiverChange(root)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, lock.Close()) }()
	}
	s, err := receiverState(ctx, root)
	if err != nil {
		return err
	}
	legacy := s == (receiverSelection{})
	if legacy {
		base, err := loadReceiver(ctx, root)
		if err != nil {
			return err
		}
		s.Active = receiverRef{Slot: originalSlot, ID: base.fingerprint()}
	}
	active, err := s.Active.load(ctx, root)
	if err != nil || ingest.FullCollector(active.writer.AgentID) != full {
		return errProfile
	}
	switch action {
	case "status":
		fmt.Printf("active=%s original=%t paired=%t pending=%t rollback=%t\n", s.Active.ID[:12], s.Active.Slot == originalSlot, active.paired(), s.Pending.valid(), s.Previous.valid())
		if s.Pending.valid() {
			p, err := s.Pending.load(ctx, root)
			if err != nil {
				return err
			}
			fmt.Println("Staged collector", p.writer.AgentID)
		}
	case "stage", "pair":
		if legacy {
			if err := saveReceiverState(ctx, root, s); err != nil {
				return err
			}
			if err := syncReceiverDir(root); err != nil {
				return err
			}
		}
		return stageReceiver(ctx, root, s, active, action, args[1:])
	case "cancel":
		if !s.Pending.valid() {
			return errRebindUsage
		}
		s.Pending = receiverRef{}
		if err := saveReceiverState(ctx, root, s); err != nil {
			return err
		}
		fmt.Println("Selection canceled. Check the new dashboard to deny or revoke any unused grant.")
	case "apply", "rollback":
		if err := changeReceiver(ctx, root, s, action == "rollback", proveReceiver); err != nil {
			return err
		}
		fmt.Println("Receiver registration confirmed. Start the collector using the original directory and check the first new sample.")
	}
	return nil
}
