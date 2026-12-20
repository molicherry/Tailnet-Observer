package windowsfull

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func stockWindowsConfig(dir string) mgr.Config {
	return mgr.Config{BinaryPathName: `"` + filepath.Join(dir, "Tailscale", "tailscaled.exe") + `"`, ServiceStartName: "LocalSystem", ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: windows.SERVICE_AUTO_START}
}

func TestOriginalConfigAndStartup(t *testing.T) {
	programs := t.TempDir()
	for _, tc := range []struct {
		name            string
		change          func(*mgr.Config)
		layout, startup string
	}{
		{"normal", func(c *mgr.Config) {}, "standard", "automatic"},
		{"delayed", func(c *mgr.Config) { c.DelayedAutoStart = true }, "standard", "delayed"},
		{"manual", func(c *mgr.Config) { c.StartType = windows.SERVICE_DEMAND_START }, "standard", "manual"},
		{"disabled", func(c *mgr.Config) { c.StartType = windows.SERVICE_DISABLED }, "standard", "disabled"},
		{"unexpected", func(c *mgr.Config) { c.StartType = windows.SERVICE_BOOT_START }, "standard", "unknown"},
		{"arguments", func(c *mgr.Config) { c.BinaryPathName += " --statedir=place" }, "other", "automatic"},
		{"unquoted", func(c *mgr.Config) { c.BinaryPathName = strings.Trim(c.BinaryPathName, `"`) }, "other", "automatic"},
		{"kit", func(c *mgr.Config) {
			c.BinaryPathName = strings.Replace(c.BinaryPathName, "Tailscale", "Tailnet Observer Full", 1)
		}, "other", "automatic"},
		{"other-user", func(c *mgr.Config) { c.ServiceStartName = "other" }, "other", "automatic"},
		{"shared", func(c *mgr.Config) { c.ServiceType = windows.SERVICE_WIN32_SHARE_PROCESS }, "other", "automatic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := stockWindowsConfig(programs)
			tc.change(&cfg)
			if kind, start := originalConfig(&cfg, programs); kind != tc.layout || start != tc.startup {
				t.Fatal("layout or startup")
			}
		})
	}
	if kind, start := originalConfig(nil, programs); kind != "unknown" || start != "unknown" {
		t.Fatal("unreadable config")
	}
	for _, root := range []string{"", "relative", `\\example.invalid\share\path`, `C:\path\..\dir`, `C:\path:other`, `\\?\C:\dir`} {
		if fixedPath(root) || originalLocation(t.Context(), root, true) != "unknown" {
			t.Fatal("not a fixed local path")
		}
	}
}

func TestOriginalLocation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "sample")
	if originalLocation(t.Context(), path, false) != "missing" {
		t.Fatal("missing file")
	}
	if os.WriteFile(path, nil, 0600) != nil {
		t.Fatal("create empty file")
	}
	if originalLocation(t.Context(), path, false) != "empty" || originalLocation(t.Context(), path, true) != "conflict" ||
		originalLocation(t.Context(), root, false) != "conflict" || originalLocation(t.Context(), filepath.Join(path, "state"), false) != "conflict" {
		t.Fatal("wrong layout accepted")
	}
	if os.WriteFile(path, []byte("synthetic"), 0600) != nil {
		t.Fatal("create test file")
	}
	if originalLocation(t.Context(), path, false) != "present" || originalLocation(t.Context(), root, true) != "present" {
		t.Fatal("ordinary layout")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if originalLocation(ctx, path, false) != "unknown" {
		t.Fatal("canceled file check")
	}
	if readVersion(path) != "" {
		t.Fatal("read nonexistent version resource")
	}
	if v, s, p := originalImage(t.Context(), path, windows.GetCurrentProcessId()); v != "" || s != "not_checked" || p != "unknown" {
		t.Fatal("file does not match live process")
	}
	if v, s, p := originalImage(t.Context(), path, 0); v != "" || s != "not_checked" || p != "unknown" {
		t.Fatal("no process")
	}
}

func TestOriginalMetadataClassification(t *testing.T) {
	attrs := windows.Win32FileAttributeData{FileSizeLow: 128}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{windows.ERROR_ACCESS_DENIED, "access_denied"}, {windows.ERROR_SHARING_VIOLATION, "unknown"},
		{windows.ERROR_FILE_NOT_FOUND, "missing"}, {windows.ERROR_PATH_NOT_FOUND, "missing"}, {nil, "present"},
	} {
		if originalAttributes(attrs, tt.err, false) != tt.want {
			t.Fatal("wrong file metadata classification")
		}
	}
	for _, bits := range []uint32{windows.FILE_ATTRIBUTE_OFFLINE, windows.FILE_ATTRIBUTE_REPARSE_POINT, windows.FILE_ATTRIBUTE_DEVICE} {
		attrs.FileAttributes = bits
		if originalAttributes(attrs, nil, false) != "conflict" {
			t.Fatal("unavailable file")
		}
		attrs.FileAttributes |= windows.FILE_ATTRIBUTE_DIRECTORY
		if originalAttributes(attrs, nil, true) != "conflict" {
			t.Fatal("unavailable parent")
		}
	}
}

