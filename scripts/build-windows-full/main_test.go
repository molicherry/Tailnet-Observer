package main

import (
	"context"
	"debug/pe"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func TestKitTargets(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("build", "existing"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "../a", "a/b", "a\\b", ".", "C:/a", "existing", "a.exe", strings.Repeat("a", 65)} {
		if _, err := target(name, "amd64"); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for arch, kind := range map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64} {
		name, err := target("dev_1-2", arch)
		if err != nil || name != filepath.Join("build", "dev_1-2") || machine(arch) != kind {
			t.Fatalf("invalid %s", arch)
		}
	}
	if _, err := target("x", "386"); err == nil {
		t.Fatal("32-bit kit")
	}
	for _, v := range []struct {
		arch string
		gui  bool
	}{{"arm64", true}, {"amd64", false}} {
		if err := build(context.Background(), "test", v.arch, v.gui, "sample.zip"); err == nil || !strings.Contains(err.Error(), "MSI requires") {
			t.Fatal("invalid MSI platform")
		}
	}
}

func TestKitComponents(t *testing.T) {
	if len(components("fixture", false)) != 4 {
		t.Fatal("headless build")
	}
	set := components("fixture", true)
	if len(set) != 5 || set[0].tags != "ts_omit_logtail,observer_full" || set[2].tags != "ts_omit_logtail,observer_windows_full" || set[4].dir != "desktop" || set[4].tags != "desktop,production,ts_omit_logtail" {
		t.Fatal("Full kit build tags")
	}
	seen := map[string]bool{}
	for _, c := range set {
		if seen[c.file] || !strings.HasSuffix(c.file, ".exe") || !strings.Contains(c.tags, "ts_omit_logtail") {
			t.Errorf("unexpected executable %s", c.file)
		}
		seen[c.file] = true
	}
}

func TestDevelopmentVersionStamps(t *testing.T) {
	if pinned.OfficialModule != "tailscale.com@v"+release.WindowsCoreBase || devVersion != "v0.0.0-dev" {
		t.Fatal("unreviewed Windows release baseline")
	}
	for _, c := range components("fixture", true) {
		want := "-s -w"
		switch c.file {
		case "tailscale.exe", "tailscaled.exe":
			want += " -X tailscale.com/version.shortStamp=1.106.4-dev" +
				" -X tailscale.com/version.longStamp=1.106.4-dev-observer-full" +
				" -X tailscale.com/version.gitCommitStamp=" + pinned.OfficialRevision
		case "Observer-Desktop.exe":
			want += " -H=windowsgui"
		}
		if linkerFlags(c) != want {
			t.Errorf("wrong version metadata for %s", c.file)
		}
	}
}
