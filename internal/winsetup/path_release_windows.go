package winsetup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

// This installer consumes the two pinned inventories plus an independent
// maintenance program compiled only after the Full signature is verified.
const (
	prior25eRecovery = "4d54decee1a7370827cf6e370b8cb37b91e13fa1eafe9d252f5a8a1e0737fb2d"
	targetMSI        = "a031018ed4d75ad2b32794106ed41c0d580a06e92ab5a0a808ac6a0d4ec1f5ce"
	targetRecovery   = "8d7ba5e62f72551b870393d8fc634d5a1f7a56b16307a33264042685ec0e6a63"
)

// Called only after VerifyMaintenance pins and authenticates the release.
// Reject an older, correctly signed operator for another generation.
func matchesMaintenance(ctx context.Context, dir string) bool {
	if ctx.Err() != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "BUILD.txt"))
	const label = "\nManaged Full inventories: "
	return err == nil && ctx.Err() == nil && bytes.Count(b, []byte("\nManaged Full inventories:")) == 1 &&
		bytes.Contains(b, []byte(label+windowsupdate.Full+"/"+windowsupdate.Clean+"\n"))
}
