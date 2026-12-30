//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestDesktopExchangeRetainsOldRelease(t *testing.T) {
	revisions := []string{"21h", "22b", "22d", "22e", "23a", "23b", "23c", "23d", "23e", "23f", "24a", "24b", "24c", "24d", "25c", "25d", "25e", "25f", "25g", "25h", "25h-r4", "25i"}
	for i, revision := range revisions {
		for _, state := range []string{"success", "existing", "wrong-old", "after-archive", "after-publish", "cancel", "hijack", "service-failed", "service-changing", "service-modified"} {
			t.Run(revision+"/"+state, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				root := t.TempDir()
				live := filepath.Join(root, windowsfull.DesktopDirectory)
				src := filepath.Join(root, "stage", "Desktop")
				old := live + ".previous-" + revision
				create := func(path, content string) {
					t.Helper()
					if err := os.MkdirAll(path, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(path, "data"), []byte(content), 0600); err != nil {
						t.Fatal(err)
					}
				}
				create(live, "old")
				create(src, "new")
				for _, prior := range revisions[:i] {
					create(live+".previous-"+prior, "prior-"+prior)
				}
				if state == "existing" {
					create(old, "unrelated")
				}
				type checkStep struct {
					path  string
					prior bool
				}
				var checks []checkStep
				checked := 0
				check := func(ctx context.Context, path string, previous bool) error {
					checked++
					checks = append(checks, checkStep{path, previous})
					b, err := os.ReadFile(filepath.Join(path, "data"))
					if err != nil || previous != (string(b) == "old") {
						return errDesktop
					}
					if state == "wrong-old" && path == live && previous {
						return errDesktop
					}
					if state == "after-archive" && path == old && checked == 3 {
						return errDesktop
					}
					if state == "after-publish" && path == live && !previous {
						return errDesktop
					}
					if state == "cancel" && path == old && checked == 3 {
						cancel()
					}
					if state == "hijack" && path == old && checked == 3 {
						create(live, "unrelated")
					}
					return ctx.Err()
				}
				if state == "service-failed" || state == "service-modified" {
					for _, name := range []string{desktopExe, "observer-agent-full.exe"} {
						if err := os.WriteFile(filepath.Join(src, name), []byte("development fixture"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
				activated := false
				err := exchangeDesktop(ctx, src, live, revision, func(c context.Context) error {
					want := []checkStep{{src, false}, {live, true}, {old, true}, {live, false}}
					if activated || !slices.Equal(checks, want) || c.Err() != nil {
						t.Fatal("activation before verification or repeated")
					}
					activated = true
					switch state {
					case "service-failed":
						return wincollector.ErrSetup
					case "service-changing":
						return errors.Join(wincollector.ErrSetup, wincollector.ErrInUse)
					case "service-modified":
						create(live, "old")
						return wincollector.ErrSetup
					}
					return nil
				}, check)
				if activated != (state == "service-failed" || state == "service-changing" || state == "service-modified" || state == "success") {
					t.Fatal("unexpected activation")
				}
				if (state == "success") != (err == nil) {
					t.Fatalf("unexpected outcome %v", err)
				}
				expect := func(path, content string) {
					t.Helper()
					data, e := os.ReadFile(filepath.Join(path, "data"))
					if content == "" && errors.Is(e, os.ErrNotExist) {
						return
					}
					if e != nil || string(data) != content {
						t.Fatalf("unexpected content %s, %v", filepath.Base(path), e)
					}
				}
				for _, prior := range revisions[:i] {
					expect(live+".previous-"+prior, "prior-"+prior)
				}
				switch state {
				case "hijack":
					expect(live, "unrelated")
					expect(old, "old")
				case "service-modified":
					expect(live, "old")
					expect(old, "old")
				case "service-failed":
					expect(live, "old")
					expect(old, "")
					expect(src, "new")
					expect(live+".unverified", "")
				case "success", "service-changing":
					expect(live, "new")
					expect(old, "old")
				case "existing":
					expect(live, "old")
					expect(old, "unrelated")
				default:
					expect(live, "old")
					expect(old, "")
				}
				if state == "after-publish" {
					expect(live+".unverified", "new")
				}
			})
		}
	}
}

func TestDesktopExchangeRejectsUnrecognizedRevision(t *testing.T) {
	root := t.TempDir()
	live := filepath.Join(root, windowsfull.DesktopDirectory)
	src := filepath.Join(root, "stage", "Desktop")
	for _, revision := range []string{"", "24z", "../bad", "21h/../22b"} {
		err := exchangeDesktop(t.Context(), src, live, revision, func(context.Context) error { t.Fatal("activation"); return nil }, func(context.Context, string, bool) error {
			t.Fatalf("untrusted revision %q reached file validation", revision)
			return errDesktop
		})
		if err == nil {
			t.Fatalf("accepted untrusted revision %q", revision)
		}
	}
}
