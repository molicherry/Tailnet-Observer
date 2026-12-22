package windowsfull

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestTrialLockAndInventory(t *testing.T) {
	dir := t.TempDir()
	p := TrialPaths{Original: filepath.Join(dir, "tailscaled.exe")}
	if err := os.WriteFile(p.Original, []byte("synthetic image"), 0600); err != nil {
		t.Fatal(err)
	}
	lock := new(TrialLock)
	t.Cleanup(func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	})
	if lock.PinOriginal(t.Context(), p) != nil || lock.PinOriginal(t.Context(), p) != nil || len(lock.files) != 2 {
		t.Fatal("fixed image failed verification")
	}
	if err := os.WriteFile(p.Original, []byte("replacement"), 0600); err == nil {
		t.Fatal("write during verification")
	}
	if err := os.Rename(p.Original, filepath.Join(dir, "moved")); err == nil {
		t.Fatal("rename during verification")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Original, []byte("after verification"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p.Original, filepath.Join(dir, "alternate")); err != nil {
		t.Fatal(err)
	}
	if lock.PinOriginal(t.Context(), p) == nil {
		t.Fatal("multiple names for original image")
	}
	files := map[string][32]byte{}
	for _, file := range trialPayload {
		files[file] = sha256.Sum256([]byte(file))
	}
	a, err := trialInventory(files)
	if err != nil || a == "" {
		t.Fatal(err)
	}
	files["BUILD.txt"] = sha256.Sum256([]byte("other"))
	if b, e := trialInventory(files); e != nil || a == b {
		t.Fatal("inventory did not bind bytes")
	}
	files["additional.exe"] = [32]byte{}
	if _, err := trialInventory(files); err == nil {
		t.Fatal("extra artifact")
	}
	delete(files, "BUILD.txt")
	if _, err := trialInventory(files); err == nil {
		t.Fatal("substitution")
	}
}

func TestTrialBuildTags(t *testing.T) {
	info := &debug.BuildInfo{Path: "tailscale.com/cmd/tailscaled", Settings: []debug.BuildSetting{
		{Key: "GOOS", Value: "windows"}, {Key: "GOARCH", Value: "amd64"}, {Key: "CGO_ENABLED", Value: "0"},
		{Key: "-trimpath", Value: "true"}, {Key: "-tags", Value: release.WindowsTrialTags},
	}}
	if !isFullBuild(info) {
		t.Fatal("isolated Full not recognized")
	}
	info.Settings[4].Value = release.WindowsPreserveTags
	if !isFullBuild(info) || kitBuild(info, info.Path, release.WindowsTrialTags) {
		t.Fatal("same-device Full not independently identified")
	}
	info.Settings[4].Value += ",observer_migration"
	if isFullBuild(info) {
		t.Fatal("mixed migration tags")
	}
	info.Settings[4].Value = "ts_omit_logtail,observer_migration"
	if isFullBuild(info) {
		t.Fatal("recovery tool accepted as core")
	}
}
