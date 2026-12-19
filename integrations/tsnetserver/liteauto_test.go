package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestLiteAutoArguments(t *testing.T) {
	root, plugin := t.TempDir(), t.TempDir()
	digest := strings.Repeat("a", 64)
	valid := []string{root, plugin, "42", "test server", digest}
	if !validLiteAuto(valid) {
		t.Fatal("valid lite-auto arguments rejected")
	}
	for _, args := range [][]string{
		nil, valid[:4], append(valid, "--https", "observer.example.test"),
		{"relative", plugin, "42", "server", digest}, {root, "relative", "42", "server", digest},
		{root, plugin + "/..", "42", "server", digest}, {root, plugin, "42", "test\tserver", digest},
		{root, plugin, "42", `test"server`, digest},
		{root, plugin, "042", "server", digest}, {root, plugin, "42", " ", digest},
		{root, plugin, "42", "test\nserver", digest}, {root, plugin, "42", "server", digest[:63]},
		{root, plugin, "42", "server", strings.ToUpper(digest)},
		{root, plugin, "42", "server", "/tmp/remote", digest},
	} {
		if validLiteAuto(args) {
			t.Fatal("accepted invalid lite-auto arguments")
		}
		if err := run(t.Context(), append([]string{"lite-auto"}, args...)); err == nil ||
			!strings.HasPrefix(err.Error(), "usage: lite-auto ") || strings.Contains(err.Error(), digest) {
			t.Fatal("invalid invocation was not rejected cleanly")
		}
	}
}

func TestServiceBridgeExchange(t *testing.T) {
	src := liveNode{"client", "tn", netip.MustParseAddr("100.64.0.2")}
	dst := liveNode{"server", "tn", netip.MustParseAddr("100.64.0.3")}
	for _, tc := range []struct {
		name                           string
		wantSave, wantReceipt, success bool
	}{
		{"fresh", true, true, true},
		{"resume", true, true, true},
		{"reflected proof", false, false, false},
		{"transient response", false, false, false},
		{"cancel before save", false, false, false},
		{"reject save", true, false, false},
		{"cancel after save", true, false, false},
		{"broken receipt pipe", true, true, false},
		{"remote failure", true, true, false},
		{"missing receipt", true, true, false},
		{"extra output", true, true, false},
		{"adapter exit failed", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events := bytes.NewBufferString("READY\n")
			var host fieldPair
			var response string
			var sent, approvals, saves int
			in := bridgeTestWriter(func(line string) error {
				sent++
				switch sent {
				case 1:
					req, ok := strings.CutSuffix(line, "\n")
					hello, err := servicePairing.validate(req)
					if !ok || err != nil || hello.node != src || hello.domain != "" {
						t.Fatal("invalid service request")
					}
					response, host, err = servicePairing.accept(req, dst)
					if err != nil {
						t.Fatal("simulated host rejected service request")
					}
					if tc.name != "resume" {
						events.WriteString("LOGIN " + bridgeTestURL + "\n")
					}
					proof := serviceProof(host, "server")
					if tc.name == "reflected proof" {
						proof = serviceProof(host, "client")
					}
					if tc.name == "transient response" {
						response = linuxPrefix + strings.TrimPrefix(response, servicePairing.response)
					}
					events.WriteString("PAIR " + response + " " + proof + "\n")
				case 2:
					if saves != 1 || !tc.wantReceipt || line != "TOP1OK."+serviceProof(host, "client")+"\n" {
						t.Fatal("wrong or premature service receipt")
					}
					switch tc.name {
					case "broken receipt pipe":
						return errors.New("private-example")
					case "remote failure":
						events.WriteString("FAIL private-example\n")
					case "missing receipt":
					case "extra output":
						events.WriteString("DONE\nprivate-example\n")
					default:
						events.WriteString("DONE\n")
					}
				default:
					t.Fatal("unexpected outgoing command")
				}
				return nil
			})
			approve := func(link string) error {
				approvals++
				if link != bridgeTestURL {
					t.Fatal("unexpected approval destination")
				}
				if tc.name == "cancel before save" {
					cancel()
				}
				return nil
			}
			save := func(got fieldPair) error {
				saves++
				if got != host {
					t.Fatal("service credentials differ")
				}
				switch tc.name {
				case "reject save":
					return errProfile
				case "cancel after save":
					cancel()
				}
				return nil
			}
			err := pairLiteAuto(ctx, src, approve, save, func(exchange func(fieldBridge) error) error {
				if err := exchange(newFieldBridge(in, events)); err != nil {
					return err
				}
				if tc.name == "adapter exit failed" {
					return errors.New("unclean adapter exit")
				}
				return nil
			})
			partial := tc.wantSave && tc.name != "reject save" && !tc.success
			if (err == nil) != tc.success || errors.Is(err, errPairIncomplete) != partial ||
				saves > 1 || (saves == 1) != tc.wantSave || (sent == 2) != tc.wantReceipt ||
				approvals > 1 || (approvals == 0) != (tc.name == "resume") {
				t.Fatal("incorrect completion, recovery, approval or save behavior")
			}
			if err != nil {
				for _, value := range []string{"private-example", response, bridgeTestURL, host.reader, host.writer, serviceProof(host, "client")} {
					if strings.Contains(err.Error(), value) {
						t.Fatal("private service data escaped")
					}
				}
			}
		})
	}
}

func TestServiceBridgeRejectsFrames(t *testing.T) {
	src := liveNode{"client", "tn", netip.MustParseAddr("100.64.0.2")}
	for _, frame := range []string{
		"FAIL denied", "FAIL private-example", "READY\nREADY", "READY\nDONE", "READY\nPAIR private-example",
		"READY\nLOGIN https://login.tailscale.com.example.invalid/a/private-example",
		"READY\nLOGIN " + bridgeTestURL + "?next=private-example",
		"READY\nLOGIN " + bridgeTestURL + "\nLOGIN " + bridgeTestURL,
		"READY\n" + strings.Repeat("private-example", 300),
	} {
		var out bytes.Buffer
		approved := 0
		err := pairLiteAuto(t.Context(), src, func(url string) error {
			approved++
			if url != bridgeTestURL || approved > 1 {
				t.Fatal("untrusted or repeated login reached browser callback")
			}
			return nil
		}, func(fieldPair) error {
			t.Fatal("invalid pairing reached profile writer")
			return nil
		}, func(exchange func(fieldBridge) error) error {
			return exchange(newFieldBridge(&out, strings.NewReader(frame+"\n")))
		})
		if err == nil || errors.Is(err, errPairIncomplete) || strings.Contains(err.Error(), "private-example") ||
			strings.Contains(err.Error(), bridgeTestURL) || strings.Contains(out.String(), "TOP1OK.") ||
			(!strings.HasPrefix(frame, "READY\n") && out.Len() != 0) {
			t.Fatal("unexpected frame accepted or disclosed")
		}
	}
}
