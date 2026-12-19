package main

import (
	"debug/buildinfo"
	"debug/elf"
	"debug/pe"
	"errors"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// Inspect the file written by the compiler. Never run the generated proxy.
func checkProxyImage(file, target, arch string) (err error) {
	switch target {
	case "windows":
		x, openErr := pe.Open(file)
		if openErr != nil {
			return fmt.Errorf("read proxy PE: %w", openErr)
		}
		defer func() { err = errors.Join(err, x.Close()) }()
		if _, ok := x.OptionalHeader.(*pe.OptionalHeader64); !ok || arch != "amd64" || x.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || x.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return errors.New("unexpected proxy PE")
		}
	case "linux":
		x, openErr := elf.Open(file)
		if openErr != nil {
			return fmt.Errorf("read proxy ELF: %w", openErr)
		}
		defer func() { err = errors.Join(err, x.Close()) }()
		want, ok := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch]
		if !ok || x.Machine != want || x.Type != elf.ET_EXEC || x.Class != elf.ELFCLASS64 {
			return errors.New("unexpected proxy ELF")
		}
	default:
		return errors.New("unsupported proxy target")
	}
	info, err := buildinfo.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read proxy build info: %w", err)
	}
	return checkProxyBuild(info, target, arch)
}

func checkProxyBuild(info *debug.BuildInfo, target, arch string) error {
	module, _, _ := strings.Cut(tracks[1].module, "@")
	if info == nil || info.Path != module || info.Main.Path != module || info.GoVersion != "go1.27.4" {
		return errors.New("unexpected proxy main or compiler")
	}
	flags := map[string]string{}
	for _, s := range info.Settings {
		flags[s.Key] = s.Value
	}
	for k, v := range map[string]string{"GOOS": target, "GOARCH": arch, "CGO_ENABLED": "0", "-tags": "with_gvisor", "-trimpath": "true"} {
		if flags[k] != v {
			return fmt.Errorf("unexpected proxy setting %s", k)
		}
	}
	needed := map[string]string{
		tracks[0].module: "../metacubex-tailscale",
		"github.com/molicherry/Tailnet-Observer@v0.0.0": "../../..",
	}
	for _, dep := range info.Deps {
		if dep.Path == "tailscale.com" || (dep.Replace != nil && dep.Replace.Path == "tailscale.com") {
			return errors.New("unexpected system core in proxy")
		}
		key := dep.Path + "@" + dep.Version
		if want, ok := needed[key]; ok {
			if dep.Replace == nil || filepath.ToSlash(dep.Replace.Path) != want {
				return errors.New("unexpected proxy source binding")
			}
			delete(needed, key)
		}
	}
	if len(needed) != 0 {
		return errors.New("missing patched proxy dependencies")
	}
	return nil
}
