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
	targetMSI        = "91d0d9cb59076d30336e95d6dbf22e9238a486dccf7630f1a00bb65609b5b7c3"
	targetRecovery   = "d0878609521332e27edf7e0f192d5ee5d7253b72fb544cd214d8967f851b6a4d"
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
