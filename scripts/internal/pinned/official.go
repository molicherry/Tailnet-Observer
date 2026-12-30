// Full builds use explicit platform pins. The shared Server and earlier
// reference experiments keep their own dependency list.
package pinned

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
)

const (
	Integration          = "integrations/tsnetserver"
	OfficialModule       = "tailscale.com@v1.106.4"
	OfficialRevision     = "495fc46e0376ace00c2c941cafd9d43a7be01e73"
	OfficialSum          = "h1:ovVFRX+0ftg1mEtfiA6ZO+M3U5UGbQmZE7M9mgA4L7M="
	OfficialGo           = "go1.27.5"
	WindowsModule        = "tailscale.com@v1.106.6"
	WindowsRevision      = "bd219a1824803eebe7d61aa7454d94c684f2d22d"
	WindowsSum           = "h1:B74p2QKw74hoeP8ZMTW33+xxdfD81ZA6IQrC5pWStM4="
	WindowsModSum        = "h1:08g+sbSF/Fp0Ax7W+vbaiuGBdoy9U8V+9v3ipvgUodU="
	LinuxModule          = WindowsModule
	LinuxRevision        = WindowsRevision
	LinuxSum             = WindowsSum
	LinuxRevisionPatch   = "0018-linux-full-revision.patch"
	WindowsPreservePatch = "0004-windows-preserve-identity.patch"
	WindowsRevisionPatch = "0005-windows-full-revision.patch"
	AndroidPlatformPatch = "0008-android-platform.patch"
	AndroidEchoPatch     = "0009-android-echo.patch"
	AndroidInboxPatch    = "0010-android-private-inbox.patch"
	AndroidLoginPatch    = "0011-android-login-followup.patch"
	AndroidHealthPatch   = "0012-android-health-start.patch"
	QualityPatch         = "0006-passive-quality.patch"
	PathPatch            = "0013-full-private-path.patch"
	NetworkPatch         = "0014-cached-network.patch"
	ProgressPatch        = "0015-path-progress.patch"
	SecurityPatch        = "0016-security-deps.patch"
	FailbackPatch        = "0017-path-failback.patch"
	WindowsFeedPatch     = "0019-windows-background-feed.patch"
	RelayPatch           = "0007-observed-relays.patch"
	ReceivePatch         = "wireguard-go/0001-passive-receive.patch"
	TransportModule      = "github.com/tailscale/wireguard-go@v0.0.0-20261204003109-5d2f71d36889"
	TransportSum         = "h1:+09PwX5hiw7SSqiZfQ186I4e/UGLeml0ocuyd1F84xQ="
)

func basePatches() []string {
	return []string{"0001-magicsock-observer-hooks.patch", "0002-linux-full-localapi.patch", "0003-windows-isolated-migration.patch"}
}

func OfficialPatches() []string {
	return append(basePatches(), QualityPatch, RelayPatch, ReceivePatch, PathPatch, NetworkPatch, ProgressPatch, SecurityPatch, FailbackPatch)
}

func PatchPath(name string) string {
	if name == ReceivePatch {
		return filepath.Join("upstream", name)
	}
	return filepath.Join("upstream", "tailscale", name)
}

func Run(ctx context.Context, dir string, env []string, stdin io.Reader, output io.Writer, program string, args ...string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	cmd.Stderr, cmd.Stdout, cmd.Stdin = os.Stderr, output, stdin
	cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOEXPERIMENT=")
	cmd.Env = append(cmd.Env, env...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s in %s: %w", program, dir, err)
	}
	return nil
}

func StageOfficial(ctx context.Context, dest string) error {
	return stageCore(ctx, dest, Integration, OfficialModule, OfficialSum)
}

func StageWindows(ctx context.Context, dest string) error {
	return stageCore(ctx, dest, "desktop", WindowsModule, WindowsSum)
}

func StageLinux(ctx context.Context, dest string) error {
	return stageCore(ctx, dest, "desktop", LinuxModule, LinuxSum)
}

func LinuxPatches() []string {
	return append(OfficialPatches(), LinuxRevisionPatch)
}

func PatchLinux(ctx context.Context, src string) error {
	if err := patchOfficial(ctx, src, LinuxPatches(), nil); err != nil {
		return err
	}
	return checkLinuxStorage(ctx, src)
}

