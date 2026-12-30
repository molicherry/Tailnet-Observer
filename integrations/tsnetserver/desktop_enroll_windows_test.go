//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestDesktopPassiveOnExcludedPeer(t *testing.T) {
	var saved liteCredential
	saved.Namespace.LocalNodeID = "local-node"
	saved.Namespace.ServerNodeID = "receiver-node"
	for _, focus := range []string{"", "local-node", "receiver-node", "other"} {
		var frames []byte
		result := eligibleDesktopFocus(focus, saved, func(msg string) { frames = append(frames, monitorFrame(msg)...) })
		if focus == "local-node" || focus == "receiver-node" {
			if result != "" || !bytes.Equal(frames, []byte{windowsfull.MonitorProbeExcluded}) {
				t.Fatal("forbidden probe or identity disclosure")
			}
		} else if result != focus || len(frames) != 0 {
			t.Fatal("changed allowed selection")
		}
	}
}

func TestDesktopExactPrivateDestination(t *testing.T) {
	for _, mode := range []string{"private", "https", "self", "subnet", "expired", "shared", "network", "changed", "mismatched", "public", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, d, client := pinnedFixture(t)
			src := liveNode{id: "srv", tailnet: "tn", ip: client.self.TailscaleIPs[0]}
			input := windowsfull.MonitorTarget{IP: d.target.Addr()}
			switch mode {
			case "https":
				input.Domain = "collector.example"
			case "self":
				input.IP = src.ip
			case "subnet":
				client.peer.Node.Addresses = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/24")}
			case "expired":
				client.peer.Node.Expired = true
			case "shared":
				client.peer.Node.Sharer = 1
			case "network":
				client.peer.Node.StableTailnetID = "different"
			case "changed":
				client.self.CurrentTailnet.StableID = "different"
			case "mismatched":
				client.peer.Node.Addresses = []netip.Prefix{netip.MustParsePrefix("100.64.0.7/32")}
			case "public":
				input.IP = netip.MustParseAddr("192.0.2.19")
			case "canceled":
				cancel()
			}
			got, err := desktopDestination(ctx, client, src, input)
			if mode != "private" && mode != "https" {
				if !errors.Is(err, errIdentity) {
					t.Fatal("accepted an unverified binding")
				}
				return
			}
			if err != nil || got.ns.ServerNodeID != "reader" || got.ns.TailnetID != "tn" || !got.full || client.checks != 1 || got.ip != input.IP {
				t.Fatal("did not bind exact local peer")
			}
			if mode == "https" && (got.ns.ServerURL != "https://collector.example:8080" || got.ns.Channel != protocol.TransportModeSchemeCPublicDomainHTTPS) {
				t.Fatal("lost TLS pin")
			}
		})
	}
}

func TestDesktopApprovalStartsOnce(t *testing.T) {
	for _, mode := range []string{"approved", "immediate", "denied", "deadline", "unknown", "outage", "store", "closed", "canceled-on-approval"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls, starts, stored int
			var events []string
			request := func(poll context.Context) (string, error) {
				if _, ok := poll.Deadline(); !ok || starts != 0 {
					t.Fatal("unsafely ordered request")
				}
				calls++
				if calls > 2 {
					t.Fatal("unexpected extra request")
				}
				if mode == "immediate" {
					return "active", nil
				}
				if calls == 1 {
					return "pending", nil
				}
				switch mode {
				case "denied":
					return "", errDenied
				case "deadline":
					return "", context.DeadlineExceeded
				case "unknown":
					return "untrusted", nil
				case "outage":
					return "", errJoin
				case "closed":
					cancel()
				}
				return "active", nil
			}
			remember := func(ctx context.Context) error {
				stored++
				if mode == "store" {
					return errProfile
				}
				return ctx.Err()
			}
			stream := func(ctx context.Context) error {
				if ctx.Err() != nil || stored != 1 || events[len(events)-1] != "active" {
					t.Fatal("stream before grant")
				}
				starts++
				return nil
			}
			err := enrollAndStream(ctx, "", request, remember, stream, func(s string) {
				events = append(events, s)
				if s == "active" && mode == "canceled-on-approval" {
					cancel()
				}
			}, time.Millisecond)
			ok := mode == "immediate" || mode == "approved"
			if ok != (err == nil) || ok != (starts == 1) || stored != 1 {
				t.Fatalf("unexpected enrollment result %v / %d / %d", err, starts, stored)
			}
			if mode == "approved" && strings.Join(events, ",") != "pending,active" {
				t.Fatal("incorrect approval sequence")
			}
			if mode == "store" && len(events) != 0 {
				t.Fatal("failed persistence reported as success")
			}
		})
	}
}

