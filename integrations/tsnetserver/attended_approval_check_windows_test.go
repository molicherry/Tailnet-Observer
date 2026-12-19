//go:build windows && ts_omit_logtail

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
	"tailscale.com/ipn/ipnstate"
)

// Coordinators can run this test alone with the intended directory before
// starting a node. No LocalAPI, browser, or real approval request is needed.
func TestAttendedPagePreflight(t *testing.T) {
	page := attendedPage{dir: *approvalRepeatDir}
	if err := page.checkReopenDir(); err != nil {
		t.Fatal(err)
	}
	if page.dir == "" {
		t.Log("approval reopening disabled")
	} else {
		t.Log("approval reopen directory ready")
	}
}

func TestAttendedPageDirectory(t *testing.T) {
	root, err := makeUserDirectory(filepath.Join(testutil.TempDir(t), "private"))
	if err != nil {
		t.Fatal("cannot prepare test directory")
	}
	inherited := filepath.Join(root, "inherited")
	if err := os.Mkdir(inherited, 0700); err != nil {
		t.Fatal("cannot prepare inherited directory")
	}
	opened := false
	page := attendedPage{dir: inherited, open: func(string) error {
		opened = true
		return nil
	}}
	if err := page.checkReopenDir(); err == nil || !strings.Contains(err.Error(), "protected ACL") || strings.Contains(err.Error(), root) {
		t.Fatal("expected a redacted error for inherited permissions")
	}
	if page.present(exampleApproval) == nil || opened {
		t.Fatal("inherited directory allowed presentation")
	}
	page.dir, err = makeUserDirectory(filepath.Join(root, "protected"))
	if err != nil || page.checkReopenDir() != nil {
		t.Fatal("protected child directory rejected")
	}
	// A stale marker added after preflight must still prevent presentation.
	marker := page.marker(maxReopens)
	if err := os.WriteFile(marker, []byte("private detail"), 0600); err != nil {
		t.Fatal("cannot prepare stale marker")
	}
	if err := page.present(exampleApproval); err == nil || !strings.Contains(err.Error(), "marker") ||
		strings.Contains(err.Error(), root) || strings.Contains(err.Error(), "private detail") || opened {
		t.Fatal("stale marker was ignored or disclosed")
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "private detail" {
		t.Fatal("preflight changed a coordinator file")
	}
}

func TestAttendedPage(t *testing.T) {
	for _, scenario := range []string{
		"repeat", "disabled", "stale", "changed", "approved", "expired",
		"nonempty", "directory", "invalid", "error", "missing-dir", "device-approval",
	} {
		t.Run(scenario, func(t *testing.T) {
			dir, err := makeUserDirectory(filepath.Join(testutil.TempDir(t), "private"))
			if err != nil {
				t.Fatal("cannot prepare test directory")
			}
			var log bytes.Buffer
			calls := 0
			p := attendedPage{dir: dir, out: &log, open: func(link string) error {
				if link != exampleApproval {
					t.Fatal("requested another destination")
				}
				calls++
				if scenario == "error" && calls > 1 {
					return errors.New("private detail")
				}
				return nil
			}}
			signal := func(n int, v string) {
				t.Helper()
				if err := os.WriteFile(p.marker(n), []byte(v), 0600); err != nil {
					t.Fatal("cannot create test marker")
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			status := &ipnstate.Status{BackendState: "NeedsLogin", AuthURL: exampleApproval}
			switch scenario {
			case "disabled":
				p.dir = ""
			case "invalid", "stale", "missing-dir":
				if scenario == "invalid" {
					status.AuthURL = "https://example.invalid"
				} else if scenario == "stale" {
					signal(1, "")
				} else {
					p.dir = filepath.Join(dir, "missing")
				}
				if err := p.present(status.AuthURL); err == nil || calls != 0 {
					t.Fatal("unexpected initial presentation")
				}
				return
			}
			p.poll(ctx, status)
			if err := p.present(status.AuthURL); err != nil || calls != 1 {
				t.Fatal("initial presentation failed")
			}
			p.poll(ctx, status)
			if calls != 1 {
				t.Fatal("unrequested presentation")
			}
			want := 1
			switch scenario {
			case "disabled":
			case "repeat":
				for i := 1; i <= maxReopens+1; i++ {
					signal(i, "")
					p.poll(ctx, status)
					p.poll(ctx, status)
					if calls != 1+min(i, maxReopens) {
						t.Fatal("duplicate or missed presentation")
					}
				}
				want += maxReopens
			case "directory":
				if err := os.Mkdir(p.marker(1), 0700); err != nil {
					t.Fatal("test marker directory")
				}
			case "nonempty":
				signal(1, "private detail")
			default:
				signal(1, "")
				switch scenario {
				case "changed":
					status.AuthURL = exampleApproval + "-changed"
				case "approved":
					status.BackendState = "Running"
				case "expired":
					cancel()
				case "error":
					want++
				case "device-approval":
					status.BackendState = "NeedsMachineAuth"
				}
			}
			p.poll(ctx, status)
			status.AuthURL = exampleApproval
			status.BackendState = "NeedsLogin"
			p.poll(ctx, status)
			if calls != want {
				t.Fatal("unexpected presentation count")
			}
			if strings.Contains(log.String(), exampleApproval) || strings.Contains(log.String(), "private detail") {
				t.Fatal("unexpected presentation details")
			}
			var expected bytes.Buffer
			for n := 1; n < want; n++ {
				fmt.Fprintf(&expected, "APPROVAL REOPEN request=%d accepted=%t\n", n, scenario != "error")
			}
			if log.String() != expected.String() {
				t.Fatal("unexpected presentation report")
			}
		})
	}
}
