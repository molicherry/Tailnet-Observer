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
	SetupName          = release.SetupName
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

// VerifySetupFile is the only customer launch path. Hold the one image
// against deletion and replacement. Nothing beside the installer is read.
func (l *TrialLock) VerifySetupFile(ctx context.Context, path string, key ed25519.PublicKey) error {
	if l == nil || filepath.Base(path) != SetupName || len(key) != ed25519.PublicKeySize ||
		originalLocation(ctx, path, false) != "present" {
		return errTrial
	}
	f, err := openTrialFile(path)
	if err != nil {
		return errTrial
	}
	l.files = append(l.files, f)
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return errTrial
	}
	return release.VerifySetupFile(ctx, f, st.Size(), key)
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
	return l.verifyWizard(ctx, dir, key, revisionWizard)
}

// VerifyStableWizard verifies the 14-release operator from before
// measured stock revisions. It can still service its original trials.
func (l *TrialLock) VerifyStableWizard(ctx context.Context, dir string, key ed25519.PublicKey) error {
	return l.verifyWizard(ctx, dir, key, stableWizard)
}

// VerifyPreviousWizard applies the same release and executable checks, but
// only to the preceding operator. The launcher must also pin its exact
// signature and matching Full before offering a new trial with that operator.
func (l *TrialLock) VerifyPreviousWizard(ctx context.Context, dir string, key ed25519.PublicKey) error {
	return l.verifyWizard(ctx, dir, key, previousWizard)
}

func matchesOriginalRecord(record []byte, previous bool) bool {
	count := bytes.Count(record, []byte("\nSame-device originals:"))
	if previous {
		return count == 0
	}
	return count == 1 && bytes.Contains(record, []byte("\n"+release.WindowsWizard+"\n"+release.WindowsOriginalRecord()+"\n"))
}

type wizardGeneration uint8

const (
	previousWizard wizardGeneration = iota
	stableWizard
	revisionWizard
)

func wizardRecord(record []byte, generation wizardGeneration) bool {
	if bytes.Count(record, []byte("\n"+release.WindowsWizard+"\n")) != 1 ||
		!matchesOriginalRecord(record, generation == previousWizard) {
		return false
	}
	count := bytes.Count(record, []byte("\nStock x64 revision:"))
	pairs := bytes.Count(record, []byte("\nPrepared x64 manifest pairs:"))
	switch generation {
	case previousWizard, stableWizard:
		return count == 0 && pairs == 0
	case revisionWizard:
		return count == 1 && pairs == 1 && bytes.Contains(record, []byte("\n"+release.WindowsOriginalRecord()+"\n"+release.WindowsRevisionRecord+"\n"+release.WindowsPreparedRecord+"\n"))
	}
	return false
}

// Recovery records include the compiler reported by debug/buildinfo.
// Require one canonical value and bind it to the pinned executable.
func recoveryCompiler(record []byte, version string, generation wizardGeneration) bool {
	if version != release.WindowsLegacyGo && (generation != revisionWizard || version != release.WindowsGo) {
		return false
	}
	return bytes.Count(record, []byte("\ngo\t")) == 1 &&
		bytes.Contains(record, []byte("\ngo\t"+version+"\npath\tgithub.com/molicherry/Tailnet-Observer/cmd/observer-migrate\n"))
}

func (l *TrialLock) verifyWizard(ctx context.Context, dir string, key ed25519.PublicKey, generation wizardGeneration) error {
	files, err := l.pinRelease(ctx, dir, release.WindowsRecovery, key, "BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt", "WinIO-LICENSE.txt", "observer-migrate.exe")
	if err != nil {
		return err
	}
	record, err := release.BuildRecord(ctx, dir, files["BUILD.txt"])
	if err != nil || !wizardRecord(record, generation) ||
		!bytes.Contains(record, []byte("Requires independent release verification and explicit local approval.")) {
		return errTrial
	}
	exe := filepath.Join(dir, "observer-migrate.exe")
	info, err := buildinfo.ReadFile(exe)
	if err != nil || !recoveryCompiler(record, info.GoVersion, generation) ||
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

// ApprovedPreparedPair is an additional constraint on two already signed
// and pinned inventories. Never use it in lieu of verifying either release.
func ApprovedPreparedPair(ctx context.Context, full, recovery string) bool {
	return release.ApprovedWindowsPair(ManifestDigest(ctx, full), ManifestDigest(ctx, recovery))
}

// ManifestDigest identifies a release only after its signature and complete
// file inventory have been checked under a TrialLock.
func ManifestDigest(ctx context.Context, dir string) string {
	f, err := openTrialFile(filepath.Join(dir, release.Manifest))
	if err != nil {
		return ""
	}
	data, e := io.ReadAll(io.LimitReader(f, 4097))
	if errors.Join(e, f.Close(), ctx.Err()) != nil || len(data) > 4096 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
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