func TestDesktopProfileIsolation(t *testing.T) {
	ctx := t.Context()
	s := desktopProfiles(filepath.Join(testutil.TempDir(t), "private"))
	if checkLiteDir(s.base, true) != nil || checkLiteDir(s.legacy, true) != nil {
		t.Fatal("private directories")
	}
	f, err := lockLite(s.base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	if other, err := lockLite(s.base); err == nil {
		t.Fatal("parallel session lock", other != nil)
	}
	src := liveNode{id: "client", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.9")}
	target, err := parseJoin([]string{"100.64.0.3", "server", "tn"})
	if err != nil {
		t.Fatal(err)
	}
	target.full = true
	initial, err := newWriter(target, src)
	if err != nil || saveWriter(ctx, s.legacy, initial) != nil {
		t.Fatal("protected legacy writer")
	}
	first, err := s.choice(ctx, desktopKey(target, src), false)
	if err != nil || first.root != s.legacy || s.remember(ctx, first) != nil {
		t.Fatal("matching CLI profile was lost")
	}
	again, err := s.current(ctx)
	if err != nil || again != first {
		t.Fatal("selected profile unavailable")
	}
	if err := os.WriteFile(filepath.Join(first.root, "pending.sqlite"), []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	newTarget := target
	newTarget.ns.ServerNodeID = "other"
	other, err := s.choice(ctx, desktopKey(newTarget, src), false)
	if err != nil || other.root == first.root || checkLiteDir(other.root, true) != nil {
		t.Fatal("target profile reused")
	}
	if exists, err := writerDirectory(other.root); exists || err != nil {
		t.Fatal("old queue followed new profile")
	}
	if s.remember(ctx, other) != nil {
		t.Fatal("cannot select new target")
	}
	renewed, err := s.choice(ctx, other.key, true)
	if err != nil || renewed.root == other.root || renewed.root == first.root || s.remember(ctx, renewed) != nil {
		t.Fatal("unisolated renewal")
	}
	c, err := s.current(ctx)
	if err != nil || c != renewed {
		t.Fatal("new generation was lost")
	}
	back, err := s.choice(ctx, first.key, false)
	if err != nil || back != first {
		t.Fatal("lost exact old mapping")
	}
	saved, err := monitorProfile(ctx, back.root)
	if err != nil || saved != initial {
		t.Fatal("overwrote existing grant")
	}
	data, err := os.ReadFile(filepath.Join(s.base, "current.sel"))
	if err != nil || len(data) == 0 || bytes.Contains(data, []byte(initial.Token)) || bytes.Contains(data, []byte(other.key)) {
		t.Fatal("selector is not opaque")
	}
	if err := os.WriteFile(filepath.Join(s.base, "current.sel"), []byte("../private"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.current(ctx); err == nil {
		t.Fatal("corrupt selector fell back to legacy")
	}
	if _, err := s.choice(ctx, "../private", false); err == nil {
		t.Fatal("accepted path as selector")
	}
}

func TestDesktopRetrySameApprovedApplication(t *testing.T) {
	for _, mode := range []string{"approve", "close", "deny", "identity", "unconfirmed", "timeout", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var starts, stores, calls int
			var events []string
			alert := func(s string) {
				events = append(events, s)
				if mode == "close" && s == "approval-retry" {
					cancel()
				}
			}
			var until time.Time
			request := desktopApproval(func(c context.Context) (string, error) {
				if starts != 0 {
					t.Fatal("sampled prematurely")
				}
				calls++
				next, ok := c.Deadline()
				if !ok || !until.IsZero() && until != next {
					t.Fatal("changed approval deadline")
				}
				until = next
				if mode == "unconfirmed" {
					return "", errJoin
				}
				switch calls {
				case 1:
					return "pending", nil
				case 2, 3:
					return "", errJoin
				case 4:
					switch mode {
					case "deny":
						return "", errDenied
					case "identity":
						return "", errors.Join(errIdentity, errJoin)
					case "timeout":
						return "", context.DeadlineExceeded
					case "invalid":
						return "unknown", nil
					}
					return "active", nil
				default:
					t.Fatal("unexpected extra request")
					return "", errProfile
				}
			}, alert, time.Millisecond)
			err := enrollAndStream(ctx, "", request, func(context.Context) error { stores++; return nil }, func(context.Context) error { starts++; return nil }, alert, time.Millisecond)
			if mode == "approve" {
				if err != nil || calls != 4 || stores != 1 || starts != 1 || strings.Join(events, ",") != "pending,approval-retry,approval-retry,active" {
					t.Fatal("grant after interrupted poll did not start once")
				}
				return
			}
			if err == nil || starts != 0 || stores > 1 || mode == "unconfirmed" && (calls != 1 || stores != 0 || len(events) != 0) || mode == "close" && calls != 2 {
				t.Fatal("unverified response retried or started collection", mode)
			}
		})
	}
}

func TestDesktopApprovalPollTemporary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		after  time.Duration
		expect time.Duration
	}{
		{"transport", 0, 15 * time.Second},
		{"minimum", time.Second, 15 * time.Second},
		{"rate-limit", 75 * time.Second, 75 * time.Second},
		{"beyond-deadline", time.Hour, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const interval = 15 * time.Second
				start := time.Now()
				var calls, stores, retries, starts int
				notify := func(msg string) {
					if msg == "approval-retry" {
						retries++
					}
				}
				request := desktopApproval(func(ctx context.Context) (string, error) {
					if until, ok := ctx.Deadline(); !ok || until.Sub(start) != 10*time.Minute {
						t.Fatal("changed application deadline")
					}
					calls++
					switch calls {
					case 1:
						return "pending", nil
					case 2:
						if time.Since(start) != interval {
							t.Fatal("missing initial poll interval")
						}
						return "", &enroll.Temporary{After: tc.after}
					case 3:
						if tc.expect == 0 || time.Since(start) != interval+tc.expect || stores != 1 || retries != 1 || starts != 0 {
							t.Fatal("poll escaped the rate limit, storage or approval barrier")
						}
						return "active", nil
					default:
						t.Fatal("unexpected extra poll")
						return "", errJoin
					}
				}, notify, interval)
				err := enrollAndStream(t.Context(), "sample", request, func(context.Context) error { stores++; return nil }, func(context.Context) error { starts++; return nil }, notify, interval)
				if tc.expect == 0 {
					if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 10*time.Minute || calls != 2 || retries != 1 || stores != 1 || starts != 0 {
						t.Fatal("pending application outlived its deadline or started prematurely")
					}
					return
				}
				if err != nil || calls != 3 || retries != 1 || stores != 1 || starts != 1 {
					t.Fatal("same application did not resume after a temporary poll failure")
				}
			})
		})
	}
}

