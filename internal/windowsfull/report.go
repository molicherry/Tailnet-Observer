// Package windowsfull implements the offline G04 checks and Windows SCM host.
package windowsfull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Report distinguishes local evidence from actual VPN readiness. No identity,
// file contents, paths or credentials are included in its JSON representation.
type Report struct {
	WindowsBuild uint32 `json:"windows_build"`
	NativeArch   string `json:"native_arch"`
	BinaryArch   string `json:"binary_arch"`
	X64Baseline  bool   `json:"windows_10_11_x64_target"`
	WintunDigest string `json:"wintun_0_14_1_sha256"`
	Signature    string `json:"wintun_signature"`
	VPNBackend   string `json:"vpn_backend"`
	Ready        bool   `json:"ready"`
}

// These are the per-DLL pins in test/phase0/g04-windows-full/REPORT.md, not
// the SHA-256 of the zip. Matching bytes do not replace signature validation.
type dllPin struct {
	size   int64
	digest string
}

var wintun = map[string]dllPin{
	"amd64": {427552, "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce"},
	"arm64": {222488, "f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80"},
}

// MatchesPinnedWintun binds an inventory entry to the reviewed DLL data.
// Authenticity is a separate check performed on the staged file.
func MatchesPinnedWintun(arch string, size int64, sum [sha256.Size]byte) bool {
	pin, ok := wintun[arch]
	return ok && pin.size == size && hex.EncodeToString(sum[:]) == pin.digest
}

// Read only the adjacent regular file. Never search PATH, load the DLL or
// follow links out of the installation directory. Bound reads even on replacement.
func inspectDLL(ctx context.Context, dir string, pin dllPin) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if pin.size == 0 {
		return "unsupported_arch", nil
	}
	const name = "wintun.dll"
	info, err := os.Lstat(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "missing", nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "unreadable", nil
	}
	if info.Size() != pin.size {
		return "mismatch", nil
	}
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		return "unreadable", nil
	}
	hash := sha256.New()
	n, readErr := io.Copy(hash, io.LimitReader(f, pin.size+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return "unreadable", nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if n != pin.size || hex.EncodeToString(hash.Sum(nil)) != pin.digest {
		return "mismatch", nil
	}
	return "match", nil
}