func stageCore(ctx context.Context, dest, moduleDir, module, sum string) error {
	var meta struct{ Path, Version, Sum, Zip string }
	var output bytes.Buffer
	if err := Run(ctx, moduleDir, nil, nil, &output, "go", "mod", "download", "-json", module); err != nil {
		return err
	}
	if err := json.Unmarshal(output.Bytes(), &meta); err != nil {
		return err
	}
	if meta.Path+"@"+meta.Version != module || meta.Sum != sum || !filepath.IsAbs(meta.Zip) {
		return errors.New("unexpected module identity")
	}
	return Extract(ctx, meta.Zip, dest, module, sum)
}

func PatchOfficial(ctx context.Context, src string) error {
	return patchOfficial(ctx, src, OfficialPatches(), nil)
}

func WindowsPatches(preserve bool) []string {
	return append(windowsBase(preserve), WindowsFeedPatch)
}

func windowsBase(preserve bool) []string {
	patches := basePatches()
	if preserve {
		patches = append(patches, WindowsPreservePatch)
	}
	return append(patches, WindowsRevisionPatch, QualityPatch, RelayPatch, ReceivePatch, PathPatch, NetworkPatch, ProgressPatch, SecurityPatch, FailbackPatch)
}

func PatchWindows(ctx context.Context, src string) error {
	return patchOfficial(ctx, src, WindowsPatches(false), nil)
}

// Android has the same upstream revision as Windows, but never the Windows
// service-state migration provider. Its VpnService owns the device handles.
func PatchAndroid(ctx context.Context, src string) error {
	return patchOfficial(ctx, src, append(windowsBase(false), AndroidPlatformPatch, AndroidEchoPatch, AndroidInboxPatch, AndroidLoginPatch, AndroidHealthPatch),
		[]string{"tsnet/tsnet.go", "wgengine/userspace.go", "wgengine/observer_echo.go", "wgengine/observer_echo_test.go",
			"feature/taildrop/ext.go", "feature/taildrop/fileops_fs.go",
			"control/controlclient/auto.go", "control/controlclient/direct.go",
			"control/controlclient/observer_login.go", "control/controlclient/observer_login_test.go",
			"control/controlclient/observer_http2_test.go",
			"health/health.go", "health/observer_timer_test.go"})
}

// PatchWindowsPreserve is intentionally outside the normal patch list.
// No same-device provider hooks go into a Linux, fresh-login or MSI build.
func PatchWindowsPreserve(ctx context.Context, src string) error {
	return patchOfficial(ctx, src, WindowsPatches(true), []string{
		"atomicfile/atomicfile.go", "atomicfile/observer_preserve_windows.go", "atomicfile/observer_preserve_windows_test.go",
		"cmd/tailscaled/observer_preserve_windows.go", "cmd/tailscaled/observer_preserve_windows_test.go",
		"feature/tpm/tpm.go", "ipn/ipnlocal/profiles_windows.go", "ipn/store/stores.go",
		"ipn/store/observer_preserve_windows.go", "ipn/store/observer_preserve_windows_test.go", "ipn/store/observer_bridge_windows_test.go",
	})
}

