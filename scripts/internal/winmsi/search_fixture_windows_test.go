//go:build integration && msisearchfixture && !msihostlab && !msiprepare

package winmsi

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

// Run the native search against inert bytes and synthetic locations. Reuse
// the actual table definitions. Do not look for an installed VPN, interact
// with SCM, or require signing material, a real driver or an administrator.
func TestMSINativeSearch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, present := range []string{"none", "StateDirectory", "InstallDirectory", "OriginalDirectory"} {
		t.Run(present, func(t *testing.T) {
			path := nativeSearchPackage(t, ctx, present)
			err := runAppSearch(ctx, path, func(db, session handle) error {
				if err := evalHostCondition(ctx, session, "NOT Installed AND WINMAJOR AND NATIVEARCH AND NOT SERVICEIMAGE AND NOT SERVICETYPE", true, "registry search"); err != nil {
					return err
				}
				host, err := windowsfull.Inspect(ctx)
				if err != nil {
					return err
				}
				if err := evalHostCondition(ctx, session, platform, host.SupportsFull(), "native MSI and running OS disagree"); err != nil {
					return err
				}
				if present == "none" {
					t.Logf("actual platform: build=%d workstation=%t server=%t supported=%t", host.WindowsBuild, host.X64Baseline, host.ServerX64, host.SupportsFull())
				}
				for _, f := range []struct{ key, name string }{
					{"CLIENTSTATE", "StateDirectory"}, {"KITROOT", "InstallDirectory"}, {"ORIGINALDIR", "OriginalDirectory"},
				} {
					if err := evalHostCondition(ctx, session, f.key, present == f.name, f.key); err != nil {
						return err
					}
				}
				return evalHostCondition(ctx, session, cleanHost, present == "none", "clean host")
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// These properties exist only on a restricted handle to a synthetic MSI.
// They exercise the actual LaunchCondition read back from the database.
func TestMSINativePlatform(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	path := nativeSearchPackage(t, ctx, "none")
	for _, tc := range testutil.WindowsTargets() {
		t.Run(tc.Name, func(t *testing.T) {
			err := runAppSearch(ctx, path, func(db, session handle) error {
				for _, pair := range [][2]string{
					{"NATIVEARCH", strings.ToUpper(tc.Native)},
					{"MsiNTProductType", strconv.Itoa(int(tc.Product))},
					{"WINMAJOR", fmt.Sprintf("#%d", tc.Major)},
					{"WININSTALL", tc.Installation},
					{"WINBUILD", strconv.Itoa(int(tc.Build))},
				} {
					if err := setFixtureProperty(session, pair[0], pair[1]); err != nil {
						return err
					}
				}
				var count int
				if err := query(ctx, db, "SELECT `Condition` FROM `LaunchCondition`", func(row handle) error {
					expr, err := field(row, 1)
					if err != nil {
						return err
					}
					if expr != "Installed OR ("+platform+")" {
						return nil
					}
					count++
					return evalHostCondition(ctx, session, expr, tc.Client || tc.Server, tc.Name)
				}); err != nil {
					return err
				}
				if count != 1 {
					return fmt.Errorf("expected one platform condition, got %d", count)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// nativeSearchPackage uses one-byte payloads and points the service and
// directory locators at synthetic locations. No installed client is consulted.
func nativeSearchPackage(t *testing.T, ctx context.Context, present string) string {
	t.Helper()
	stage := t.TempDir()
	files := make([]file, len(payload))
	for i, name := range payload {
		files[i] = file{ID: fmt.Sprintf("F%03d", i+1), Name: name, Size: 1}
		if err := os.WriteFile(filepath.Join(stage, name), []byte{'x'}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := cabinetFile(ctx, stage, files); err != nil {
		t.Fatal(err)
	}
	plan := tables(files)
	missing := "ObserverFixture" + rand.Text()
	for _, tab := range plan {
		for _, r := range tab.Rows {
			switch tab.Name {
			case "RegLocator":
				if r[0] == "ServiceType" || r[0] == "ExistingPath" {
					r[2] = `SOFTWARE\` + missing
				}
			case "DrLocator":
				// The system directory exists on Windows. A fresh random child does
				// not. Resolve both through the same MSI directory expansion.
				r[2] = `[WindowsFolder]System32\` + missing
				if r[0] == present {
					r[2] = `[WindowsFolder]System32`
				}
			}
		}
	}
	path := filepath.Join(stage, fileName)
	if err := writeDatabase(ctx, stage, path, plan); err != nil {
		t.Fatal(err)
	}
	return path
}
