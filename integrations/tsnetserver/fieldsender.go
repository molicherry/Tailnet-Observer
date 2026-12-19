package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

type fieldConsole struct {
	in  <-chan string
	out io.Writer
}

func (t fieldConsole) prompt(ctx context.Context, message string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintln(t.out, message); err != nil {
		return "", errors.New("cannot write to the test terminal")
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case line, ok := <-t.in:
		if !ok || line == "" {
			return "", errors.New("empty or invalid terminal input")
		}
		return line, ctx.Err()
	}
}

func (t fieldConsole) pair(ctx context.Context, request string, finish func(string) (fieldPair, error)) (fieldPair, error) {
	response, err := t.prompt(ctx, "Copy the next line to the Linux field-host terminal.\n"+request+
		"\nPaste the TO1L. response from the trusted Linux terminal:")
	if err != nil {
		return fieldPair{}, err
	}
	if !strings.HasPrefix(response, linuxPrefix) {
		return fieldPair{}, errors.New("expected a Linux pairing response")
	}
	p, err := finish(response)
	if err != nil {
		return fieldPair{}, errors.New("Linux response does not match this pairing request")
	}
	fingerprint, err := t.prompt(ctx, "Enter the 8-character fingerprint shown on Linux:")
	if err != nil {
		return fieldPair{}, err
	}
	if len(fingerprint) != 8 || fingerprint != p.fingerprint {
		return fieldPair{}, errors.New("fingerprint mismatch; no snapshot sent")
	}
	return p, nil
}

func (t fieldConsole) confirmRestart(ctx context.Context, expected string) error {
	code, err := t.prompt(ctx, "Registration, ACK, snapshot readback, authorization and replay checks passed.\n"+
		"Type restart on Linux, then enter the 8-character restart code here:")
	if err != nil {
		return err
	}
	if len(code) != 8 || code != expected {
		return errors.New("restart code mismatch; recovery not verified")
	}
	return nil
}

func fieldSender(parent context.Context, opts fieldOptions) error {
	fmt.Println(opts.summary())
	if runtime.GOOS != "windows" {
		return errors.New("field-send requires the installed Windows Tailscale client")
	}
	if err := checkEnvironment(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	in, err := fieldInput(ctx)
	if err != nil {
		return err
	}
	t := fieldConsole{in: in, out: os.Stdout}
	lc := new(local.Client)
	src, err := installedNode(ctx, lc, opts.ipv6)
	if err != nil {
		return err
	}
	request, finish, err := startFieldPair(src, opts.domain)
	if err != nil {
		return errors.New("cannot start test pairing")
	}
	p, err := t.pair(ctx, request, finish)
	if err != nil {
		return err
	}
	if err := runPairedField(ctx, lc, src, p, t.out, t.confirmRestart); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(t.out, "New connection, stored snapshot and replay verified.\nPASS\nType quit on Linux to log out the test node and clean up."); err != nil {
		return errors.New("cannot display test result")
	}
	return nil
}

// Both operator-driven and supervised checks run exactly the same data path.
func runPairedField(ctx context.Context, lc *local.Client, src liveNode, p fieldPair, out io.Writer,
	confirmRestart func(context.Context, string) error) error {
	if src != p.src || src.tailnet != p.dst.tailnet || src.id != p.ns.LocalNodeID ||
		src.tailnet != p.ns.TailnetID || p.dst.id != p.ns.ServerNodeID {
		return errors.New("pairing does not match the expected nodes and Tailnet")
	}
	policy, err := livePolicy(lc, p.ns, src.ip, p.dst.ip)
	if err != nil {
		return errors.New("cannot establish a dedicated client policy")
	}
	recheck := func(c context.Context) error {
		current, err := installedNode(c, lc, src.ip.Is6())
		if err != nil || current != src {
			return errors.New("Windows client identity or adapter changed")
		}
		return waitFieldPeer(c, policy, p.dst)
	}
	if err := recheck(ctx); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "Linux test node verified; checking Lite registration and upload."); err != nil {
		return errors.New("cannot display test progress")
	}
	var restartErr error
	restart := func(c context.Context) error {
		restartErr = confirmRestart(c, p.restartCode)
		if restartErr == nil {
			restartErr = recheck(c)
		}
		return restartErr
	}
	if err := checkRoundTrip(ctx, policy, p.ns, p.agentID, p.writer, p.reader, restart); err != nil {
		if restartErr != nil {
			return restartErr
		}
		return err
	}
	return nil
}

// Allow time for the newly approved Linux node to appear in the local
// network map. This waits on the installed client's LocalAPI only.
func waitFieldPeer(parent context.Context, policy sdk.DialPolicyConfig, dst liveNode) error {
	if policy.VerifyTailnetPeer == nil || dst.id == "" || policy.ExpectedServerNodeID != dst.id {
		return sdk.ErrPeerVerificationFailed
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		if policy.VerifyTailnetPeer(ctx, dst.ip, dst.id) == nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	return errors.New("cannot confirm Linux test node; check device approval and Tailnet visibility")
}
