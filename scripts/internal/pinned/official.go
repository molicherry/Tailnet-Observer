// The Windows and Linux Full builders share exactly one upstream baseline.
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
)

const (
	Integration          = "integrations/tsnetserver"
	OfficialModule       = "tailscale.com@v1.106.4"
	OfficialRevision     = "495fc46e0376ace00c2c941cafd9d43a7be01e73"
	OfficialSum          = "h1:ovVFRX+0ftg1mEtfiA6ZO+M3U5UGbQmZE7M9mgA4L7M="
	OfficialGo           = "go1.27.4"
	WindowsPreservePatch = "0004-windows-preserve-identity.patch"
)

func OfficialPatches() []string {
	return []string{"0001-magicsock-observer-hooks.patch", "0002-linux-full-localapi.patch", "0003-windows-isolated-migration.patch"}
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
	var meta struct{ Path, Version, Sum, Zip string }
	var output bytes.Buffer
	if err := Run(ctx, Integration, nil, nil, &output, "go", "mod", "download", "-json", OfficialModule); err != nil {
		return err
	}
	if err := json.Unmarshal(output.Bytes(), &meta); err != nil {
		return err
	}
	if meta.Path+"@"+meta.Version != OfficialModule || meta.Sum != OfficialSum || !filepath.IsAbs(meta.Zip) {
		return errors.New("unexpected module identity")
	}
	return Extract(ctx, meta.Zip, dest, OfficialModule, OfficialSum)
}

func PatchOfficial(ctx context.Context, src string) error {
	return patchOfficial(ctx, src, OfficialPatches(), nil)
}

// PatchWindowsPreserve is intentionally outside the normal patch list.
// No same-device provider hooks go into a Linux, fresh-login or MSI build.
func PatchWindowsPreserve(ctx context.Context, src string) error {
	return patchOfficial(ctx, src, append(OfficialPatches(), WindowsPreservePatch), []string{
		"atomicfile/atomicfile.go", "atomicfile/observer_preserve_windows.go", "atomicfile/observer_preserve_windows_test.go",
		"cmd/tailscaled/observer_preserve_windows.go", "cmd/tailscaled/observer_preserve_windows_test.go",
		"feature/tpm/tpm.go", "ipn/ipnlocal/profiles_windows.go", "ipn/store/stores.go",
		"ipn/store/observer_preserve_windows.go", "ipn/store/observer_preserve_windows_test.go", "ipn/store/observer_bridge_windows_test.go",
	})
}

func patchOfficial(ctx context.Context, src string, patches, extraFiles []string) error {
	for _, name := range patches {
		data, err := os.ReadFile(filepath.Join("upstream", "tailscale", name))
		if err != nil {
			return err
		}
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		args := []string{"-c", "core.autocrlf=false", "apply", "--whitespace=error-all", "--directory=" + filepath.ToSlash(src)}
		for _, extra := range [][]string{{"--check"}, nil} {
			if err := Run(ctx, ".", nil, bytes.NewReader(data), os.Stdout, "git", append(args, extra...)...); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
	}
	var files bytes.Buffer
	args := []string{"-l", "wgengine/magicsock/derp.go", "wgengine/magicsock/endpoint.go",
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
