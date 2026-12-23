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
)
