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
	pathMSI      = "d73722d110fbac03dc9e631601de938dddd206aae9c43550985e8262d2acaaba"
	pathRecovery = "1108024144e2cd1e56f9d418f7a9300542fe621a5e84ce5ed3f244058338b626"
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
