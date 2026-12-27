package main

import (
	"debug/elf"
	"runtime/debug"
	"testing"
)

func TestDockerELFRequiresMatchingStaticLinuxProgram(t *testing.T) {
	for arch, machine := range map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64} {
		t.Run(arch, func(t *testing.T) {
			f := elf.File{FileHeader: elf.FileHeader{
				Class: elf.ELFCLASS64, Data: elf.ELFDATA2LSB, Machine: machine, Type: elf.ET_EXEC,
			}}
			if err := checkDockerELF(&f, arch); err != nil {
				t.Fatal(err)
			}
			for _, other := range []string{"amd64", "arm64", "386"} {
				if other != arch && checkDockerELF(&f, other) == nil {
					t.Errorf("accepted wrong platform %s", other)
				}
			}
			for name, change := range map[string]func(*elf.File){
				"shared object": func(v *elf.File) { v.Type = elf.ET_DYN },
				"32-bit":        func(v *elf.File) { v.Class = elf.ELFCLASS32 },
				"big endian":    func(v *elf.File) { v.Data = elf.ELFDATA2MSB },
				"interpreter":   func(v *elf.File) { v.Progs = []*elf.Prog{{ProgHeader: elf.ProgHeader{Type: elf.PT_INTERP}}} },
				"dynamic":       func(v *elf.File) { v.Progs = []*elf.Prog{{ProgHeader: elf.ProgHeader{Type: elf.PT_DYNAMIC}}} },
			} {
				bad := f
				change(&bad)
				if checkDockerELF(&bad, arch) == nil {
					t.Errorf("accepted %s", name)
				}
			}
		})
	}
}

func TestDockerBuildBindsEntryPointAndMinimumCPU(t *testing.T) {
	const app = "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver"
	const base = "ts_omit_logtail"
	for _, program := range []struct{ name, entry, tags string }{
		{"tailscale", "tailscale.com/cmd/tailscale", base},
		{"tailscaled", "tailscale.com/cmd/tailscaled", base + ",observer_full"},
		{"observer-agent-full", app, base},
		{"observer-server", app, base + ",observer_web"},
		{"tailnet-observer", app + "/cmd/tailnet-observer", base + ",observer_container"},
		{"observer-derp", app + "/cmd/observer-derp", base},
		{"observer-derp-manager", "github.com/molicherry/Tailnet-Observer/cmd/observer-derp-manager", base},
		{"observer-derp-runner", "github.com/molicherry/Tailnet-Observer/cmd/observer-derp-runner", base},
	} {
		for _, cpu := range []struct{ arch, key, value string }{{"amd64", "GOAMD64", "v1"}, {"arm64", "GOARM64", "v8.0"}} {
			t.Run(program.name+"/"+cpu.arch, func(t *testing.T) {
				info := debug.BuildInfo{GoVersion: toolchain, Path: program.entry, Settings: []debug.BuildSetting{
					{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: cpu.arch},
					{Key: "CGO_ENABLED", Value: "0"}, {Key: "-tags", Value: program.tags},
					{Key: "-trimpath", Value: "true"}, {Key: cpu.key, Value: cpu.value},
				}}
				if err := checkDockerBuild(&info, program.name, cpu.arch); err != nil {
					t.Fatal(err)
				}
				for _, other := range []string{"tailscale", "tailscaled", "observer-agent-full", "observer-server", "tailnet-observer", "observer-derp", "observer-derp-manager", "observer-derp-runner", "unknown"} {
					if other != program.name && checkDockerBuild(&info, other, cpu.arch) == nil {
						t.Errorf("accepted substitute program %s", other)
					}
				}
				for i, original := range info.Settings {
					if program.name == "tailnet-observer" && original.Key == "-tags" {
						info.Settings[i].Value = base
						if checkDockerBuild(&info, program.name, cpu.arch) == nil {
							t.Error("accepted the desktop CLI in the shared PID namespace")
						}
					}
					info.Settings[i].Value = "wrong"
					if checkDockerBuild(&info, program.name, cpu.arch) == nil {
						t.Errorf("accepted modified %s", original.Key)
					}
					info.Settings[i] = original
				}
				info.GoVersion = "unknown"
				if checkDockerBuild(&info, program.name, cpu.arch) == nil {
					t.Error("accepted unpinned toolchain")
				}
			})
		}
	}
}
