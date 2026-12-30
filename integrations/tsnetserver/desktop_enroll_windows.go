//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

var (
	errDesktopLock  = errors.New("Full desktop profile in use")
	errDesktopStore = errors.New("Full desktop storage unavailable")
)

// Resolve the literal address through the verified local service, never a
// resolver, proxy or a server-supplied peer ID. The ordinary pinned dialer
// subsequently checks both nodes and the service proof on every connection.
func desktopDestination(ctx context.Context, lc localIdentity, src liveNode, input windowsfull.MonitorTarget) (joinTarget, error) {
	if !input.Valid() || src.ip == input.IP || src.ip.BitLen() != input.IP.BitLen() {
		return joinTarget{}, errIdentity
	}
	v := verifier{client: lc, serverIP: src.ip, ns: protocol.NamespaceBinding{
		ServerNodeID: src.id, TailnetID: src.tailnet,
	}}
	id, err := v.whoIs(ctx, netip.AddrPortFrom(input.IP, fieldPort).String())
	if err != nil || input.Receiver != [32]byte{} && windowsfull.ReceiverPin(src.tailnet, src.id, id, input.IP) != input.Receiver {
		return joinTarget{}, errIdentity
	}
	args := []string{input.IP.String(), id, src.tailnet}
	if input.Domain != "" {
		args = append(args, "--https", input.Domain)
	}
	target, err := parseJoin(args)
	if err != nil {
		return joinTarget{}, errIdentity
	}
	target.full = true
	return target, nil
}

