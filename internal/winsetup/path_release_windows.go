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
	prior25eRecovery    = "4d54decee1a7370827cf6e370b8cb37b91e13fa1eafe9d252f5a8a1e0737fb2d"
	targetMSI           = "a031018ed4d75ad2b32794106ed41c0d580a06e92ab5a0a808ac6a0d4ec1f5ce"
	targetRecovery      = "14cdda25f19ba3c5c745a4e5cb6488b4315c402ce41490be96fdb8e062ca981b"
	targetMaintenance   = "b2b7c7bf2edcd30cfceb6c09827098bbe6a28edf5a5f731dad1678212d2419f7"
	prior25iRecovery    = "695a670a488aa460ffcca458efe74eac1e7cae8c209657b599dcc3918ed38ff2"
	prior25hRecovery    = "8d7ba5e62f72551b870393d8fc634d5a1f7a56b16307a33264042685ec0e6a63"
	prior25hMaintenance = "88c0727498f9cd25bb2fb8301d35e7cd8d60243135b0a321fa2f20ef27b20e48"
	prior25hFull        = "ae1d72a8bf0a21f5958fa7ccdaec7e48a34651624557629e0c3d378833192c93"
)

// Existing transactions keep their own signed guard. Never accept this
// exception in CheckPayload, when publishing a guard, or for a new core.
func previousCollectorGuard(p windowsfull.TrialPaths, evidence recoveryEvidence, digest string) (generation, bool) {
	if p.FullDir == "" || windowsupdate.Full != prior25hFull {
		return currentKit, false
	}
	base := p == p.RecoverySlot(false) && (evidence == preparedOnly || evidence == journalPresent)
	if !base && !(p == p.CollectorSlot() && evidence == journalPresent) {
		return currentKit, false
	}
	switch digest {
	case prior25hRecovery:
		return guard25h, true
	case prior25iRecovery:
		return guard25i, true
	}
	return currentKit, false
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
