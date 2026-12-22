//go:build windows && amd64 && integration && observer_setup_launch

package winsetup

import (
	"errors"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var (
	launchCustomer = flag.String("launch-customer", "", "verified customer installer")
	launchInput    = flag.String("launch-input", "", "unpacked signing input")
	launchKey      = flag.String("launch-public", "", "independent setup public key in hex")
)

// Check the actual files using the same pin as both sides of UAC. Neither
// file is executed and no installation, service or network is accessed.
func TestLaunchDelivery(t *testing.T) {
	if public(*launchKey) == nil {
		t.Fatal("independent setup key required")
	}
	for _, tc := range []struct {
		name, path string
		want       error
	}{
		{"customer", *launchCustomer, nil},
		{"signing-input", *launchInput, release.ErrSetupMetadata},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !filepath.IsAbs(tc.path) || filepath.Base(tc.path) != windowsfull.SetupName {
				t.Fatal("absolute path and original filename required")
			}
			var parent, child windowsfull.TrialLock
			for _, lock := range []*windowsfull.TrialLock{&parent, &child} {
				t.Cleanup(func() {
					if err := lock.Close(); err != nil {
						t.Error("pin cleanup failed")
					}
				})
				err := pinLauncher(t.Context(), lock, tc.path, Keys{Setup: *launchKey})
				if !errors.Is(err, tc.want) {
					t.Fatalf("unexpected launch category: %T", err)
				}
				if tc.want != nil && !strings.HasPrefix(LaunchGuidance(err), "PKG03　") {
					t.Fatal("signing input did not get the missing metadata guidance")
				}
			}
		})
	}
}
