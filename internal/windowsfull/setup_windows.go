package windowsfull

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"io"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

const (
	SetupName          = "Observer-Setup-x64.exe"
	InstallerName      = "Observer-Setup-x64.msi"
	InstallerInventory = "Observer-Setup-x64.cdx.json"
)

// Pin all files in a signed directory before handing an executable to
// Windows. Only the three fixed inventories below may cross this boundary.
func (l *TrialLock) pinRelease(ctx context.Context, dir, version string, key ed25519.PublicKey, names ...string) (map[string][32]byte, error) {
	if l == nil || len(key) != ed25519.PublicKeySize {
		return nil, errTrial
	}
	if err := l.pin(ctx, dir, append(names, release.Sums, release.Manifest, release.Signature)); err != nil {
		return nil, err
	}
	files, err := release.VerifiedFiles(ctx, dir, release.Target{Version: version, Arch: "amd64"}, key)
	if err != nil || len(files) != len(names) {
		return nil, errTrial
	}
	for _, name := range names {
		if _, ok := files[name]; !ok {
			return nil, errTrial
		}
	}
	return files, nil
}

func (l *TrialLock) VerifySetup(ctx context.Context, dir string, key ed25519.PublicKey) error {
	_, err := l.pinRelease(ctx, dir, release.WindowsSetup, key, SetupName, "BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt")
	return err
}

func (l *TrialLock) VerifyInstaller(ctx context.Context, dir string, key ed25519.PublicKey) error {
	files, err := l.pinRelease(ctx, dir, release.WindowsDevelopment, key, InstallerName, InstallerInventory, "BUILD.txt")
	if err != nil {
		return err
	}
	record, err := release.BuildRecord(ctx, dir, files["BUILD.txt"])
	if err != nil || !release.CurrentWindowsBuild(record, release.WindowsDevelopment) ||
		!bytes.Contains(record, []byte("Wintun amd64 pinned and cached Authenticode checks passed at build time.")) {
		return errTrial
	}
	return ctx.Err()
}

// The guard must be the independently verified recovery build with the
// matching trust root, never a renamed read-only or offline test binary.
func (l *TrialLock) VerifyWizard(ctx context.Context, dir string, key ed25519.PublicKey) error {
	files, err := l.pinRelease(ctx, dir, release.WindowsRecovery, key, "BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt", "WinIO-LICENSE.txt", "observer-migrate.exe")
	if err != nil {
		return err
	}
	record, err := release.BuildRecord(ctx, dir, files["BUILD.txt"])
	if err != nil || !bytes.Contains(record, []byte("\n"+release.WindowsWizard+"\n")) ||
		!bytes.Contains(record, []byte("Requires independent release verification and explicit local approval.")) {
		return errTrial
	}
	exe := filepath.Join(dir, "observer-migrate.exe")
	info, err := buildinfo.ReadFile(exe)
	if err != nil || info.GoVersion != "go1.27.4" ||
		!kitBuild(info, "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate", "ts_omit_logtail,observer_migration") {
		return errTrial
	}
	f, err := openTrialFile(exe)
	if err != nil {
		return err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, 32<<20+1))
	if errors.Join(readErr, f.Close()) != nil || len(data) > 32<<20 || sha256.Sum256(data) != files["observer-migrate.exe"] ||
		!bytes.Contains(data, []byte(hex.EncodeToString(key))) {
		return errTrial
	}
	return ctx.Err()
}

// After verifying and pinning a release, match the specific distribution
// in the launcher. The signing key alone may span multiple builds.
func MatchSignature(ctx context.Context, dir string, expected []byte) bool {
	if ctx.Err() != nil || len(expected) != ed25519.SignatureSize {
		return false
	}
	f, err := openTrialFile(filepath.Join(dir, release.Signature))
	if err != nil {
		return false
	}
	actual, e := io.ReadAll(io.LimitReader(f, ed25519.SignatureSize+1))
	return errors.Join(e, f.Close(), ctx.Err()) == nil && bytes.Equal(expected, actual)
}
