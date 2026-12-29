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
	ownerMSI            = windows.NewLazySystemDLL("msi.dll")
	errProduct          = errors.New("unverified Windows Installer ownership")
	errManaged          = errors.New("another installer or policy owns the original installation")
	errHandoff          = errors.New("cannot verify current migration and backups")
	errIdentity         = errors.New("cannot verify preserved network identity")
	errOwnership        = errors.New("independent installation not confirmed")
	errOwnerStage       = errors.New("ownership stage could not be verified")
	errOwnerBusy        = errors.New("another session or application is using the original client")
	errOwnerReboot      = errors.New("Windows file operations pending a reboot")
	errOwnerRebootCheck = errors.New("cannot check pending Windows operations")
)

const (
	productMissing   = windowsfull.ProductMissing
	productInstalled = windowsfull.ProductInstalled
	productUncertain = windowsfull.ProductUncertain
)

type productState = windowsfull.ProductState

func registration(code string) productState { return windowsfull.Registration(code) }

const (
	uninstallRoot = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\`
	stockUpdates  = `SOFTWARE\Tailscale\Updates\Tailscale`
)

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

func optionalZero(k registry.Key, name string) bool {
	value, kind, e := k.GetIntegerValue(name)
	return errors.Is(e, registry.ErrNotExist) || e == nil && kind == registry.DWORD && value == 0
}

// The owner MSI checks MsiSystemRebootPending. Check before interrupting
// the existing service as well. Never read the paths, clear the values or
// make pending work a reason to skip restoration of a failed conversion.
func pendingOwnerFiles(ctx context.Context, get func(string, []byte) (int, uint32, error)) error {
	for _, name := range []string{"PendingFileRenameOperations", "PendingFileRenameOperations2"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, kind, err := get(name, nil)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil || kind != registry.MULTI_SZ || n < 0 || n%2 != 0 {
			return errOwnerRebootCheck
		}
		if n > 0 {
			return errOwnerReboot
		}
	}
	return ctx.Err()
}

func checkOwnershipReboot(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return errOwnerRebootCheck
	}
	state := pendingOwnerFiles(ctx, k.GetValue)
	if k.Close() != nil {
		return errOwnerRebootCheck
	}
	return state
}

func rollbackEnabled() bool {
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, view := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
			k, e := registry.OpenKey(root, `SOFTWARE\Policies\Microsoft\Windows\Installer`, registry.QUERY_VALUE|view)
			if errors.Is(e, registry.ErrNotExist) {
				continue
			}
			if e != nil {
				return false
			}
			ok := optionalZero(k, "DisableRollback")
			if k.Close() != nil || !ok {
				return false
			}
		}
	}
	return true
}

// The direct product is visible. Only the exact, signed 1.104.7 Burn pair
// may have a hidden MSI. Never infer either from ARP display text.
func originalRegistration(dir, version string) (ok bool) {
	code, _ := release.WindowsStockProduct(version)
	bundled := version == release.WindowsStock1047Version
	if code == "" || !rollbackEnabled() {
		return false
	}
	for _, view := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
		if !absentReg(`SOFTWARE\Policies\Tailscale`, view) || !absentReg(stockUpdates, view) && (!bundled || view != registry.WOW64_32KEY) {
			return false
		}
	}
	key, e := registry.OpenKey(registry.LOCAL_MACHINE, uninstallRoot+code, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return false
	}
	defer func() {
		if key.Close() != nil {
			ok = false
		}
	}()
	kind, typ, e := key.GetIntegerValue("WindowsInstaller")
	if e != nil || typ != registry.DWORD || kind != 1 || !optionalZero(key, "NoRemove") {
		return false
	}
	if bundled {
		hidden, typ, err := key.GetIntegerValue("SystemComponent")
		if err != nil || typ != registry.DWORD || hidden != 1 {
			return false
		}
	} else if !optionalZero(key, "SystemComponent") || !bundleAbsent() {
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

func stockRegistered(ctx context.Context, p windowsfull.TrialPaths, version string) error {
	code, packageID := release.WindowsStockProduct(version)
	if ctx.Err() != nil || code == "" || registration(code) != productInstalled ||
		registration(release.WindowsOwnerProduct) != productMissing || registration(windowsfull.CleanProduct) != productMissing ||
		!windowsfull.ProductValues(code, "Tailscale", "Tailscale Inc.", packageID, version) {
		return errProduct
	}
	for _, other := range []string{release.WindowsStock1066Product, release.WindowsStock1047Product} {
		if code != other && registration(other) != productMissing {
			return errProduct
		}
	}
	if !windowsfull.PlainProduct(code) || !originalRegistration(filepath.Dir(p.Original), version) {
		return errManaged
	}
	if version == release.WindowsStock1047Version {
		if err := checkBundle(ctx); err != nil {
			return err
		}
	}
	if !p.VerifiedStockRemoval(ctx, version) {
		return errProduct
	}
	return ctx.Err()
}

func ownerRegistered(ctx context.Context, p windowsfull.TrialPaths) bool {
	return windowsfull.ManagedRegistration(ctx, p, windowsfull.ManagedOwner, false)
}
