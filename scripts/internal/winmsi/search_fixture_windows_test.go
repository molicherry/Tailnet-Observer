//go:build integration && msisearchfixture && !msihostlab && !msiprepare

package winmsi

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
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
