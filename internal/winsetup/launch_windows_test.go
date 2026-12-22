//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestLaunchMode(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		elevated bool
		child    bool
		want     error
	}{
		{nil, false, false, errLaunchArgs},
		{[]string{"app"}, false, false, nil},
		{[]string{"app"}, true, false, nil},
		{[]string{"app", installOption}, false, false, errLaunchAdmin},
		{[]string{"app", installOption}, true, true, nil},
		{[]string{"app", installOption, "extra"}, true, false, errLaunchArgs},
		{[]string{"app", "other"}, true, false, errLaunchArgs},
	} {
		child, err := launchMode(tc.args, tc.elevated)
		if child != tc.child || !errors.Is(err, tc.want) {
			t.Errorf("mode: argc=%d elevated=%t child=%t err=%v", len(tc.args), tc.elevated, child, err)
		}
	}
}

func TestLaunchGuidanceIsRedacted(t *testing.T) {
	for _, tc := range []struct {
		cause error
		code  string
		hint  string
	}{
		{errLaunchName, "PKG01", windowsfull.SetupName},
		{errLaunchFile, "PKG02", "固定磁盘"},
		{release.ErrSetupRead, "PKG02", "复制完成"},
		{release.ErrSetupMetadata, "PKG03", "内置发行清单"},
		{release.ErrInvalid, "PKG04", "签名"},
		{errPackage, "PKG04", "签名"},
		{errLaunchArgs, "START01", "参数"},
		{errLaunchAdmin, "START02", "管理员"},
		{errDialog, "START03", "安装窗口"},
		{errors.Join(errPackage, errDialog), "START03", "安装窗口"},
		{errLaunchResult, "START04", "无法确认安装结果"},
		{context.Canceled, "START04", "保留"},
	} {
		err := errors.Join(tc.cause, errors.New("private-marker --install /confidential"))
		msg := LaunchGuidance(err)
		if !strings.HasPrefix(msg, tc.code+"　") || !strings.Contains(msg, tc.hint) ||
			strings.Contains(msg, "private-marker") || strings.Contains(msg, "--install") ||
			strings.Contains(msg, "confidential") || strings.Contains(msg, tc.cause.Error()) {
			t.Errorf("%s unexpected or unredacted message", tc.code)
		}
	}
}

func TestLaunchRejectsUnpackedImageBeforeElevation(t *testing.T) {
	keys := Keys{Setup: strings.Repeat("11", 32), Installer: strings.Repeat("22", 32)}
	if !keys.Valid() {
		t.Fatal("invalid fixture")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, windowsfull.SetupName)
	check := func(ctx context.Context, name string, want error) {
		t.Helper()
		var lock windowsfull.TrialLock
		err := pinLauncher(ctx, &lock, name, keys)
		if closeErr := lock.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if !errors.Is(err, want) {
			t.Fatalf("unexpected verification result: %v, want %v", err, want)
		}
	}
	check(t.Context(), path, errLaunchFile)
	check(t.Context(), filepath.Join(dir, "Observer-Setup-x64 (1).exe"), errLaunchName)
	// These are non-executable markers. Nothing alongside the launcher
	// may convert the detached file into a customer installer.
	for _, name := range []string{windowsfull.SetupName, release.Manifest, release.Signature} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check(t.Context(), path, release.ErrSetupMetadata)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check(ctx, path, context.Canceled)
	if err := os.Link(path, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	check(t.Context(), path, errLaunchFile)
}
