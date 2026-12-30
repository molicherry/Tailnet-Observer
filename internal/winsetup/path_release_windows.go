package winsetup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

// This installer consumes the two pinned inventories plus an independent
// maintenance program compiled only after the Full signature is verified.
const (
	prior25eRecovery = "4d54decee1a7370827cf6e370b8cb37b91e13fa1eafe9d252f5a8a1e0737fb2d"
	targetMSI        = "a031018ed4d75ad2b32794106ed41c0d580a06e92ab5a0a808ac6a0d4ec1f5ce"
	targetRecovery   = "695a670a488aa460ffcca458efe74eac1e7cae8c209657b599dcc3918ed38ff2"
	prior25hRecovery = "8d7ba5e62f72551b870393d8fc634d5a1f7a56b16307a33264042685ec0e6a63"
	prior25hFull     = "ae1d72a8bf0a21f5958fa7ccdaec7e48a34651624557629e0c3d378833192c93"
)

// Existing transactions keep their own signed guard. Never accept this
// exception in CheckPayload, when publishing a guard, or for a new core.
func prior25hSlot(p windowsfull.TrialPaths, evidence recoveryEvidence, digest string) bool {
	if p.FullDir == "" || digest != prior25hRecovery || windowsupdate.Full != prior25hFull {
		return false
	}
	return (p == p.RecoverySlot(false) && (evidence == preparedOnly || evidence == journalPresent)) ||
		(p.UsesRefreshRecovery() && evidence == journalPresent)
}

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
