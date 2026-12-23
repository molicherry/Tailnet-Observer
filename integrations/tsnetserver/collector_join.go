//go:build windows || linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

var (
	errJoin          = errors.New("cannot confirm the private collector service or enrollment response")
	errDenied        = errors.New("collector request rejected or expired. Check the request on the paired administrator device")
	errTargetChanged = errors.New("collector profile belongs to a different device or server. Use a new private directory")
)

// Only the additional Linux writer can use the server's own stable Tailnet
// check to complete missing information in an older installed LocalAPI.
func proofTailnet(expected string) string {
	if runtime.GOOS == "linux" {
		return expected
	}
	return ""
}

func collectorPolicy(lc *local.Client, c liteCredential) (sdk.DialPolicyConfig, error) {
	if !validWriter(c) {
		return sdk.DialPolicyConfig{}, errProfile
	}
	base, err := livePolicy(lc, c.Namespace, c.LocalIP, c.ServerIP)
	if err != nil {
		return sdk.DialPolicyConfig{}, errProfile
	}
	required := proofTailnet(c.Namespace.TailnetID)
	pin, ok := base.TailnetDialer.(*pinnedDialer)
	if !ok {
		return sdk.DialPolicyConfig{}, errProfile
	}
	pin.requireServerProof = required != ""
	c.Token = ""
	check := base.VerifyTailnetPeer
	base.VerifyTailnetPeer = func(ctx context.Context, ip netip.Addr, id string) error {
		current, err := boundInstalledNode(ctx, lc, c.LocalIP.Is6(), required)
		if err != nil || !c.matches(current) {
			return sdk.ErrPeerVerificationFailed
		}
		return check(ctx, ip, id)
	}
	// Only an anonymous challenge uses base. The SDK invokes the outer
	// verification callback before every new credential-bearing connection,
	// including replay after a restart. Never recurse into our own callback.
	return withProof(base, c), nil
}

func withProof(base sdk.DialPolicyConfig, c liteCredential) sdk.DialPolicyConfig {
	policy := base
	c.Token = ""
	policy.VerifyTailnetPeer = func(ctx context.Context, ip netip.Addr, id string) error {
		if ip != c.ServerIP || id != c.Namespace.ServerNodeID || base.VerifyTailnetPeer == nil {
			return sdk.ErrPeerVerificationFailed
		}
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return sdk.ErrPeerVerificationFailed
		}
		challenge := hex.EncodeToString(nonce[:])
		var reply struct {
			Proof string `json:"proof"`
		}
		full := ingest.FullCollector(c.AgentID)
		if err := postCollector(ctx, base, "verify", "", challenge, &reply, full); err != nil {
			return err
		}
		if reply.Proof != ingest.WriterProof(c.Namespace, c.Namespace.LocalNodeID, challenge, full) {
			return sdk.ErrPeerVerificationFailed
		}
		return base.VerifyTailnetPeer(ctx, ip, id)
	}
	return policy
}

func postCollector(ctx context.Context, policy sdk.DialPolicyConfig, action, token, value string, out any, full bool) error {
	if !fieldHostSHA.MatchString(value) || !(action == "verify" && token == "" || action == "request" && fieldHostSHA.MatchString(token)) {
		return errProfile
	}
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		return errJoin
	}
	defer client.CloseIdleConnections()
	data, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		return errJoin
	}
	prefix := collectorRoute
	if full {
		prefix += "/full"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath(prefix, action).String(), bytes.NewReader(data))
	if err != nil {
		return errJoin
	}
	req.Header.Set("Content-Type", "application/json")
	if action == "request" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		// Preserve temporary failure of the separate, anonymous request. An
		// existing outbox may still buffer locally while the server is down.
		if errors.Is(err, errJoin) {
			return errJoin
		}
		if errors.Is(err, errDenied) {
			return errDenied
		}
		if errors.Is(err, sdk.ErrPeerVerificationFailed) {
			return errIdentity
		}
		return errJoin
	}
	const limit = 1024
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.Body.Close() != nil || err != nil || len(raw) > limit {
		return errJoin
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict:
		return errDenied
	case http.StatusOK:
	default:
		return errJoin
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if resp.Header.Get("Content-Type") != "application/json" || dec.Decode(out) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return errJoin
	}
	return nil
}

