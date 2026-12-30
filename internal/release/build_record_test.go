package release

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentWindowsBuild(t *testing.T) {
	const patch = "Patch aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  "
	header := func(version string) string {
		data := "Tailnet Observer Windows Full amd64 " + version + "\nPrivate development build. Unsigned. Fixture.\nToolchain go1.27.4\nUpstream tailscale.com@v" + WindowsCoreBase +
			"\nRevision " + WindowsRevision + "\nModule " + WindowsModuleSum + "\nCore and CLI " + WindowsCoreLong + " (" + WindowsCoreShort + ")\n" +
			patch + "0001-magicsock-observer-hooks.patch\n" + patch + "0002-linux-full-localapi.patch\n" + patch + "0003-windows-isolated-migration.patch\n"
		if version == WindowsPreserve {
			data += patch + "0004-windows-preserve-identity.patch\n"
		}
		return data + patch + "0005-windows-full-revision.patch\n\ntailscaled.exe\n"
	}
	for _, v := range []string{WindowsDevelopment, WindowsMigration, WindowsPreserve} {
		h := header(v)
		passive := strings.Replace(h, "\n\ntailscaled", "\n"+patch+"0006-passive-quality.patch\n"+patch+"wireguard-go/0001-passive-receive.patch\n\ntailscaled", 1)
		relay := strings.Replace(passive, patch+"wireguard-go/", patch+"0007-observed-relays.patch\n"+patch+"wireguard-go/", 1)
		choice := strings.Replace(relay, "\n\ntailscaled", "\n"+patch+"0013-full-private-path.patch\n\ntailscaled", 1)
		network := strings.Replace(choice, "\n\ntailscaled", "\n"+patch+"0014-cached-network.patch\n\ntailscaled", 1)
		progress := strings.Replace(network, "\n\ntailscaled", "\n"+patch+"0015-path-progress.patch\n\ntailscaled", 1)
		secure := strings.Replace(progress, "\n\ntailscaled", "\n"+patch+"0016-security-deps.patch\n\ntailscaled", 1)
		secure = strings.Replace(secure, WindowsLegacyGo, WindowsGo, 1)
		secure = strings.Replace(secure, "\n\ntailscaled", "\n"+patch+"0017-path-failback.patch\n\ntailscaled", 1)
		background := strings.Replace(secure, "\n\ntailscaled", "\n"+patch+"0019-windows-background-feed.patch\n\ntailscaled", 1)
		if WindowsBuildToolchain([]byte(background), v) != WindowsGo ||
			WindowsBuildToolchain([]byte(secure), v) != WindowsGo ||
			WindowsBuildToolchain([]byte(progress), v) != WindowsLegacyGo ||
			WindowsBuildToolchain([]byte(choice), v) != WindowsLegacyGo {
			t.Fatal("expected exact toolchain for each supported build")
		}
		for _, changed := range []string{
			strings.Replace(background, WindowsGo, WindowsLegacyGo, 1),
			strings.Replace(background, "0019-windows-background-feed", "0019-other", 1),
			strings.Replace(background, patch+"0017-path-failback.patch\n", "", 1),
			strings.NewReplacer("0019-windows-background-feed", "0017-path-failback", "0017-path-failback", "0019-windows-background-feed").Replace(background),
			strings.Replace(secure, WindowsGo, WindowsLegacyGo, 1),
			strings.Replace(secure, WindowsGo, "go1.27.50", 1),
			strings.Replace(choice, WindowsLegacyGo, WindowsGo, 1),
			strings.Replace(secure, patch+"0015-path-progress.patch\n", "", 1),
			strings.Replace(secure, "0016-security-deps", "0016-other", 1),
			strings.Replace(secure, patch+"0016-security-deps.patch\n", "", 1),
			strings.Replace(secure, patch+"0017-path-failback.patch\n", "", 1),
			strings.Replace(secure, "0017-path-failback", "0017-other", 1),
			strings.NewReplacer("0016-security-deps", "0017-path-failback", "0017-path-failback", "0016-security-deps").Replace(secure),
			strings.Replace(strings.Replace(secure, patch+"0017-path-failback.patch\n", "", 1), WindowsGo, WindowsLegacyGo, 1),
			strings.Replace(secure, "0015-path-progress", "0016-security-deps", 1),
			secure + patch + "0016-security-deps.patch\n",
		} {
			if CurrentWindowsBuild([]byte(changed), v) {
				t.Fatal("accepted mixed security generation")
			}
		}
		if !CurrentWindowsBuild([]byte(progress), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(progress, patch+"0014-cached-network.patch\n", "", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(progress, "0015-path-progress", "0015-other", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(progress, "0015-path-progress", "0014-cached-network", 1)), v) {
			t.Fatal("expected path progress after cached network")
		}
		if !CurrentWindowsBuild([]byte(network), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(network, patch+"0013-full-private-path.patch\n", "", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(network, "0014-cached-network", "0014-other", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(network, "0014-cached-network", "0013-full-private-path", 1)), v) {
			t.Fatal("expected the cached network patch only after the complete private path chain", v)
		}
		if !CurrentWindowsBuild([]byte(choice), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(choice, patch+"0007-observed-relays.patch\n", "", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(choice, "0013-full-private-path", "0013-other", 1)), v) {
			t.Fatal("expected exactly the ordered Full path patches", v)
		}
		if !CurrentWindowsBuild([]byte(relay), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(relay, patch+"0006-passive-quality.patch\n", "", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(relay, "0007-observed-relays", "0007-other", 1)), v) {
			t.Fatal("expected ordered relay observation patch", v)
		}
		if !CurrentWindowsBuild([]byte(passive), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(passive, patch+"0006-passive-quality.patch\n", "", 1)), v) ||
			CurrentWindowsBuild([]byte(strings.Replace(passive, "wireguard-go/", "other/", 1)), v) {
			t.Fatal("expected exactly the paired passive observation patches", v)
		}
		if !CurrentWindowsBuild([]byte(h), v) {
			t.Fatal(v)
		}
		for _, bad := range []string{
			strings.Replace(h, "amd64", "arm64", 1),
			strings.Replace(h, WindowsCoreBase, "1.106.4", 1),
			strings.Replace(h, WindowsRevision, "old", 1),
			strings.Replace(h, WindowsModuleSum, "unexpected", 1),
			strings.Replace(h, "0005-", "0004-", 1),
			strings.Replace(h, patch, "Patch bad  ", 1),
			strings.Replace(h, "0003-", "0002-", 1),
			h + "Revision " + WindowsRevision + "\n",
			h + patch + "0004-windows-preserve-identity.patch\n",
			"arbitrary\n" + h,
		} {
			if CurrentWindowsBuild([]byte(bad), v) {
				t.Fatal("wrong provenance", v)
			}
		}
	}
	for _, v := range []string{WindowsSetup, WindowsPreview, WindowsRecovery, ""} {
		if CurrentWindowsBuild([]byte(header(v)), v) {
			t.Fatal("not a supported core")
		}
	}
	wrong := strings.Replace(header(WindowsPreserve), WindowsPreserve, WindowsMigration, 1)
	if CurrentWindowsBuild([]byte(wrong), WindowsMigration) {
		t.Fatal("same-device hooks on relogin kit")
	}
}

func TestWindowsBuildRecordBoundToDigest(t *testing.T) {
	dir := t.TempDir()
	raw := []byte("synthetic contents")
	name := filepath.Join(dir, "BUILD.txt")
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(raw)
	if got, err := BuildRecord(t.Context(), dir, want); err != nil || string(got) != string(raw) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := BuildRecord(ctx, dir, want); err == nil {
		t.Fatal("no cancellation")
	}
	for _, b := range [][]byte{[]byte("changed"), make([]byte, (4<<20)+1)} {
		if err := os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
		if len(b) > 4<<20 {
			want = sha256.Sum256(b)
		}
		if got, err := BuildRecord(t.Context(), dir, want); err == nil || got != nil {
			t.Fatal("stale or oversized build record")
		}
	}
}

func TestPreserveVersionSet(t *testing.T) {
	want := []string{"1.104.0", "1.104.1", "1.104.2", "1.104.4", "1.104.5", "1.104.6", "1.104.7", "1.106.0", "1.106.1", "1.106.2", "1.106.3", "1.106.4", "1.106.5", "1.106.6"}
	got := WindowsOriginals()
	if len(got) != len(want) {
		t.Fatal("unexpected original version count")
	}
	for n, version := range want {
		if got[n] != version || !CanPreserveWindows(version) {
			t.Fatalf("missing %s", version)
		}
		if PreviousWindowsOriginal(version) != (version == "1.104.7" || version == "1.106.4" || version == "1.106.6") {
			t.Fatal("previous operator version set changed", version)
		}
	}
	for _, version := range []string{"1.102.5", "1.104.3", "1.104.8", "1.105.0", "1.106.6-dev", "1.106.7", "v1.106.6", "1.106.6 ", "1.106.06", ""} {
		if CanPreserveWindows(version) || PreviousWindowsOriginal(version) {
			t.Fatalf("untested %s", version)
		}
	}
}
