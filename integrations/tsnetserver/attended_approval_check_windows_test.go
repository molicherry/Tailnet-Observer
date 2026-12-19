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

	"tailscale.com/ipn/ipnstate"
)

func TestAttendedPage(t *testing.T) {
	for _, scenario := range []string{
		"repeat", "disabled", "stale", "changed", "approved", "expired",
		"nonempty", "directory", "invalid", "error", "missing-dir", "device-approval",
	} {
		t.Run(scenario, func(t *testing.T) {
			dir, err := makeUserDirectory(filepath.Join(t.TempDir(), "private"))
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
