package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestValidAutoTarget(t *testing.T) {
	const prefix = "0123456789ab"
	digest := prefix + strings.Repeat("c", 52)
	for _, arch := range []string{"amd64", "arm64"} {
		file := "/tmp/observer-check-linux-" + arch + "-" + prefix
		if !validAutoTarget([]string{"1", "test host", file, digest}) {
			t.Fatal("valid target rejected")
		}
	}
	file := "/tmp/observer-check-linux-amd64-" + prefix
	for _, args := range [][]string{
		nil, {"1", "test", file}, {"1", "test", file, digest, "extra"},
		{"0", "test", file, digest}, {"01", "test", file, digest}, {"+1", "test", file, digest},
		{"9007199254740992", "test", file, digest}, {"-1", "test", file, digest},
		{"1", "", file, digest}, {"1", "host\nother", file, digest}, {"1", "host\x00", file, digest},
		{"1", strings.Repeat("x", 257), file, digest}, {"1", "test", file + "; echo", digest},
		{"1", "test", strings.Replace(file, "amd64", "386", 1), digest},
		{"1", "test", "/tmp/../" + file, digest}, {"1", "test", file, ""},
		{"1", "test", file, strings.Repeat("c", 64)}, {"1", "test", file, digest[:63]},
		{"1", "test", file, digest[:63] + "G"}, {"1", "test", file, digest + "\n"},
	} {
		if validAutoTarget(args) {
			t.Fatal("invalid target accepted")
		}
	}
}

type bridgeTestWriter func(string) error

func (w bridgeTestWriter) Write(data []byte) (int, error) {
	if err := w(string(data)); err != nil {
		return 0, err
	}
	return len(data), nil
}

const bridgeTestURL = "https://login.tailscale.com/a/example-only"

