//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	ownerMSI      = windows.NewLazySystemDLL("msi.dll")
	productInfo   = ownerMSI.NewProc("MsiGetProductInfoExW")
	componentPath = ownerMSI.NewProc("MsiGetComponentPathExW")
	listPatches   = ownerMSI.NewProc("MsiEnumPatchesExW")
	errProduct    = errors.New("unverified Windows Installer ownership")
	errManaged    = errors.New("another installer or policy owns the original installation")
	errHandoff    = errors.New("cannot verify current migration and backups")
	errIdentity   = errors.New("cannot verify preserved network identity")
	errOwnership  = errors.New("independent installation not confirmed")
	errOwnerStage = errors.New("ownership stage could not be verified")
	errOwnerBusy  = errors.New("another session or application is using the original client")
)

const machineContext = 4

type productState byte

const (
	productMissing productState = iota
	productInstalled
	productUncertain
)

func readProduct(code string, scope uintptr, name string) (string, error) {
	c, e1 := windows.UTF16PtrFromString(code)
	key, e2 := windows.UTF16PtrFromString(name)
	if e1 != nil || e2 != nil || productInfo.Find() != nil {
		return "", errProduct
	}
	var value [512]uint16
	n := uint32(len(value))
	rc, _, _ := productInfo.Call(uintptr(unsafe.Pointer(c)), 0, scope, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&value[0])), uintptr(unsafe.Pointer(&n)))
	if rc != 0 {
		return "", windows.Errno(rc)
	}
	if n >= uint32(len(value)) {
		return "", errProduct
	}
	return windows.UTF16ToString(value[:n]), nil
}

func registration(code string) productState {
	value, e := readProduct(code, machineContext, "State")
	if errors.Is(e, windows.ERROR_UNKNOWN_PRODUCT) {
		return productMissing
	}
	if e == nil && value == "5" {
		return productInstalled
	}
	return productUncertain
}

// Do not let MsiConfigureProductEx select a per-user advertisement instead
// of the machine product checked above. Ignore no patches or transforms.
func plainProduct(code string) bool {
	for _, scope := range []uintptr{1, 2} {
		if _, e := readProduct(code, scope, "State"); !errors.Is(e, windows.ERROR_UNKNOWN_PRODUCT) {
			return false
		}
	}
	value, e := readProduct(code, machineContext, "Transforms")
	if e != nil && !errors.Is(e, windows.ERROR_UNKNOWN_PROPERTY) || value != "" {
		return false
	}
	if listPatches.Find() != nil {
		return false
	}
	ptr, e := windows.UTF16PtrFromString(code)
	if e != nil {
		return false
	}
	var patch, product [39]uint16
	var target uint32
	rc, _, _ := listPatches.Call(uintptr(unsafe.Pointer(ptr)), 0, machineContext, 15, 0,
		uintptr(unsafe.Pointer(&patch[0])), uintptr(unsafe.Pointer(&product[0])), uintptr(unsafe.Pointer(&target)), 0, 0)
	return windows.Errno(rc) == windows.ERROR_NO_MORE_ITEMS
}

func registeredPath(code, component, expected string) bool {
	p, e1 := windows.UTF16PtrFromString(code)
	id, e2 := windows.UTF16PtrFromString(component)
	if e1 != nil || e2 != nil || componentPath.Find() != nil {
		return false
	}
	var actual [1024]uint16
	n := uint32(len(actual))
	state, _, _ := componentPath.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(id)), 0, machineContext,
		uintptr(unsafe.Pointer(&actual[0])), uintptr(unsafe.Pointer(&n)))
	return state == 3 && n < uint32(len(actual)) && strings.EqualFold(windows.UTF16ToString(actual[:n]), expected)
}

func productValues(code, name, publisher, packageID string) bool {
	for _, item := range [][2]string{{"Publisher", publisher}, {"InstalledProductName", name}, {"VersionString", release.WindowsCoreBase}, {"PackageCode", packageID}} {
		if item[1] == "" {
			continue
		}
		got, e := readProduct(code, machineContext, item[0])
		if e != nil || !strings.EqualFold(got, item[1]) {
			return false
		}
	}
	return true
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
	const code = release.WindowsOwnerProduct
	if ctx.Err() != nil || registration(code) != productInstalled || registration(release.WindowsStock1066Product) != productMissing ||
		!productValues(code, release.WindowsOwnerName, "Tailnet Observer", "") || !plainProduct(code) {
		return false
	}
	for _, name := range windowsfull.OwnershipFiles() {
		if ctx.Err() != nil || !registeredPath(code, release.WindowsOwnerComponent(name), filepath.Join(p.FullDir, name)) {
			return false
		}
	}
	for _, name := range []string{"tailscaled.exe", "tailscale.exe", "wintun.dll", "tailscale-ipn.exe"} {
		if windowsfull.TrialLocation(ctx, filepath.Join(filepath.Dir(p.Original), name), false) != "missing" {
			return false
		}
	}
	return ctx.Err() == nil
}
