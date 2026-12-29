//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestDesktopFullCannotRunDirectly(t *testing.T) {
	for _, args := range [][]string{{"full-run", "--desktop"}, {"full-run", "--desktop", "extra"}, {"full-run", "--desktop", t.TempDir()}} {
		if windowsFullCLI(t.Context(), args) == nil {
			t.Fatal("unverified caller started desktop-only mode")
		}
	}
	req := httptest.NewRequest("GET", "http://other.invalid/forbidden", nil)
	req.RequestURI = ""
	if _, err := desktopLocalReader(windowsfull.Installation{}).Transport.RoundTrip(req); err == nil {
		t.Fatal("unexpected alternate host dial")
	}
}

func TestDesktopMonitorOnlyPairedFull(t *testing.T) {
	root := filepath.Join(testutil.TempDir(t), "private")
	if _, err := monitorProfile(t.Context(), root); err == nil {
		t.Fatal("missing profile accepted")
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created unapproved directory")
	}
	for _, full := range []bool{false, true} {
		dir := filepath.Join(testutil.TempDir(t), "writer")
		if err := checkLiteDir(dir, true); err != nil {
			t.Fatal("ACL")
		}
		target, err := parseJoin([]string{"100.64.0.1", "srv", "network"})
		if err != nil {
			t.Fatal(err)
		}
		target.full = full
		c, err := newWriter(target, liveNode{id: "device", tailnet: "network", ip: netip.MustParseAddr("100.64.0.2")})
		if err != nil || saveWriter(t.Context(), dir, c) != nil {
			t.Fatal("private profile")
		}
		got, err := monitorProfile(t.Context(), dir)
		if (err == nil) != full || full && got.AgentID != c.AgentID {
			t.Fatal("Full private profile scope")
		}
		if _, err := os.Stat(filepath.Join(dir, "pending.sqlite")); !os.IsNotExist(err) {
			t.Fatal("profile check created queue")
		}
	}
}

func TestDesktopMonitorPipeLifecycle(t *testing.T) {
	for _, name := range []string{"normal", "legacy-ack", "versioned-ack", "denied", "status-failure", "wrong-version", "short", "unexpected-input", "private-output", "cancel", "no-profile", "backpressure"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := writer.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					t.Error(err)
				}
			}()
			hello := windowsfull.MonitorHello{'T', 'O', 'F', '1', 8, 6, 9}
			started := make(chan struct{})
			respond := make(chan error, 1)
			var wire bytes.Buffer
			var output io.Writer = &wire
			gate := make(chan struct{})
			if name == "status-failure" {
				output = errMonitorOutput{}
			}
			if name == "backpressure" {
				output = blockedMonitorOutput{gate}
			}
			go func() {
				respond <- monitorSession(ctx, reader, output, nil, func(live context.Context, v windowsfull.MonitorHello, target windowsfull.MonitorTarget, notify func(string), samples chan<- lite.EchoSample) error {
					close(started)
					if v != hello || target != (windowsfull.MonitorTarget{}) || samples != nil {
						return errors.New("wrong hello")
					}
					switch name {
					case "legacy-ack", "versioned-ack":
						notify("active")
						notify("receipt/24e")
						notify("receipt/")
					case "denied":
						return errDenied
					case "private-output":
						notify("unexpected private details")
					case "status-failure":
						notify("active")
					case "no-profile":
						notify("no-profile")
						return errProfile
					case "backpressure":
						for range 80 {
							notify("pending")
						}
						close(gate)
					default:
						for _, m := range []string{"pending", "active", "Full sampling gap: local status or identity unavailable", "Full snapshot acknowledged", "Full delivery delayed: pending snapshots retained"} {
							notify(m)
						}
					}
					<-live.Done()
					return live.Err()
				})
			}()
			input := bytes.Clone(hello[:])
			if name == "versioned-ack" {
				input[2] = 'V'
			}
			if name == "wrong-version" {
				input[3] = '2'
			}
			if name == "short" {
				input = input[:4]
			}
			if _, err := writer.Write(input); err != nil {
				t.Fatal(err)
			}
			if name == "short" || name == "wrong-version" {
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				select {
				case <-started:
				case <-ctx.Done():
					t.Fatal("worker did not start")
				}
				switch name {
				case "normal", "legacy-ack", "versioned-ack":
					if err := writer.Close(); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "unexpected-input":
					if _, err := writer.Write([]byte{1}); err != nil {
						t.Fatal(err)
					}
				}
			}
			select {
			case err := <-respond:
				if (err == nil) != (name == "normal" || name == "cancel" || name == "legacy-ack" || name == "versioned-ack") {
					t.Fatalf("wrong close result %v", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("worker failed to close")
			}
			if name != "backpressure" {
				want := map[string]string{"normal": "PAGKD", "cancel": "PAGKD", "unexpected-input": "PAGKD", "denied": "X", "private-output": "U", "no-profile": "N"}[name]
				if name == "versioned-ack" {
					want = "A" + string(windowsfull.ReceiptFrame("24e")) + "K"
				} else if name == "legacy-ack" {
					want = "AKK"
				}
				if wire.String() != want {
					t.Fatalf("unexpected event sequence, event count %d", wire.Len())
				}
			}
			if name == "short" || name == "wrong-version" {
				select {
				case <-started:
					t.Fatal("accepted invalid hello")
				default:
				}
			}
		})
	}
}

type errMonitorOutput struct{}

func (errMonitorOutput) Write([]byte) (int, error) { return 0, fmt.Errorf("private diagnostic") }

type blockedMonitorOutput struct{ gate <-chan struct{} }

func (w blockedMonitorOutput) Write(p []byte) (int, error) { <-w.gate; return len(p), nil }