func TestFieldBridgeExchange(t *testing.T) {
	src := liveNode{id: "client", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.2")}
	dst := liveNode{id: "server", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.3")}
	for _, mode := range []string{"success", "HTTPS", "bad fingerprint", "duplicate pair", "wrong restart", "duplicate restart", "missing cleanup"} {
		t.Run(mode, func(t *testing.T) {
			domain := ""
			if mode == "HTTPS" {
				domain = "observer.example.com"
			}
			// Add each response only when the preceding command arrives. The
			// host derives its own fresh keys from the actual client request.
			events := bytes.NewBufferString("READY\n")
			var host fieldPair
			var response string
			var step, approvals int
			in := bridgeTestWriter(func(line string) error {
				step++
				switch step {
				case 1:
					req, ok := strings.CutSuffix(line, "\n")
					if hello, err := validateFieldRequest(req); !ok || err != nil || hello.domain != domain {
						t.Fatal("invalid or additional outgoing request")
					}
					var err error
					response, host, err = acceptFieldPair(req, dst)
					if err != nil {
						t.Fatal("simulated host rejected pairing")
					}
					fingerprint := host.fingerprint
					if mode == "bad fingerprint" {
						fingerprint = "0" + host.fingerprint[1:]
						if fingerprint == host.fingerprint {
							fingerprint = "1" + host.fingerprint[1:]
						}
					}
					events.WriteString("LOGIN " + bridgeTestURL + "\n")
					reply := "PAIR " + response + " " + fingerprint + "\n"
					events.WriteString(reply)
					if mode == "duplicate pair" {
						events.WriteString(reply)
					}
				case 2:
					if line != "restart\n" {
						t.Fatal("unexpected restart command or sensitive data")
					}
					code := host.restartCode
					if mode == "wrong restart" {
						code = "invalid!"
					}
					reply := "RESTARTED " + code + "\n"
					events.WriteString(reply)
					if mode == "duplicate restart" {
						events.WriteString(reply)
					}
				case 3:
					if line != "quit\n" {
						t.Fatal("unexpected quit command or sensitive data")
					}
					if mode != "missing cleanup" {
						events.WriteString("DONE\n")
					}
				default:
					t.Fatal("unexpected extra command")
				}
				return nil
			})
			b := newFieldBridge(in, events)
			client, err := b.pair(src, domain, func(link string) error {
				approvals++
				if link != bridgeTestURL {
					t.Fatal("wrong approval destination")
				}
				return nil
			})
			if approvals != 1 || step != 1 {
				t.Fatal("unexpected request or approval count")
			}
			if mode == "bad fingerprint" {
				if client.writer != "" || client.reader != "" {
					t.Fatal("pairing credentials returned on failure")
				}
			} else {
				if err != nil || client.src != src || client.dst != dst || client.writer != host.writer ||
					client.reader != host.reader || client.agentID != host.agentID || client.ns.Key() != host.ns.Key() ||
					client.fingerprint != host.fingerprint || client.restartCode != host.restartCode {
					t.Fatal("host and client did not agree on the session")
				}
				err = b.restart(t.Context(), client.restartCode)
				if mode != "wrong restart" && mode != "duplicate pair" {
					if err != nil || step != 2 {
						t.Fatal("valid restart refused")
					}
					err = b.finish()
					if step != 3 {
						t.Fatal("cleanup not requested")
					}
				}
			}
			if (err == nil) != (mode == "success" || mode == "HTTPS") {
				t.Fatal("incorrect bridge outcome")
			}
			if err != nil {
				for _, s := range []string{response, bridgeTestURL, host.writer, host.reader, host.fingerprint, host.restartCode, "invalid!"} {
					if strings.Contains(err.Error(), s) {
						t.Fatal("private session input exposed")
					}
				}
			}
		})
	}
}

func TestFieldBridgeRejectsUntrustedFrames(t *testing.T) {
	src := liveNode{id: "client", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.2")}
	const marker = "private-example"
	for _, tc := range []struct {
		name, frames string
		approve      bool
	}{
		{"denied", "FAIL denied\n", false},
		{"unknown failure", "FAIL " + marker + "\n", false},
		{"duplicate ready", "READY\nREADY\n", false},
		{"oversized", strings.Repeat(marker, 300) + "\n", false},
		{"HTTP", "READY\nLOGIN http://login.tailscale.com/a/" + marker + "\n", false},
		{"other host", "READY\nLOGIN https://login.tailscale.com.example.invalid/a/" + marker + "\n", false},
		{"query", "READY\nLOGIN " + bridgeTestURL + "?next=" + marker + "\n", false},
		{"approval error", "READY\nLOGIN " + bridgeTestURL + "\n", true},
		{"duplicate login", "READY\nLOGIN " + bridgeTestURL + "\nLOGIN " + bridgeTestURL + "\n", true},
		{"malformed pair", "READY\nLOGIN " + bridgeTestURL + "\nPAIR TO1L." + marker + " deadbeef\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			b := newFieldBridge(&out, strings.NewReader(tc.frames))
			calls := 0
			p, err := b.pair(src, "", func(link string) error {
				calls++
				if link != bridgeTestURL {
					t.Fatal("invalid approval URL reached browser callback")
				}
				if tc.name == "approval error" {
					return errors.New(marker)
				}
				return nil
			})
			if err == nil || p.writer != "" || p.reader != "" || calls > 1 || (calls == 1) != tc.approve {
				t.Fatal("invalid response accepted or unexpected approval")
			}
			if tc.name == "denied" && !strings.Contains(err.Error(), "servers:terminal") {
				t.Fatal("missing permission diagnosis")
			}
			for _, s := range []string{marker, "login.tailscale.com", "TO1L.", "deadbeef"} {
				if strings.Contains(err.Error(), s) || strings.Contains(out.String(), s) {
					t.Fatal("raw frame or callback error escaped")
				}
			}
			if strings.HasPrefix(tc.frames, "READY\n") {
				if _, err := validateFieldRequest(strings.TrimSuffix(out.String(), "\n")); err != nil {
					t.Fatal("unexpected outgoing frame")
				}
			} else if out.Len() != 0 {
				t.Fatal("request before readiness")
			}
		})
	}
}

func TestFieldBridgeClosure(t *testing.T) {
	for _, frames := range []string{"", "FAIL protocol\n", "DONE\nDONE\n", "DONE\nprivate-example\n", "DONE\n" + strings.Repeat("x", 4096)} {
		var out bytes.Buffer
		if err := newFieldBridge(&out, strings.NewReader(frames)).finish(); err == nil ||
			strings.Contains(err.Error(), "private-example") || out.String() != "quit\n" {
			t.Fatal("invalid cleanup receipt or leaked terminal data")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	b := newFieldBridge(&out, strings.NewReader("RESTARTED abcd1234\n"))
	if !errors.Is(b.restart(ctx, "abcd1234"), context.Canceled) || out.Len() != 0 {
		t.Fatal("sent restart despite cancellation")
	}
	fail := bridgeTestWriter(func(string) error { return errors.New("private-example") })
	if err := newFieldBridge(fail, strings.NewReader("")).restart(t.Context(), "abcd1234"); err == nil || strings.Contains(err.Error(), "private-example") {
		t.Fatal("writer error missing or exposed")
	}
}
