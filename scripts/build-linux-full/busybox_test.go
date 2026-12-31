package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
)

func TestBusyBoxExclusiveBuildTarget(t *testing.T) {
	for _, race := range []bool{false, true} {
		if !validOutputs(race, "", "", "", "review") {
			t.Fatal("cannot build a separate BusyBox package")
		}
		for _, target := range [][3]string{{"stage", "", ""}, {"", "lab", ""}, {"", "", "images"}} {
			if validOutputs(race, target[0], target[1], target[2], "review") {
				t.Fatal("allowed multiple output modes")
			}
		}
	}
	for _, test := range []struct {
		arch string
		kit  linuxKit
	}{
		{"arm", busyBoxKit}, {"amd64", busyBoxKit}, {"arm64", systemdKit},
	} {
		if err := buildPrograms(t.Context(), "", "", test.arch, test.kit); err == nil || err.Error() != "unsupported Linux architecture" {
			t.Errorf("unexpected architecture result: %v", err)
		}
	}
	root := t.TempDir()
	path, err := transferTarget(root, "review")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"review", "../other", "/opt", "a/b", "a\\b"} {
		if _, err := transferTarget(root, name); err == nil {
			t.Errorf("unsafe build directory %q", name)
		}
	}
}

func TestBusyBoxBuildIdentity(t *testing.T) {
	const repo = "github.com/molicherry/Tailnet-Observer/"
	const base = "ts_omit_logtail"
	for _, test := range []struct{ name, path, tags string }{
		{"tailscaled", "tailscale.com/cmd/tailscaled", base + ",observer_full"},
		{"tailscale", "tailscale.com/cmd/tailscale", base},
		{"tailnet-observer", repo + "cmd/observer-busybox", base},
		{"observer-agent-full", repo + "integrations/tsnetserver", base},
		{"observer-migrate", repo + "cmd/observer-migrate", base},
	} {
		t.Run(test.name, func(t *testing.T) {
			info := debug.BuildInfo{GoVersion: toolchain, Path: test.path, Settings: []debug.BuildSetting{
				{Key: "GOOS", Value: "linux"}, {Key: "GOARCH", Value: "arm64"}, {Key: "GOARM64", Value: "v8.0"},
				{Key: "CGO_ENABLED", Value: "0"}, {Key: "-tags", Value: test.tags}, {Key: "-trimpath", Value: "true"},
			}}
			if err := checkLinuxBuild(&info, test.name, "arm64", busyBoxKit); err != nil {
				t.Fatal(err)
			}
			if checkLinuxBuild(&info, test.name, "amd64", busyBoxKit) == nil {
				t.Fatal("accepted wrong platform")
			}
			for _, name := range []string{"tailscale", "tailscaled", "observer-agent-full", "tailnet-observer", "observer-migrate", "observer-server", "observer-derp"} {
				if name != test.name && checkLinuxBuild(&info, name, "arm64", busyBoxKit) == nil {
					t.Fatalf("accepted %s as %s", test.name, name)
				}
			}
			for i, entry := range info.Settings {
				info.Settings[i].Value = "different"
				if checkLinuxBuild(&info, test.name, "arm64", busyBoxKit) == nil {
					t.Errorf("accepted wrong %s", entry.Key)
				}
				info.Settings[i] = entry
			}
			if test.name == "tailnet-observer" {
				if checkDockerBuild(&info, test.name, "arm64") == nil {
					t.Error("accepted offline controller in Docker")
				}
				info.Path = repo + "integrations/tsnetserver/cmd/tailnet-observer"
				for _, tags := range []string{base, base + ",observer_container"} {
					info.Settings[4].Value = tags
					if checkLinuxBuild(&info, test.name, "arm64", busyBoxKit) == nil {
						t.Error("accepted another controller")
					}
				}
			}
		})
	}
}

func TestBusyBoxArchiveMatchesVerifier(t *testing.T) {
	dir := t.TempDir()
	var items []member
	for _, name := range busyboxfull.Files() {
		mode := fs.FileMode(0644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0755
		}
		items = append(items, member{name: name, data: []byte("synthetic " + name), mode: mode})
	}
	var previous []byte
	for _, name := range []string{"one.zip", "two.zip"} {
		out := filepath.Join(dir, name)
		if err := archive(t.Context(), filepath.Join(dir, "tmp.zip"), out, items, false); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if previous != nil && !bytes.Equal(previous, data) {
			t.Fatal("non-reproducible archive")
		}
		previous = data
		r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.File) != 13 {
			t.Fatalf("unexpected inventory: %d", len(r.File))
		}
		if err := busyboxfull.Verify(t.Context(), r, func(name string, info fs.FileInfo) bool {
			if info.IsDir() {
				return true
			}
			if strings.HasPrefix(name, "bin/") {
				return info.Mode().Perm() == 0755
			}
			return info.Mode().Perm() == 0644
		}); err != nil {
			t.Fatal(err)
		}
	}
}
