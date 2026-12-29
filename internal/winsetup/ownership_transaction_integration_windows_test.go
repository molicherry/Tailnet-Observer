//go:build windows && amd64 && integration && observer_empty_msi

package winsetup

import (
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// Use only on an idle Windows Installer. Exercise the real transaction and
// change-of-owner event on one OS thread. No product is opened or changed.
func TestOwnershipEmptyTransactionHandles(t *testing.T) {
	for _, commit := range []bool{false, true, false, true} {
		tx := msiTransaction{path: "unused", original: release.WindowsStock1047Version}
		if err := tx.start(); err != nil {
			t.Fatal(err)
		}
		endErr := tx.end(commit)
		consumed := tx.finished && tx.handle == 0 && tx.lost != 0 && !tx.owned()
		closeErr := tx.close()
		if endErr != nil || !consumed || closeErr != nil || tx.lost != 0 || tx.handle != 0 {
			t.Fatalf("commit=%t end=%v consumed=%t close=%v", commit, endErr, consumed, closeErr)
		}
	}
}