func desktopWriter(ctx context.Context, store desktopStore, lc *local.Client, instance windowsfull.Installation, hello windowsfull.MonitorHello, input windowsfull.MonitorTarget, notify func(string), samples chan<- lite.EchoSample) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if input.Discover || input.Receiver != [32]byte{} && !input.Valid() {
		return errProfile
	}
	startup := input.Startup
	if startup != (windowsfull.MonitorStartup{}) {
		if !input.Valid() || samples != nil {
			return errProfile
		}
		if startup.Mode != windowsfull.StartupResume {
			return desktopPreference(ctx, store, instance, hello, startup, notify)
		}
		input.Startup = windowsfull.MonitorStartup{}
	}
	focus, second := input.Focus, input.SecondFocus
	if input.EchoResults != (samples != nil) || input.EchoResults && focus == "" ||
		(focus != "" || second != "") && !input.Valid() {
		return errProfile
	}
	input.Focus, input.SecondFocus, input.EchoResults = "", "", false
	configure := input != (windowsfull.MonitorTarget{})
	if focus != "" && configure {
		return errProfile
	}
	if !configure {
		_, a := os.Lstat(store.base)
		_, b := os.Lstat(store.legacy)
		if errors.Is(a, os.ErrNotExist) && errors.Is(b, os.ErrNotExist) {
			notify("no-profile")
			return errProfile
		}
	}
	if checkLiteDir(store.base, startup.Mode == 0) != nil {
		return errDesktopStore
	}
	// Also serialize changing the selected destination across desktop
	// windows. The writer lock below continues to exclude the CLI.
	owner, err := lockLite(store.base)
	if err != nil {
		return errDesktopLock
	}
	defer func() {
		if closeErr := owner.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	check, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// Report the identifier once and only for a confirmed pending response.
	withApplication := func(agent string) func(string) {
		sent := false
		return func(message string) {
			if !sent && message == "pending" {
				notify("application/" + agent)
				sent = true
			}
			notify(message)
		}
	}
	var choice desktopChoice
	var saved liteCredential
	ipv6 := input.IP.Is6()
	if !configure {
		choice, err = store.current(check)
		if err != nil {
			return errDesktopStore
		}
		if choice.key == "" {
			if _, err := os.Lstat(choice.root); errors.Is(err, os.ErrNotExist) {
				notify("no-profile")
				return errProfile
			}
		}
		saved, err = monitorProfile(check, choice.root)
		if err != nil || choice.key != "" && choice.key != credentialKey(saved) {
			return errDesktopStore
		}
		ipv6 = saved.LocalIP.Is6()
	}
	src, err := installedNode(check, lc, ipv6)
	binding, ok := instance.MonitorBinding(src.id)
	if err != nil || !ok || hello != binding {
		return errIdentity
	}
	if _, err := readFullCore(check, lc, src.id); err != nil {
		return errIdentity
	}
	if !configure {
		if !saved.matches(src) {
			return errIdentity
		}
		if startup.Mode == windowsfull.StartupResume {
			cancel()
			return resumeDesktop(ctx, store, lc, choice, saved, startup, withApplication(saved.AgentID))
		}
		// The approved destination is known only to the protected child.
		// Do not disclose its ID to the UI or lose passive reporting if
		// the user happened to pick that device in the native menu.
		selection := desktopFocus(focus, second, saved, notify, samples)
		cancel()
		return runWriter(ctx, choice.root, lc, saved, "", false, withApplication(saved.AgentID), selection)
	}
	if input.Receiver != [32]byte{} {
		// A foreground first-use choice cannot displace a writer that
		// appeared while the user was reviewing the device list.
		if selected, inspectErr := store.hasDestination(check); inspectErr != nil {
			return inspectErr
		} else if selected {
			return errTargetChanged
		}
	}
	target, err := desktopDestination(check, lc, src, input)
	if err != nil {
		return err
	}
	choice, err = store.choice(check, desktopKey(target, src), input.Renew)
	if err != nil || checkLiteDir(choice.root, true) != nil {
		return errDesktopStore
	}
	lock, err := lockLite(choice.root)
	if err != nil {
		return errDesktopLock
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	exists, err := writerDirectory(choice.root)
	if err != nil || input.Renew && exists {
		return errDesktopStore
	}
	c, policy, err := prepareWriter(check, choice.root, lc, target, src, exists)
	cancel()
	if err != nil {
		if errors.Is(err, errProfile) {
			return errDesktopStore
		}
		return err
	}
	// Keep the same writer lock until streaming ends. An explicit enrollment
	// cannot fall back to offline sampling, even if an older outbox exists.
	const interval = 15 * time.Second
	request := desktopApproval(verifiedApplication(store, choice, func(poll context.Context) (string, error) {
		return requestCollector(poll, policy, c)
	}, func(poll context.Context) error {
		return confirmReceiver(poll, policy, c)
	}), notify, interval)
	return enrollAndStream(ctx, c.AgentID, request, func(save context.Context) error {
		return store.stageApplication(save, choice)
	}, func(live context.Context) error {
		return streamWriter(live, choice.root, lc, c, policy, "", "", false, notify, echoTarget{})
	}, withApplication(c.AgentID), interval)
}

// Approval and private registration must both succeed before changing
// current. Do not tell the UI "active" on a rejected or lost registration.
func verifiedApplication(store desktopStore, choice desktopChoice, request func(context.Context) (string, error), register func(context.Context) error) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		state, err := request(ctx)
		if err != nil || state != "active" {
			return state, err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := register(ctx); err != nil {
			return "", errJoin
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err := store.remember(ctx, choice); err != nil {
			return "", errDesktopStore
		}
		return state, nil
	}
}

func desktopFocus(first, second string, c liteCredential, notify func(string), samples chan<- lite.EchoSample) echoTarget {
	// An excluded peer invalidates the entire pair. Do not silently start
	// a different subset, or fall through to a new enrollment.
	if eligibleDesktopFocus(first, c, notify) == "" || (second != "" && eligibleDesktopFocus(second, c, notify) == "") {
		return echoTarget{}
	}
	return echoTarget{peer: first, second: second, samples: samples}
}

func eligibleDesktopFocus(focus string, c liteCredential, notify func(string)) string {
	if focus != "" && (focus == c.Namespace.ServerNodeID || focus == c.Namespace.LocalNodeID) {
		notify("probe-excluded")
		return ""
	}
	return focus
}

// Only after a verified pending response, retry a lost poll for the same
// writer under the original deadline. Each request repeats all peer proofs.
// Never start a queue, re-key, extend the deadline, or infer a decision.
func desktopApproval(request func(context.Context) (string, error), notify func(string), interval time.Duration) func(context.Context) (string, error) {
	pending := false
	return func(ctx context.Context) (string, error) {
		for ctx.Err() == nil {
			state, err := request(ctx)
			// Match only the two transport results emitted by this poll. A
			// joined identity, storage or rejection error must stop enrollment,
			// even when it also wraps a temporary loss.
			temporary, _ := err.(*enroll.Temporary)
			if !pending || state != "" || (err != errJoin && temporary == nil) {
				pending = state == "pending" && err == nil
				return state, err
			}
			wait := interval
			if temporary != nil {
				wait = max(wait, temporary.After)
			}
			notify("approval-retry")
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(wait):
			}
		}
		return "", ctx.Err()
	}
}

func enrollAndStream(ctx context.Context, agent string, request func(context.Context) (string, error), remember func(context.Context) error, stream func(context.Context) error, notify func(string), interval time.Duration) error {
	stored := false
	poll := func(c context.Context) (string, error) {
		state, err := request(c)
		if err != nil || state != "pending" && state != "active" {
			return state, err
		}
		if !stored {
			if c.Err() != nil {
				return "", c.Err()
			}
			if err := remember(c); err != nil {
				return "", errDesktopStore
			}
			stored = true
		}
		return state, nil
	}
	if err := waitForWriter(ctx, poll, agent, false, notify, interval); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return stream(ctx)
}
