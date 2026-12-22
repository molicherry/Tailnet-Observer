//go:build windows && amd64 && integration && observer_stock_revision

package winsetup

import (
	"debug/buildinfo"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var stockImage = flag.String("stock-image", "", "absolute path to the reviewed, extracted amd64 service (never executed)")

// Exercise the real PE, WinVerifyTrust cache and pinning path without
// invoking the service, inspecting a user profile or opening a live pipe.
func TestOfficialStockImage(t *testing.T) {
	if !filepath.IsAbs(*stockImage) {
		t.Fatal("explicit file required")
	}
	src, err := os.Open(*stockImage)
	if err != nil {
		t.Fatal(err)
	}
	p := windowsfull.TrialPaths{Original: filepath.Join(t.TempDir(), "tailscaled.exe")}
	dst, err := os.OpenFile(p.Original, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	n, readErr := io.Copy(dst, io.LimitReader(src, 128<<20))
	if src.Close() != nil || dst.Close() != nil || readErr != nil || n == 0 || n >= 128<<20 {
		t.Fatal("bad stock fixture")
	}
	var pins windowsfull.TrialLock
	defer func() {
		if err := pins.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := pins.PinOriginal(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	version, sum, err := p.VerifyOriginal(t.Context())
	if err != nil || !release.WindowsRevisionMatch(version, sum, release.WindowsStock1066Stamp) {
		t.Fatal("stock PE version, signature or digest mismatch", err)
	}
	info, err := buildinfo.ReadFile(p.Original)
	if err != nil || info.Path != "tailscale.com/cmd/tailscaled" || info.Main.Path != "tailscale.com" || info.Main.Version != "v"+release.WindowsCoreBase || info.Main.Sum != release.WindowsModuleSum || info.GoVersion != "go1.27.4" {
		t.Fatal("unexpected upstream module evidence")
	}
	if f, e := os.OpenFile(p.Original, os.O_WRONLY, 0); e == nil {
		if er := f.Close(); er != nil {
			t.Error(er)
		}
		t.Fatal("writable authenticated image")
	}
	if os.Rename(p.Original, p.Original+".changed") == nil {
		t.Fatal("renamed authenticated image")
	}
	first, second := localFixture(t, msi1066Stamp), localFixture(t, msi1066Stamp)
	var r diagnosticLog
	r.measuredLive(first, second, version, sum, time.Now())
	r.explainRevision(version, sum, first, second)
	out := r.view(time.Now()).text
	if r.first != nil || !r.revised || !strings.Contains(out, "[通过] VER02") || !strings.Contains(out, "[提示] VER03") || strings.Contains(out, sum) || strings.Contains(out, msi1066Stamp) {
		t.Fatal("expected authenticated stock result")
	}
	assertSafe(t, out)
}
