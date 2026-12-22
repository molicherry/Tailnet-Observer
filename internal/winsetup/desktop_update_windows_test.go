//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestDesktopExchangeRetainsOldRelease(t *testing.T) {
	for _, revision := range []string{"21h", "22b", "22d"} {
		for _, state := range []string{"success", "existing", "wrong-old", "after-archive", "after-publish", "cancel", "hijack"} {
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
				if revision == "22b" || revision == "22d" {
					create(live+".previous-21h", "older")
				}
				if revision == "22d" {
					create(live+".previous-22b", "prior")
				}
				if state == "existing" {
					create(old, "unrelated")
				}
				checked := 0
				check := func(ctx context.Context, path string, previous bool) error {
					checked++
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
				err := exchangeDesktop(ctx, src, live, revision, check)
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
				if revision == "22b" || revision == "22d" {
					expect(live+".previous-21h", "older")
				}
				if revision == "22d" {
					expect(live+".previous-22b", "prior")
				}
				switch state {
				case "hijack":
					expect(live, "unrelated")
					expect(old, "old")
				case "success":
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
		err := exchangeDesktop(t.Context(), src, live, revision, func(context.Context, string, bool) error {
			t.Fatalf("untrusted revision %q reached file validation", revision)
			return errDesktop
		})
		if err == nil {
			t.Fatalf("accepted untrusted revision %q", revision)
		}
	}
}
