package main

import (
	"context"
	"debug/pe"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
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

func TestWindowsImageChecksFollowMainPackage(t *testing.T) {
	// The GUI is staged under an absolute path on Windows x64. Neither
	// staging nor a coincidentally named source directory changes its role.
	staged := filepath.Join(t.TempDir(), "desktop")
	for _, c := range components("fixture", true) {
		want := uint16(pe.IMAGE_SUBSYSTEM_WINDOWS_CUI)
		if c.file == "Observer-Desktop.exe" {
			want = pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
		}
		localAPI := c.file == "Observer-Desktop.exe" || c.file == "observer-agent-full.exe"
		for _, dir := range []string{c.dir, staged, "desktop", pinned.Integration} {
			c.dir = dir
			if c.subsystem() != want || c.needsLocalAPI() != localAPI {
				t.Errorf("unexpected image checks for %s in %s", c.file, dir)
			}
		}
	}
}

func TestDevelopmentVersionStamps(t *testing.T) {
	if pinned.WindowsRevision != release.WindowsRevision || pinned.OfficialRevision != ingest.FullRevision || pinned.WindowsRevision == pinned.OfficialRevision {
		t.Fatal("release pins differ")
	}
	if pinned.WindowsRevision != ingest.WindowsFullRevision {
		t.Fatal("telemetry and build pins differ")
	}
	if pinned.WindowsModule != "tailscale.com@v"+release.WindowsCoreBase || devVersion != "v0.0.0-dev" {
		t.Fatal("unreviewed Windows release baseline")
	}
	for _, c := range components("fixture", true) {
		want := "-s -w"
		switch c.file {
		case "tailscale.exe", "tailscaled.exe":
			want += " -X tailscale.com/version.shortStamp=1.106.6-dev" +
				" -X tailscale.com/version.longStamp=1.106.6-dev-observer-full" +
				" -X tailscale.com/version.gitCommitStamp=" + pinned.WindowsRevision
		case "Observer-Desktop.exe":
			want += " -H=windowsgui"
		}
		if linkerFlags(c) != want {
			t.Errorf("wrong version metadata for %s", c.file)
		}
	}
}

func TestWindowsAgentModuleIsSeparate(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	path, err := pinned.WindowsAgentModule(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		path: "tailscale.com v1.106.6\n",
		strings.TrimSuffix(path, ".mod") + ".sum":   "tailscale.com v1.106.6 " + pinned.WindowsSum,
		filepath.Join(pinned.Integration, "go.mod"): "tailscale.com v1.106.4",
		"desktop/go.mod": "tailscale.com v1.106.6",
		"upstream/tailscale/" + pinned.WindowsRevisionPatch: "+\tout := observerFullSnapshot{Revision: \"" + pinned.WindowsRevision + "\"",
	} {
		data, err := os.ReadFile(name)
		if err != nil || !strings.Contains(string(data), want) {
			t.Fatal("unexpected dependency or frame pin", name, err)
		}
	}
}
