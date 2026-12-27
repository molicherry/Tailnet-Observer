//go:build windows && amd64 && integration && observer_msi_refresh

package winsetup

import (
	"flag"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"os"
	"path/filepath"
	"testing"
)

var (
	msiInputs = flag.String("msi-inputs", "", "directory of verified release inputs (early, prior, quality and target)")
	msiTrust  = flag.String("msi-key", "", "expected Ed25519 public key in hex")
)

func TestMSIUpgradeReadback(t *testing.T) {
	if !filepath.IsAbs(*msiInputs) || public(*msiTrust) == nil {
		t.Fatal("provide an absolute test directory and a pinned public key")
	}
	for _, source := range []struct{ name, id, daemon string }{
		{"early", windowsfull.CleanFirst, "75d93ddb779cbca1ccf3f1ed2789fccfee4cc38188839be9e1dd666269f2fe41"},
		{"prior", windowsfull.CleanDesktop, "75d93ddb779cbca1ccf3f1ed2789fccfee4cc38188839be9e1dd666269f2fe41"},
		{"target", windowsupdate.Clean, "529e9fee668b95b2829c2e2ffa29272edbf810d3d3419924a79075b5b81062b9"},
		{"quality", windowsfull.CleanQuality, "bccd47a798dcbf3722233f993d56300f34a0c72ba3a31c0634fff770c7ee6e04"},
	} {
		t.Run(source.name, func(t *testing.T) {
			dir := filepath.Join(*msiInputs, source.name)
			ctx := t.Context()
			var pins windowsfull.TrialLock
			defer func() {
				if e := pins.Close(); e != nil {
					t.Fatal(e)
				}
			}()
			if err := pins.VerifyInstaller(ctx, dir, public(*msiTrust)); err != nil {
				t.Fatal(err)
			}
			dest, err := extractClean(ctx, dir, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			id, kit, daemon, err := windowsfull.CleanInventory(ctx, os.DirFS(dest))
			if err != nil || id != source.id || daemon != source.daemon || len(kit) != 64 || windowsfull.CheckPackageDriver(ctx, dest) != nil {
				t.Fatalf("image mismatch %s %s %v", id, daemon, err)
			}
			t.Logf("verified 15 files, inventory=%s daemon=%s", id, daemon)
			if source.name == "quality" && windowsfull.ManifestDigest(ctx, dir) != windowsfull.CleanQualityMSI {
				t.Fatal("wrong predecessor MSI")
			}
			if source.name == "target" {
				if windowsfull.ManifestDigest(ctx, dir) != pathMSI {
					t.Fatal("wrong MSI")
				}
				target := t.TempDir()
				key := Keys{Installer: *msiTrust, Setup: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
				if err = key.cleanUpdateImage(ctx, dir, t.TempDir(), target); err != nil {
					t.Fatal(err)
				}
				actual, k, d, e := windowsfull.CleanInventory(ctx, os.DirFS(target))
				if e != nil || actual != id || k != kit || d != daemon {
					t.Fatal("staged copy mismatch")
				}
			}
		})
	}
}
