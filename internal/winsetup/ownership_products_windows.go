//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	ownerMSI      = windows.NewLazySystemDLL("msi.dll")
	errProduct    = errors.New("unverified Windows Installer ownership")
	errManaged    = errors.New("another installer or policy owns the original installation")
	errHandoff    = errors.New("cannot verify current migration and backups")
	errIdentity   = errors.New("cannot verify preserved network identity")
	errOwnership  = errors.New("independent installation not confirmed")
	errOwnerStage = errors.New("ownership stage could not be verified")
	errOwnerBusy  = errors.New("another session or application is using the original client")
)

const (
	productMissing   = windowsfull.ProductMissing
	productInstalled = windowsfull.ProductInstalled
	productUncertain = windowsfull.ProductUncertain
)

type productState = windowsfull.ProductState

func registration(code string) productState { return windowsfull.Registration(code) }
func plainProduct(code string) bool         { return windowsfull.PlainProduct(code) }
func registeredPath(code, component, expected string) bool {
	return windowsfull.RegisteredPath(code, component, expected)
}
func productValues(code, name, publisher, packageID string) bool {
	return windowsfull.ProductValues(code, name, publisher, packageID, release.WindowsCoreBase)
}

func absentReg(key string, view uint32) bool {
	k, e := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE|view)
	if e == nil {
		if k.Close() != nil {
			return false
		}
		return false
	}
	return errors.Is(e, registry.ErrNotExist)
}

func standaloneStock(dir string) (ok bool) {
	for _, view := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
		if !absentReg(`SOFTWARE\Tailscale\Updates\Tailscale`, view) ||
			!absentReg(`SOFTWARE\Policies\Tailscale`, view) {
			return false
		}
	}
	const uninstall = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\`
	key, e := registry.OpenKey(registry.LOCAL_MACHINE, uninstall+release.WindowsStock1066Product, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return false
	}
	defer func() {
		if key.Close() != nil {
			ok = false
		}
	}()
	kind, _, e := key.GetIntegerValue("WindowsInstaller")
	if e != nil || kind != 1 {
		return false
	}
	if hidden, _, e := key.GetIntegerValue("SystemComponent"); !errors.Is(e, registry.ErrNotExist) && (e != nil || hidden != 0) {
		return false
	}
	ipn, e := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Tailscale IPN`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return false
	}
	defer func() {
		if ipn.Close() != nil {
			ok = false
		}
	}()
	path, _, e1 := ipn.GetStringValue("")
	official, _, e2 := ipn.GetIntegerValue("MSI")
	gui, _, e3 := ipn.GetStringValue("GUIPath")
	// WiX 1.106.6 may leave the optional GUIPath property empty. The
	// actual uninstall action uses [#ClientGUIx64], verified below.
	return e1 == nil && e2 == nil && (e3 == nil || errors.Is(e3, registry.ErrNotExist)) && official == 1 &&
		strings.EqualFold(strings.TrimSuffix(path, `\`), dir) && (gui == "" ||
		strings.EqualFold(gui, filepath.Join(dir, "tailscale-ipn.exe")))
}

func stockRegistered(ctx context.Context, p windowsfull.TrialPaths) error {
	const code = release.WindowsStock1066Product
	if ctx.Err() != nil || registration(code) != productInstalled || registration(release.WindowsOwnerProduct) != productMissing ||
		!productValues(code, "Tailscale", "Tailscale Inc.", release.WindowsStock1066Package) {
		return errProduct
	}
	dir := filepath.Dir(p.Original)
	if !plainProduct(code) || !standaloneStock(dir) {
		return errManaged
	}
	for _, part := range [][2]string{
		{"{46C4E205-AC5B-484A-99FC-580058FAAC7E}", "tailscaled.exe"},
		{"{D19B2C06-0590-4FE9-9329-51A014EC2C5C}", "tailscale-ipn.exe"},
		{"{D220AAEE-DDFD-4AB3-9F6F-1B6AA7BFB672}", "tailscale.exe"},
		{"{4466BDBD-2B29-437B-B658-65ADAB332A7D}", "wintun.dll"},
	} {
		if !registeredPath(code, part[0], filepath.Join(dir, part[1])) {
			return errProduct
		}
	}
	if !p.VerifiedStockRemoval(ctx) {
		return errProduct
	}
	return ctx.Err()
}

func ownerRegistered(ctx context.Context, p windowsfull.TrialPaths) bool {
	return windowsfull.ManagedRegistration(ctx, p, windowsfull.ManagedOwner, false)
}
