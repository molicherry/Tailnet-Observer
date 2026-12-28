//go:build windows && amd64 && integration && observer_trial_release

package windowsfull

import (
	"bytes"
	"crypto/ed25519"
	"debug/buildinfo"
	"encoding/hex"
	"flag"
	"io"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

var (
	releaseRoot     = flag.String("migration-release-root", "", "absolute path to the unpacked signed pair")
	preserveRelease = flag.Bool("preserve-release", false, "require the same-device candidate")
	releaseKey      = flag.String("migration-release-public", "", "independently obtained Ed25519 public key in hex")
)

// Verify the actual delivery bytes before staging, without starting any
// executable in the archive or accessing an existing VPN installation.
func TestWindowsMigrationRelease(t *testing.T) {
	ctx := t.Context()
	key, err := hex.DecodeString(*releaseKey)
	if err != nil || len(key) != ed25519.PublicKeySize || !filepath.IsAbs(*releaseRoot) {
		t.Fatal("explicit trust anchor and absolute kit root required")
	}
	var pins TrialLock
	defer func() {
		if err := pins.Close(); err != nil {
			t.Error(err)
		}
	}()
	paths := TrialPaths{FullDir: filepath.Join(*releaseRoot, "Full")}
	verify := func() (string, error) {
		if *preserveRelease {
			measurement, _, err := pins.VerifyPreservedTrial(ctx, paths, key)
			return measurement, err
		}
		return pins.VerifyTrial(ctx, paths, key)
	}
	full, err := verify()
	if err != nil || len(full) != 64 {
		t.Fatal("signed trial failed the runtime identity and driver checks", err)
	}
	checkFullSecurityHandles(t, &pins, paths.FullDir)
	dir := filepath.Join(*releaseRoot, "Recovery")
	programs := []string{"BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt", "WinIO-LICENSE.txt", "observer-migrate.exe"}
	if err := pins.pin(ctx, dir, append(programs, release.Manifest, release.Signature, release.Sums)); err != nil {
		t.Fatal("recovery files could not be pinned", err)
	}
	recovery := release.Target{Version: release.WindowsRecovery, Arch: "amd64"}
	files, err := release.VerifiedFiles(ctx, dir, recovery, key)
	if err != nil || len(files) != len(programs) {
		t.Fatal("unexpected recovery inventory", err)
	}
	for _, name := range programs {
		if _, ok := files[name]; !ok {
			t.Fatal("missing signed recovery member")
		}
	}
	exe := filepath.Join(dir, "observer-migrate.exe")
	record, err := release.BuildRecord(ctx, dir, files["BUILD.txt"])
	if err != nil {
		t.Fatal("missing recovery provenance", err)
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil || !recoveryCompiler(record, info.GoVersion, revisionWizard) ||
		!kitBuild(info, "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate", "ts_omit_logtail,observer_migration") {
		t.Fatal("wrong recovery build")
	}
	// The builder links the canonical public hex into main.trialPublicKey.
	// This catches a signed but offline-only recovery binary before copying it.
	f, err := openTrialFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	content, readErr := io.ReadAll(io.LimitReader(f, (32<<20)+1))
	if closeErr := f.Close(); readErr != nil || closeErr != nil || len(content) > 32<<20 ||
		!bytes.Contains(content, []byte(hex.EncodeToString(key))) {
		t.Fatal("release public key missing from recovery image")
	}
	if release.Verify(ctx, paths.FullDir, recovery, key) == nil ||
		release.Verify(ctx, dir, release.Target{Version: release.WindowsPreserve, Arch: "amd64"}, key) == nil ||
		release.Verify(ctx, dir, release.Target{Version: release.WindowsMigration, Arch: "amd64"}, key) == nil {
		t.Fatal("accepted an exchanged release target")
	}
	again, err := verify()
	if err != nil || again != full {
		t.Fatal("full identity changed during recovery verification", err)
	}
}
