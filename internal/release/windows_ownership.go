package release

import (
	"crypto/sha256"
	"fmt"
)

// WindowsOwnerComponent binds each MSI component to one fixed file name.
func WindowsOwnerComponent(name string) string {
	id := sha256.Sum256([]byte("Observer Full x64 ownership v1/" + name))
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return fmt.Sprintf("{%X-%X-%X-%X-%X}", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

// The ownership MSI is part of the signed setup only. It never installs
// new executables and is not a distributable or a second VPN product.
const (
	WindowsOwnerProduct     = "{CCDB2E67-81E7-4497-8C25-00B390BC8A81}"
	WindowsOwnerUpgrade     = "{22E294BA-FCF3-40FB-8785-29D4E02A2CFC}"
	WindowsOwnerName        = "Tailnet Observer Full"
	WindowsOwnerMSI         = "Observer-Ownership-x64.msi"
	WindowsOwnerStage       = "Tailnet Observer Ownership.stage"
	WindowsStock1066Product = "{0F91E9D6-C8F7-5A76-ACF7-AB6A9DFC1E7D}"
	WindowsStock1066Package = "{FD4E711C-6964-4BAC-B270-52FA016A1524}"
	WindowsStock1066GUI     = "a79c78b2e193d157ce5c3d073cdc8cf3dbcdc32cb272be634eb2c63918f7865b"
	WindowsStock1066CLI     = "fc78417d49bd955197727e1fc9c39ec314982f6320849511d377e3fe8f3cc6ce"

	// Measured from the signed x64 MSI in the 1.104.7 Windows distribution.
	// The outer Burn registration and the inner product are distinct.
	WindowsStock1047Version = "1.104.7"
	WindowsStock1047Product = "{795F9101-3A31-5313-82FC-13CFC9E0FE17}"
	WindowsStock1047Package = "{92B7A47B-DD74-4307-91A7-A7F307010E5D}"
	WindowsStock1047Bundle  = "{AD4872D7-FD95-4DD8-A390-1BE09883198C}"
	WindowsStock1047EXE     = "f56d1bc9b154717dda97dbc5cec5722f42212383d096bca4f3f69dc225da2aa2"
	WindowsStock1047MSI     = "676b5b32fdd1aeaee90d8e8f38e222635b216fbdfbf877bf01cb1d7cda330ec5"
	WindowsStock1047Service = "c2382efe345c13d6e1592d6191118c7ecf7abf8a178d071459926e4094492991"
	WindowsStock1047GUI     = "a9d86321053f50175127ae7af3fb55e87f39d8ef69340f3f59d847b533e68b78"
	WindowsStock1047CLI     = "e10279fa2f34996b93525484f14984e8a1afa5ccf713d234f7db9aa33873b007"
	WindowsStockDriver      = "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce"
)

// Removal is a narrower capability than same-identity migration. Only
// install sources with a measured application and rollback path qualify.
func WindowsStockProduct(version string) (product, pkg string) {
	switch version {
	case "1.106.6":
		return WindowsStock1066Product, WindowsStock1066Package
	case WindowsStock1047Version:
		return WindowsStock1047Product, WindowsStock1047Package
	default:
		return "", ""
	}
}
