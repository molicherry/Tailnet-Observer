//go:build windows && amd64 && integration && observer_msi_refresh

package winsetup

import (
	"debug/buildinfo"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

var (
	msiInputs = flag.String("msi-inputs", "", "directory of verified release inputs (early, prior, quality, path, 25d and target)")
	msiTrust  = flag.String("msi-key", "", "expected Ed25519 public key in hex")
)

func TestMSIUpgradeReadback(t *testing.T) {
	if !filepath.IsAbs(*msiInputs) || public(*msiTrust) == nil {
		t.Fatal("provide an absolute test directory and a pinned public key")
	}
	for _, source := range []struct{ name, id, daemon string }{
		{"early", windowsfull.CleanFirst, "75d93ddb779cbca1ccf3f1ed2789fccfee4cc38188839be9e1dd666269f2fe41"},
		{"prior", windowsfull.CleanDesktop, "75d93ddb779cbca1ccf3f1ed2789fccfee4cc38188839be9e1dd666269f2fe41"},
		{"path", windowsfull.CleanPath, "529e9fee668b95b2829c2e2ffa29272edbf810d3d3419924a79075b5b81062b9"},
		{"25d", windowsfull.Clean25d, "33c4ac165c80a4dd4a774b693b7db72834d687088773e612cb85bb108692c36f"},
		{"target", windowsupdate.Clean, "94c627240c76603ad7ce24039f5b5bd29bd64887f6c299a898675b26e8f28b25"},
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
			want := release.WindowsLegacyGo
			if source.name == "target" || source.name == "25d" {
				want = release.WindowsGo
			}
			record, err := os.ReadFile(filepath.Join(dest, "BUILD.txt"))
			if err != nil || release.WindowsBuildToolchain(record, release.WindowsDevelopment) != want {
				t.Fatal("unexpected MSI toolchain record", err)
			}
			for _, name := range []string{"tailscaled.exe", "tailscale.exe", "observer-agent-full.exe", "observer-doctor.exe", "Observer-Desktop.exe"} {
				info, err := buildinfo.ReadFile(filepath.Join(dest, name))
				if err != nil || info.GoVersion != want {
					t.Fatal("mismatched MSI payload", name, err)
				}
			}
			t.Logf("verified 15 files, inventory=%s daemon=%s", id, daemon)
			if source.name == "path" && windowsfull.ManifestDigest(ctx, dir) != windowsfull.CleanPathMSI {
				t.Fatal("wrong path-generation MSI")
			}
			if source.name == "quality" && windowsfull.ManifestDigest(ctx, dir) != windowsfull.CleanQualityMSI {
				t.Fatal("wrong predecessor MSI")
			}
			if source.name == "25d" && windowsfull.ManifestDigest(ctx, dir) != windowsfull.Clean25dMSI {
				t.Fatal("wrong 25d MSI")
			}
			if source.name == "target" {
				if windowsfull.ManifestDigest(ctx, dir) != targetMSI {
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
