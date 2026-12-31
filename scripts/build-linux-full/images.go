package main

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

// The Docker context is a closed set of public build outputs. Never send the
// source checkout, a host installation, or the rest of build/ to a builder.
func stageDocker(ctx context.Context, work, src, dest string) error {
	root, err := filepath.Abs(filepath.Join(work, "docker"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(root, 0755); err != nil {
		return err
	}
	notices := filepath.Join(root, "licenses")
	if err := os.Mkdir(notices, 0755); err != nil {
		return err
	}
	for name, path := range map[string]string{
		"LICENSE":           "LICENSE",
		"NOTICE":            "NOTICE",
		"Go-LICENSE":        filepath.Join(runtime.GOROOT(), "LICENSE"),
		"Tailscale-LICENSE": filepath.Join(src, "LICENSE"),
		"Tailscale-PATENTS": filepath.Join(src, "PATENTS"),
		"tailscale.md":      filepath.Join(src, "licenses", "tailscale.md"),
		"web-licenses.txt":  "web/dist/licenses.txt",
		"web-notices.txt":   "web/dist/notices.txt",
	} {
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 4<<20 {
			return fmt.Errorf("missing or invalid %s (build web first)", name)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(notices, name), data, 0644); err != nil {
			return err
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		dir := filepath.Join(root, arch)
		if err := os.Mkdir(dir, 0755); err != nil {
			return err
		}
		if err := buildPrograms(ctx, src, dir, arch, dockerKit); err != nil {
			return err
		}
		var sums strings.Builder
		for _, program := range []string{
			"tailscale", "tailscaled", "observer-agent-full", "observer-server", "tailnet-observer",
			"observer-derp", "observer-derp-manager", "observer-derp-runner",
		} {
			path := filepath.Join(dir, program)
			if err := checkDockerProgram(path, program, arch); err != nil {
				return fmt.Errorf("%s/%s: %w", arch, program, err)
			}
			h := sha256.New()
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, readErr := io.Copy(h, f)
			if err := errors.Join(readErr, f.Close(), ctx.Err()); err != nil {
				return err
			}
			fmt.Fprintf(&sums, "%x  %s\n", h.Sum(nil), program)
		}
		if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums.String()), 0644); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return errors.New("expected an unused Docker context directory")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(root, dest)
}

func checkDockerProgram(path, name, arch string) (err error) {
	return checkLinuxProgram(path, name, arch, dockerKit)
}

func checkLinuxProgram(path, name, arch string, kit linuxKit) (err error) {
	f, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if err := checkDockerELF(f, arch); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return err
	}
	if name == "tailscaled" {
		if err := pinned.CheckFullTransport(info); err != nil {
			return err
		}
	}
	if (name == "tailnet-observer" && kit == dockerKit || name == "observer-agent-full") && !pinned.LinuxClientPins(info) {
		return errors.New("unexpected Linux Full client dependencies")
	}
	return checkLinuxBuild(info, name, arch, kit)
}

func checkDockerELF(f *elf.File, arch string) error {
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch]
	if machine == 0 || f.Class != elf.ELFCLASS64 || f.Machine != machine || f.Type != elf.ET_EXEC || f.Data != elf.ELFDATA2LSB {
		return errors.New("invalid Linux ELF platform")
	}
	for _, ph := range f.Progs {
		if ph.Type == elf.PT_INTERP || ph.Type == elf.PT_DYNAMIC {
			return errors.New("dynamic program in static build")
		}
	}
	return nil
}

func checkDockerBuild(info *buildinfo.BuildInfo, name, arch string) error {
	return checkLinuxBuild(info, name, arch, dockerKit)
}

func checkLinuxBuild(info *buildinfo.BuildInfo, name, arch string, kit linuxKit) error {
	if kit == busyBoxKit {
		if arch != "arm64" || name != "tailscaled" && name != "tailscale" && name != "observer-agent-full" && name != "tailnet-observer" && name != "observer-migrate" {
			return errors.New("unexpected BusyBox target")
		}
	} else if kit != dockerKit {
		return errors.New("unsupported build inventory")
	}
	want := "github.com/molicherry/Tailnet-Observer/" + integration
	tags := "ts_omit_logtail"
	switch name {
	case "tailscale", "tailscaled":
		want = "tailscale.com/cmd/" + name
		if name == "tailscaled" {
			tags += ",observer_full"
		}
	case "observer-server":
		tags += ",observer_web"
	case "observer-agent-full":
	case "observer-migrate":
		if kit != busyBoxKit {
			return errors.New("unexpected migration operator in image")
		}
		want = "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate"
	case "tailnet-observer":
		if kit == busyBoxKit {
			want = "github.com/molicherry/Tailnet-Observer/cmd/observer-busybox"
		} else {
			tags += ",observer_container"
			want += "/cmd/" + name
		}
	case "observer-derp":
		want += "/cmd/" + name
	case "observer-derp-manager", "observer-derp-runner":
		want = "github.com/molicherry/Tailnet-Observer/cmd/" + name
	default:
		return errors.New("unknown Docker program")
	}
	if info.Path != want || info.GoVersion != toolchain {
		return errors.New("unexpected Go entry point or toolchain")
	}
	settings := make(map[string]string)
	for _, kv := range info.Settings {
		settings[kv.Key] = kv.Value
	}
	expected := map[string]string{"GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0", "-tags": tags, "-trimpath": "true"}
	switch arch {
	case "amd64":
		expected["GOAMD64"] = "v1"
	case "arm64":
		expected["GOARM64"] = "v8.0"
	default:
		return errors.New("unsupported Docker architecture")
	}
	for k, v := range expected {
		if settings[k] != v {
			return fmt.Errorf("unexpected build setting %s", k)
		}
	}
	return nil
}
