package windowsfull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSignatureClassification(t *testing.T) {
	if signatureResult(nil) != "verified_cached" || signatureResult(syscall.Errno(windows.CRYPT_E_REVOCATION_OFFLINE)) != "revocation_unknown" || signatureResult(syscall.Errno(windows.CERT_E_UNTRUSTEDROOT)) != "untrusted" || signatureResult(errors.New("unknown")) != "untrusted" {
		t.Fatal("unverified signature accepted")
	}
}

func TestUnsignedFileCannotPass(t *testing.T) {
	dir := t.TempDir()
	data := []byte("synthetic, not a driver")
	path := filepath.Join(dir, "wintun.dll")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	pin := dllPin{int64(len(data)), hex.EncodeToString(sum[:])}
	if d, s, err := verifyPinned(t.Context(), dir, pin); err != nil || d != "match" || s != "untrusted" {
		t.Fatal("unsigned file", d, s, err)
	}
	if d, s, err := inspectDriver(t.Context(), dir, "amd64"); err != nil || d != "mismatch" || s != "not_checked" {
		t.Fatal("unexpected file reached WinTrust")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := verifyPinned(ctx, dir, pin); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled inspection")
	}
}