func TestOriginalFixedVersion(t *testing.T) {
	base := windows.VS_FIXEDFILEINFO{Signature: 0xfeef04bd, FileType: 1, FileVersionMS: 1<<16 | 106, FileVersionLS: 4 << 16}
	if versionParts(base) != "1.106.4" {
		t.Fatal("unexpected version")
	}
	for _, change := range []func(*windows.VS_FIXEDFILEINFO){
		func(v *windows.VS_FIXEDFILEINFO) { v.Signature = 0 },
		func(v *windows.VS_FIXEDFILEINFO) { v.FileVersionMS = 0 },
		func(v *windows.VS_FIXEDFILEINFO) { v.FileVersionLS++ },
		func(v *windows.VS_FIXEDFILEINFO) { v.FileType = 2 },
		func(v *windows.VS_FIXEDFILEINFO) { v.FileFlags = 2 },
		func(v *windows.VS_FIXEDFILEINFO) { v.FileFlags = 32 },
	} {
		v := base
		change(&v)
		if versionParts(v) != "" {
			t.Fatal("unusable PE classified as a release")
		}
	}
}

func TestOriginalReadOnlyRevalidation(t *testing.T) {
	for _, mode := range []string{"known", "server", "ambiguous", "unsupported", "missing", "different", "denied", "pid", "startup", "description", "cancel", "cancel-before", "error-first", "error-second"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			root := t.TempDir()
			dir := filepath.Join(root, "Tailscale")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal("test directory")
			}
			if os.WriteFile(filepath.Join(dir, "server-state.conf"), []byte("private-fixture"), 0600) != nil {
				t.Fatal("test data")
			}
			var calls, images int
			p := originalInspection{programs: root, data: root, read: func(context.Context) (serviceReading, error) {
				calls++
				cfg := stockWindowsConfig(root)
				cfg.Description = "private-description"
				item := serviceReading{ServiceSnapshot: ServiceSnapshot{State: "running", Location: "separate"}, config: &cfg, pid: 111}
				switch mode {
				case "missing":
					item.State = "missing"
					item.pid = 0
					item.config = nil
				case "different":
					cfg.BinaryPathName += " --test"
				case "denied":
					item.config = nil
				case "pid":
					if calls == 2 {
						item.pid++
					}
				case "startup":
					if calls == 2 {
						cfg.StartType = windows.SERVICE_DISABLED
					}
				case "description":
					if calls == 2 {
						cfg.Description = "other"
					}
				case "error-first":
					return serviceReading{}, errors.New("first")
				case "error-second":
					if calls == 2 {
						return serviceReading{}, errors.New("second")
					}
				}
				return item, nil
			}, image: func(ctx context.Context, path string, pid uint32) (string, string, string) {
				images++
				if pid != 111 || path != filepath.Join(dir, "tailscaled.exe") {
					t.Fatal("wrong process")
				}
				if mode == "cancel" {
					cancel()
				}
				return "1.106.4", "verified_cached", "path_matched"
			}}
			if mode == "cancel-before" {
				cancel()
			}
			host := Report{X64Baseline: mode != "unsupported" && mode != "server", ServerX64: mode == "server" || mode == "ambiguous"}
			e, err := p.check(ctx, host)
			switch mode {
			case "error-first", "error-second", "cancel", "cancel-before":
				if err == nil || e != (OriginalEvidence{}) || mode == "cancel-before" && calls != 0 {
					t.Fatal("did not fail closed")
				}
				return
			}
			if err != nil || calls != 2 || e.StateFile != "present" || e.Destination != "missing" {
				t.Fatal("read-only inventory")
			}
			switch mode {
			case "known", "server":
				if e.Workstation != (mode == "known") || e.ServerX64 != (mode == "server") || e.RunningImage != "path_matched" || e.FileVersion != "1.106.4" || images != 1 {
					t.Fatal("valid evidence lost")
				}
			case "pid", "startup", "description":
				if e.Service != "changed" || e.RunningImage != "unknown" || e.FileVersion != "" || e.Signature != "not_checked" {
					t.Fatal("stale metadata")
				}
			default:
				if images != 0 || e.RunningImage != "unknown" || e.FileVersion != "" {
					t.Fatal("untrusted path read")
				}
			}
			data, err := json.Marshal(e)
			if err != nil || strings.Contains(string(data), "private") || strings.Contains(string(data), "111") || strings.Contains(string(data), "\\") {
				t.Fatal("raw configuration leaked")
			}
		})
	}
}
