//go:build windows && amd64 && integration && observer_stock_ownership

package winsetup

import (
	"flag"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var originalRemovalVersion = flag.String("stock-ownership-version", "", "expected original Windows x64 source")

// Read installed product metadata and verify only vendor files. No tray,
// profile, service control, MSI transaction or state directory is opened.
func TestInstalledStockOwnershipReadOnly(t *testing.T) {
	v := *originalRemovalVersion
	code, pkg := release.WindowsStockProduct(v)
	if code == "" {
		t.Fatal("specify the exact reviewed installation source")
	}
	ctx := t.Context()
	p, err := windowsfull.LocalTrialPaths()
	if err != nil {
		t.Fatal("platform unavailable")
	}
	if registration(code) != productInstalled {
		t.Error("not a machine installation")
	}
	if !windowsfull.ProductValues(code, "Tailscale", "Tailscale Inc.", pkg, v) {
		t.Error("publisher, version or package code")
	}
	if !windowsfull.PlainProduct(code) {
		t.Error("scope, transforms or patches")
	}
	if !rollbackEnabled() {
		t.Error("rollback disabled")
	}
	if !originalRegistration(filepath.Dir(p.Original), v) {
		t.Error("registration or policy")
	}
	if !p.VerifiedStockRemoval(ctx, v) {
		t.Error("file inventory")
	}
	if err := stockRegistered(ctx, p, v); err != nil {
		t.Fatal(ownershipAdvice(err))
	}
}