func TestDesktopApprovalTemporaryCannotHideRejection(t *testing.T) {
	for _, denied := range []error{errIdentity, errDenied, context.Canceled, errDesktopStore} {
		calls := 0
		failure := errors.Join(denied, &enroll.Temporary{})
		request := desktopApproval(func(ctx context.Context) (string, error) {
			calls++
			if calls == 1 {
				return "pending", nil
			}
			return "", failure
		}, func(string) { t.Fatal("retried a mixed failure") }, time.Millisecond)
		if state, err := request(t.Context()); state != "pending" || err != nil {
			t.Fatal("no pending grant")
		}
		if _, err := request(t.Context()); err != failure || calls != 2 {
			t.Fatal("masked a terminal result")
		}
		if _, err := request(t.Context()); err != failure || calls != 3 {
			t.Fatal("reopened a terminal decision")
		}
	}
	calls := 0
	temporary := &enroll.Temporary{}
	first := desktopApproval(func(context.Context) (string, error) {
		calls++
		return "", temporary
	}, func(string) { t.Fatal("retry before a verified pending response") }, time.Millisecond)
	if _, err := first(t.Context()); err != temporary || calls != 1 {
		t.Fatal("temporary first request was retried")
	}
}

func TestDesktopApplicationFrames(t *testing.T) {
	for _, input := range []string{"application/", "application/fc-short", "application/lc-" + strings.Repeat("a", 32), "application/fc-" + strings.Repeat("f", 32) + "more"} {
		if !bytes.Equal(monitorFrame(input), []byte{windowsfull.MonitorUnavailable}) {
			t.Fatal("raw message left child")
		}
	}
	frame := monitorFrame("application/fc-" + strings.Repeat("a", 32))
	if len(frame) != 17 || frame[0] != windowsfull.MonitorApplication || !bytes.Equal(frame[1:], bytes.Repeat([]byte{170}, 16)) {
		t.Fatal("bad application frame")
	}
}