func requestCollector(ctx context.Context, policy sdk.DialPolicyConfig, c liteCredential) (string, error) {
	if !validWriter(c) {
		return "", errProfile
	}
	var reply struct {
		Agent string `json:"agent_id"`
		State string `json:"state"`
	}
	if err := postCollector(ctx, policy, "request", c.Token, c.Namespace.Key(), &reply, ingest.FullCollector(c.AgentID)); err != nil {
		return "", err
	}
	if reply.Agent != c.AgentID || (reply.State != "pending" && reply.State != "active") {
		return "", errJoin
	}
	return reply.State, nil
}

func joinLite(parent context.Context, root string, args []string) (err error) {
	return joinWriter(parent, root, args, false)
}

func joinWriter(parent context.Context, root string, args []string, full bool) (err error) {
	if !publicClientRoot(root) {
		return errProfile
	}
	target, err := parseJoin(args)
	if err != nil {
		if full {
			return errors.New("expected full-join ABSOLUTE_DIR SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]")
		}
		return errors.New("expected lite-join ABSOLUTE_DIR SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]")
	}
	target.full = full
	if err := checkEnvironment(); err != nil {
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
	if err := originalReceiver(parent, root); err != nil {
		return err
	}
	exists, err := writerDirectory(root)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	lc := installedCollector(full)
	src, err := boundInstalledNode(ctx, lc, target.ip.Is6(), proofTailnet(target.ns.TailnetID))
	if err != nil {
		return err
	}
	if full {
		if _, err := readFullCore(ctx, lc, src.id); err != nil {
			return err
		}
	}
	c, policy, err := prepareWriter(ctx, root, lc, target, src, exists)
	if err != nil {
		return err
	}
	state, err := requestCollector(ctx, policy, c)
	if err != nil {
		return err
	}
	fmt.Println("Collector", c.AgentID, state)
	if state == "pending" {
		fmt.Println("Match this ID and device on the paired dashboard, then approve within 10 minutes.")
	}
	if full {
		fmt.Println("Start full-run with this directory. It waits for approval before the first sample.")
	} else {
		fmt.Println("Start lite-run with this directory. It waits for approval before the first sample.")
	}
	return nil
}

// Both the CLI and desktop hold the profile lock while binding the writer.
// Never persist a new credential before the anonymous private proof.
func prepareWriter(ctx context.Context, root string, lc *local.Client, target joinTarget, src liveNode, exists bool) (liteCredential, sdk.DialPolicyConfig, error) {
	var c liteCredential
	var err error
	if exists {
		c, err = loadWriter(ctx, root)
		if err != nil {
			return liteCredential{}, sdk.DialPolicyConfig{}, err
		}
		expected, err := target.writer(src, c.Token)
		if err != nil || expected != c {
			return liteCredential{}, sdk.DialPolicyConfig{}, errTargetChanged
		}
	} else {
		c, err = newWriter(target, src)
		if err != nil {
			return liteCredential{}, sdk.DialPolicyConfig{}, err
		}
	}
	policy, err := collectorPolicy(lc, c)
	if err != nil {
		return liteCredential{}, sdk.DialPolicyConfig{}, err
	}
	if !exists {
		// A typo or wrong server must not claim this directory. Commit the
		// credential only after proof, but before any enrollment side effect.
		if err := policy.VerifyTailnetPeer(ctx, c.ServerIP, c.Namespace.ServerNodeID); err != nil {
			return liteCredential{}, sdk.DialPolicyConfig{}, errors.Join(errIdentity, err)
		}
		if err := saveWriter(ctx, root, c); err != nil {
			return liteCredential{}, sdk.DialPolicyConfig{}, err
		}
	}
	return c, policy, nil
}

func additionalLite(ctx context.Context, root, command string, browserDNS bool) (handled bool, err error) {
	return additionalLiteWithFallback(ctx, root, command, browserDNS, "")
}

func additionalLiteWithFallback(ctx context.Context, root, command string, browserDNS bool, fallback string) (handled bool, err error) {
	return startAdditional(ctx, root, command, browserDNS, fallback, "")
}

func startAdditional(ctx context.Context, root, command string, browserDNS bool, fallback, focus string) (handled bool, err error) {
	if err := checkLiteDir(root, false); err != nil {
		return true, err
	}
	if _, err := os.Lstat(filepath.Join(root, writerFile)); errors.Is(err, os.ErrNotExist) && runtime.GOOS == "windows" {
		return false, nil
	}
	if exists, err := writerDirectory(root); err != nil || !exists {
		return true, errProfile
	}
	c, err := loadWriter(ctx, root)
	if err != nil {
		return true, err
	}
	if ingest.FullCollector(c.AgentID) != (command == "full-run" || command == "full-check") || (ingest.FullCollector(c.AgentID) && fallback != "") {
		return true, errProfile
	}
	if command == "full-check" {
		fmt.Println("Local writer-only Full profile verified. Network access was not tested.")
		return true, nil
	}
	if command == "lite-check" {
		fmt.Println("Local writer-only Lite profile verified. Network access was not tested.")
		return true, nil
	}
	if command == "doctor" {
		policy, err := collectorPolicy(new(local.Client), c)
		if err != nil {
			return true, err
		}
		return true, doctor(ctx, policy, true, browserDNS, os.Stdout)
	}
	if command != "lite-run" && command != "full-run" && command != "lite-core-run" {
		return true, errProfile
	}
	return true, runWriter(ctx, root, installedCollector(command == "full-run"), c, fallback, command == "lite-core-run", nil, echoTarget{peer: focus})
}

// The desktop child uses the very same lock, private proof and approval
// loop as the console. Its output is restricted to status events.
func runWriter(ctx context.Context, root string, lc *local.Client, c liteCredential, fallback string, match bool, notify func(string), target echoTarget) (err error) {
	if !target.valid(c, match, fallback, windowsFullBuild && notify != nil) {
		return errProfile
	}
	if notify != nil && (!windowsFullBuild || !ingest.FullCollector(c.AgentID) || fallback != "" || match) {
		return errProfile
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
	policy, err := collectorPolicy(lc, c)
	if err != nil {
		return err
	}
	// Only an already-started, namespace-bound outbox may resume offline.
	// A new writer must observe approval before creating its queue.
	_, statErr := os.Lstat(filepath.Join(root, "pending.sqlite"))
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return errProfile
	}
	if err := awaitWriter(ctx, policy, c, statErr == nil, notify); err != nil {
		return err
	}
	return streamWriter(ctx, root, lc, c, policy, proofTailnet(c.Namespace.TailnetID), fallback, match, notify, target)
}

func awaitWriter(parent context.Context, policy sdk.DialPolicyConfig, c liteCredential, resuming bool, notify func(string)) error {
	return waitForWriter(parent, func(ctx context.Context) (string, error) {
		return requestCollector(ctx, policy, c)
	}, c.AgentID, resuming, notify, 15*time.Second)
}

func waitForWriter(parent context.Context, request func(context.Context) (string, error), agent string, resuming bool, notify func(string), interval time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	for {
		state, err := request(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if resuming && errors.Is(err, errJoin) && ctx.Err() == nil {
				if notify != nil {
					notify("buffering")
				} else {
					fmt.Println("Collector service unavailable. Resuming local buffering with pinned delivery.")
				}
				return nil
			}
			return err
		}
		if state == "active" {
			if notify != nil {
				notify("active")
			}
			return nil
		}
		if state != "pending" {
			return errJoin
		}
		// A live pending decision overrides any earlier offline resume
		// permission. Never sample during a subsequent lost poll.
		resuming = false
		if notify != nil {
			notify("pending")
		} else {
			fmt.Println("Waiting for approval of collector", agent)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}
