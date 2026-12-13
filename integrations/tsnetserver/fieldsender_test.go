package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func senderConsole(out *bytes.Buffer, lines ...string) fieldConsole {
	in := make(chan string, len(lines))
	for _, line := range lines {
		in <- line
	}
	close(in)
	return fieldConsole{in: in, out: out}
}

func TestFieldSenderPairExchange(t *testing.T) {
	src := liveNode{id: "test-client", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.2")}
	dst := liveNode{id: "test-server", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.3")}
	request, finish, err := startFieldPair(src, "")
	if err != nil {
		t.Fatal(err)
	}
	response, host, err := acceptFieldPair(request, dst)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	tty := senderConsole(&out, response, host.fingerprint, host.restartCode)
	client, err := tty.pair(t.Context(), request, finish)
	if err != nil || client.src != src || client.dst != dst || client.ns.Key() != host.ns.Key() ||
		client.writer != host.writer || client.reader != host.reader || client.agentID != host.agentID {
		t.Fatal("paired identities or credentials differ")
	}
	if err := tty.confirmRestart(t.Context(), client.restartCode); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), host.writer) || strings.Contains(out.String(), host.reader) {
		t.Fatal("credential appeared in terminal output")
	}
}

func TestFieldSenderConfirmation(t *testing.T) {
	p := fieldPair{fingerprint: "6123abcd", restartCode: "b987f654", writer: "fake-writer", reader: "fake-reader"}
	finish := func(line string) (fieldPair, error) {
		if line != "TO1L.sample" {
			return fieldPair{}, errors.New("private-error")
		}
		return p, nil
	}
	for _, tc := range []struct {
		name              string
		lines             []string
		pairOK, restartOK bool
	}{
		{"success", []string{"TO1L.sample", p.fingerprint, p.restartCode}, true, true},
		{"EOF", nil, false, false},
		{"other role", []string{"TO1W.invalid", p.fingerprint}, false, false},
		{"bad response", []string{"TO1L.invalid", p.fingerprint}, false, false},
		{"no fingerprint", []string{"TO1L.sample", ""}, false, false},
		{"wrong fingerprint", []string{"TO1L.sample", p.restartCode}, false, false},
		{"missing restart", []string{"TO1L.sample", p.fingerprint}, true, false},
		{"wrong restart", []string{"TO1L.sample", p.fingerprint, p.fingerprint}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			tty := senderConsole(&out, tc.lines...)
			got, err := tty.pair(t.Context(), "TO1W.request", finish)
			if (err == nil) != tc.pairOK || (!tc.pairOK && (got.writer != "" || got.reader != "")) {
				t.Fatal("incorrect pairing decision or credential exposure")
			}
			if err == nil {
				err = tty.confirmRestart(t.Context(), got.restartCode)
				if (err == nil) != tc.restartOK {
					t.Fatal("incorrect restart confirmation")
				}
			}
			if !strings.Contains(out.String(), "\nTO1W.request\n") {
				t.Fatal("request not on a separate line")
			}
			for _, hidden := range []string{"private-error", "TO1L.sample", p.fingerprint, p.restartCode, p.writer, p.reader} {
				if strings.Contains(out.String(), hidden) || (err != nil && strings.Contains(err.Error(), hidden)) {
					t.Fatal("operator input or secrets leaked")
				}
			}
		})
	}
}

func TestFieldSenderCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	tty := fieldConsole{in: make(chan string), out: &out}
	if err := tty.confirmRestart(ctx, "1234abcd"); !errors.Is(err, context.Canceled) || out.Len() != 0 {
		t.Fatal("terminal ignored cancellation")
	}
}

func TestWaitFieldPeer(t *testing.T) {
	dst := liveNode{id: "test-server", ip: netip.MustParseAddr("100.64.0.3")}
	var calls int
	policy := sdk.DialPolicyConfig{
		ExpectedServerNodeID: dst.id,
		VerifyTailnetPeer: func(ctx context.Context, ip netip.Addr, id string) error {
			calls++
			if _, ok := ctx.Deadline(); !ok || ip != dst.ip || id != dst.id {
				t.Fatal("missing timeout or incorrect target")
			}
			return nil
		},
	}
	if err := waitFieldPeer(t.Context(), policy, dst); err != nil || calls != 1 {
		t.Fatal("valid peer rejected")
	}
	other := dst
	other.id = "other"
	if err := waitFieldPeer(t.Context(), policy, other); !errors.Is(err, sdk.ErrPeerVerificationFailed) || calls != 1 {
		t.Fatal("accepted unexpected peer")
	}
	ctx, cancel := context.WithCancel(t.Context())
	policy.VerifyTailnetPeer = func(context.Context, netip.Addr, string) error {
		cancel()
		return errors.New("private-error")
	}
	if err := waitFieldPeer(ctx, policy, dst); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "private-error") {
		t.Fatal("cancellation should stop peer validation")
	}
}