func patchOfficial(ctx context.Context, src string, patches, extraFiles []string) error {
	for _, name := range patches {
		if name == WindowsFeedPatch {
			extraFiles = append(extraFiles, "cmd/tailscaled/observer_feed_windows.go", "ipn/localapi/observer_feed_windows.go",
				"ipn/localapi/observer_feed_pipe_windows.go", "ipn/localapi/observer_feed_windows_test.go")
		}
		dest := src
		if name == ReceivePatch {
			// Only the disposable Full tree uses this verified copy. Neither
			// the module cache nor Lite, tsnet or Embedded is patched.
			dest = filepath.Join(src, "observer-wireguard")
			if err := stageTransport(ctx, src, dest); err != nil {
				return err
			}
		}
		data, err := os.ReadFile(PatchPath(name))
		if err != nil {
			return err
		}
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		args := []string{"-c", "core.autocrlf=false", "apply", "--whitespace=error-all", "--directory=" + filepath.ToSlash(dest)}
		for _, extra := range [][]string{{"--check"}, nil} {
			if err := Run(ctx, ".", nil, bytes.NewReader(data), os.Stdout, "git", append(args, extra...)...); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
	}
	var files bytes.Buffer
	args := []string{"-l", "net/observerpath", "ipn/localapi/observer_path.go",
		"ipn/ipnlocal/observer_path.go", "ipn/ipnlocal/observer_path_dial.go", "ipn/ipnlocal/observer_path_linux.go",
		"ipn/ipnlocal/observer_path_windows.go", "ipn/ipnlocal/observer_path_userspace.go",
		"ipn/ipnlocal/observer_path_test.go", "ipn/localapi/observer_path_test.go",
		"ipn/localapi/observer_network.go", "ipn/localapi/observer_network_test.go", "ipn/localapi/observer_progress_test.go",
		"wgengine/magicsock/observer_path_lab.go", "wgengine/magicsock/observer_path_regular.go", "wgengine/magicsock/observer_path_test.go",
		"wgengine/magicsock/observer_paths.go", "wgengine/magicsock/observer_tunnel.go", "wgengine/magicsock/observer_path_disabled.go",
		"wgengine/magicsock/derp.go", "wgengine/magicsock/endpoint.go",
		"wgengine/magicsock/relaymanager.go", "wgengine/magicsock/observer_relay.go", "wgengine/magicsock/observer_relay_test.go",
		"derp/derphttp/derphttp_client.go", "derp/derphttp/observer_relay_test.go", "ipn/localapi/observer_relay.go", "ipn/localapi/observer_relay_test.go",
		"wgengine/magicsock/observer_quality.go", "wgengine/magicsock/observer_quality_test.go",
		"observer-wireguard/device/keypair.go", "observer-wireguard/device/receive.go", "observer-wireguard/device/observer_disabled.go",
		"observer-wireguard/device/observer_window.go", "observer-wireguard/device/observer_window_test.go", "observer-wireguard/device/observer_channel_test.go",
		"wgengine/magicsock/magicsock.go", "wgengine/magicsock/observer.go", "wgengine/magicsock/observer_test.go",
		"wgengine/magicsock/observer_journal.go", "wgengine/magicsock/observer_journal_test.go", "ipn/localapi/observer_full.go", "ipn/localapi/observer_full_test.go",
		"cmd/tailscaled/tailscaled.go", "cmd/tailscaled/observer_trial_windows.go", "cmd/tailscaled/observer_trial_windows_test.go"}
	if err := Run(ctx, src, nil, nil, &files, "gofmt", append(args, extraFiles...)...); err != nil {
		return err
	}
	if files.Len() != 0 {
		return fmt.Errorf("unformatted patched files: %s", files.String())
	}
	return nil
}

func stageTransport(ctx context.Context, src, dest string) error {
	var selected bytes.Buffer
	if err := Run(ctx, src, nil, nil, &selected, "go", "list", "-mod=readonly", "-m", "-f", "{{.Path}}@{{.Version}}", "github.com/tailscale/wireguard-go"); err != nil {
		return err
	}
	if string(bytes.TrimSpace(selected.Bytes())) != TransportModule {
		return errors.New("unexpected transport dependency")
	}
	if err := stageCore(ctx, dest, src, TransportModule, TransportSum); err != nil {
		return err
	}
	notice := filepath.Join(src, "licenses", "tailscale.md")
	n, err := os.ReadFile(notice)
	if err != nil {
		return err
	}
	license, err := os.ReadFile(filepath.Join(dest, "LICENSE"))
	if err != nil {
		return err
	}
	copyText, err := os.ReadFile(filepath.Join("upstream", "licenses", "WireGuard-LICENSE"))
	if err != nil || !bytes.Equal(license, copyText) {
		return errors.New("upstream WireGuard license mismatch")
	}
	n = append(n, "\n\n### Modified "+TransportModule+"\n\nCopyright (C) 2017-2023 WireGuard LLC. All Rights Reserved.\n\n"...)
	if err := os.WriteFile(notice, append(n, license...), 0644); err != nil {
		return err
	}
	return Run(ctx, src, nil, nil, os.Stdout, "go", "mod", "edit", "-replace="+TransportModule+"=./observer-wireguard")
}

// IsFullTransport recognizes only the pinned local substitution used by Full.
func IsFullTransport(dep *debug.Module) bool {
	return dep != nil && dep.Path+"@"+dep.Version == TransportModule && dep.Sum == "" &&
		dep.Replace != nil && dep.Replace.Replace == nil && dep.Replace.Sum == "" &&
		dep.Replace.Path == "./observer-wireguard" && dep.Replace.Version == "(devel)"
}

// CheckFullTransport checks the final linkage. Applying a patch to
// staged sources would be insufficient if a different module were linked.
func CheckFullTransport(info *debug.BuildInfo) error {
	if err := checkDaemonPins(info); err != nil {
		return err
	}
	for _, dep := range info.Deps {
		if IsFullTransport(dep) {
			return nil
		}
	}
	return errors.New("Full daemon does not contain the staged transport")
}
