//go:build windows && amd64

package windowsfull

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
	"path/filepath"
	"strings"
	"unsafe"
)

var (
	ownerMSI      = windows.NewLazySystemDLL("msi.dll")
	productInfo   = ownerMSI.NewProc("MsiGetProductInfoExW")
	componentPath = ownerMSI.NewProc("MsiGetComponentPathExW")
	listPatches   = ownerMSI.NewProc("MsiEnumPatchesExW")
	errProduct    = errors.New("unverified Windows Installer ownership")
)

const machineContext = 4

type ProductState byte

const (
	ProductMissing ProductState = iota
	ProductInstalled
	ProductUncertain
)

func ReadProduct(code string, scope uintptr, name string) (string, error) {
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

func Registration(code string) ProductState {
	value, e := ReadProduct(code, machineContext, "State")
	if errors.Is(e, windows.ERROR_UNKNOWN_PRODUCT) {
		return ProductMissing
	}
	if e == nil && value == "5" {
		return ProductInstalled
	}
	return ProductUncertain
}

// Do not let MsiConfigureProductEx select a per-user advertisement instead
// of the machine product checked above. Ignore no patches or transforms.
func PlainProduct(code string) bool {
	for _, scope := range []uintptr{1, 2} {
		if _, e := ReadProduct(code, scope, "State"); !errors.Is(e, windows.ERROR_UNKNOWN_PRODUCT) {
			return false
		}
	}
	value, e := ReadProduct(code, machineContext, "Transforms")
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

func componentAt(code, component, expected string, gap bool) bool {
	p, e1 := windows.UTF16PtrFromString(code)
	id, e2 := windows.UTF16PtrFromString(component)
	if e1 != nil || e2 != nil || componentPath.Find() != nil {
		return false
	}
	var actual [1024]uint16
	n := uint32(len(actual))
	state, _, _ := componentPath.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(id)), 0, machineContext,
		uintptr(unsafe.Pointer(&actual[0])), uintptr(unsafe.Pointer(&n)))
	return (state == 3 || gap && state == 2) && n < uint32(len(actual)) && strings.EqualFold(windows.UTF16ToString(actual[:n]), expected)
}

func ProductValues(code, name, publisher, packageID, version string) bool {
	for _, item := range [][2]string{{"Publisher", publisher}, {"InstalledProductName", name}, {"VersionString", version}, {"PackageCode", packageID}} {
		if item[1] == "" {
			continue
		}
		got, e := ReadProduct(code, machineContext, item[0])
		if e != nil || !strings.EqualFold(got, item[1]) {
			return false
		}
	}
	return true
}

func RegisteredPath(code, component, expected string) bool {
	return componentAt(code, component, expected, false)
}

// ManagedKind separates the two disjoint MSI component namespaces. Neither
// can be inferred from a service display name or the absence of Tailscale.
type ManagedKind string

const (
	ManagedOwner ManagedKind = "independent"
	ManagedClean ManagedKind = "clean"
	CleanProduct             = "{D40C3E98-A7C4-4E7B-9C48-61AAAE2112D8}"
	CleanVersion             = "0.0.1"
)

func CleanComponent(name string) string {
	v := sha256.Sum256([]byte("Observer Full x64 development component v1/" + name))
	v[6] = v[6]&15 | 64
	v[8] = v[8]&63 | 128
	return fmt.Sprintf("{%X-%X-%X-%X-%X}", v[:4], v[4:6], v[6:8], v[8:10], v[10:16])
}

func ManagedProduct() ManagedKind {
	o, c := Registration(release.WindowsOwnerProduct), Registration(CleanProduct)
	switch {
	case o == ProductInstalled && c == ProductMissing:
		return ManagedOwner
	case o == ProductMissing && c == ProductInstalled:
		return ManagedClean
	default:
		return ""
	}
}

// ManagedRegistration is read-only. Only recovery of a known two-rename
// transition may see an absent component at its exact registered key path.
func ManagedRegistration(ctx context.Context, p TrialPaths, kind ManagedKind, gap bool) bool {
	if ctx.Err() != nil || kind == "" || ManagedProduct() != kind || Registration(release.WindowsStock1066Product) != ProductMissing ||
		Registration(release.WindowsStock1047Product) != ProductMissing {
		return false
	}
	code, name, version, files, id := CleanProduct, TrialName, CleanVersion, trialPayload, CleanComponent
	if kind == ManagedOwner {
		code, name, version, files, id = release.WindowsOwnerProduct, release.WindowsOwnerName, release.WindowsCoreBase, OwnershipFiles(), release.WindowsOwnerComponent
	}
	if !ProductValues(code, name, "Tailnet Observer", "", version) || !PlainProduct(code) {
		return false
	}
	if gap && TrialLocation(ctx, p.FullDir, true) != "missing" {
		return false
	}
	for _, n := range files {
		if ctx.Err() != nil || !componentAt(code, id(n), filepath.Join(p.FullDir, n), gap) {
			return false
		}
	}
	for _, n := range []string{"tailscaled.exe", "tailscale.exe", "wintun.dll", "tailscale-ipn.exe"} {
		if TrialLocation(ctx, filepath.Join(filepath.Dir(p.Original), n), false) != "missing" {
			return false
		}
	}
	return ctx.Err() == nil
}
