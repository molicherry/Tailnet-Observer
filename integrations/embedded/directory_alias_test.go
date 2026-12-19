package embedded

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

type testSystemLink struct{ os.FileInfo }

func (testSystemLink) Mode() os.FileMode { return os.ModeSymlink | 0777 }

func TestPrimaryAppDirectory(t *testing.T) {
	const (
		alias  = "/data/user/0"
		target = "/data/data"
		app    = "/example.test"
		files  = app + "/files"
		core   = files + "/core"
		suffix = core + "/tailscale"
		dir    = alias + suffix
		real   = target + suffix
		uid    = 10123
	)
	// Use actual file identities. The read-only fixture keeps the world-write
	// bit clear even on Windows, where os.Stat synthesizes POSIX modes.
	directory := func(mode os.FileMode) os.FileInfo {
		p := t.TempDir()
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(p, 0700); err != nil {
				t.Error(err)
			}
		})
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	state, other := directory(0500), directory(0500)
	writable := directory(0777)
	link := testSystemLink{state}
	type entry struct {
		info  os.FileInfo
		owner int
	}
	for _, tc := range []struct {
		name    string
		replace map[string]entry
		want    bool
	}{
		{"system_link", nil, true},
		{"root_link", map[string]entry{alias: {link, 0}}, true},
		{"missing_link", map[string]entry{alias: {}}, false},
		{"untrusted_link", map[string]entry{alias: {link, uid}}, false},
		{"ordinary_parent", map[string]entry{alias: {state, 1000}}, false},
		{"missing_app", map[string]entry{target + app: {}}, false},
		{"foreign_app", map[string]entry{target + app: {state, uid + 1}}, false},
		{"writable_app", map[string]entry{alias + app: {writable, uid}, target + app: {writable, uid}}, false},
		{"extra_link", map[string]entry{alias + core: {link, uid}}, false},
		{"different_files_dir", map[string]entry{target + files: {other, uid}}, false},
		{"foreign_state", map[string]entry{dir: {state, uid + 1}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := make(map[string]bool)
			lookup := func(name string) (os.FileInfo, int) {
				seen[name] = true
				if v, ok := tc.replace[name]; ok {
					return v.info, v.owner
				}
				if name == alias {
					return link, 1000
				}
				return state, uid
			}
			read := func(name string) (string, error) {
				if name != alias {
					t.Fatal("only the system alias may be resolved")
				}
				return target, nil
			}
			if got := primaryAppDirectory(dir, real, uid, lookup, read); got != tc.want {
				t.Fatalf("accepted = %t, want %t", got, tc.want)
			}
			if tc.want {
				for _, base := range []string{alias, target} {
					for _, part := range []string{app, files, core, suffix} {
						if !seen[base+part] {
							t.Fatalf("missing directory check for %s", base+part)
						}
					}
				}
			}
		})
	}
	for _, tc := range []struct {
		name, path, resolved string
		caller               int
	}{
		{"wrong_platform_path", "/data/user/00" + suffix, real, uid},
		{"other_user", "/data/user/10" + suffix, real, uid},
		{"another_app", dir, strings.Replace(real, app, "/other.test", 1), uid},
		{"non_files_tree", alias + app + "/cache/x", target + app + "/cache/x", uid},
		{"files_prefix", alias + app + "/files2/x", target + app + "/files2/x", uid},
		{"unclean", dir + "/../x", real + "/../x", uid},
		{"system_process", dir, real, 9999},
		{"isolated_process", dir, real, 20000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(string) (os.FileInfo, int) {
				t.Fatal("invalid path or UID reached filesystem lookup")
				return nil, -1
			}
			if primaryAppDirectory(tc.path, tc.resolved, tc.caller, lookup, os.Readlink) {
				t.Fatal("invalid path or UID accepted")
			}
		})
	}
	for _, tc := range []struct {
		name, dst string
		err       error
	}{
		{"indirect_target", "/data/intermediate", nil},
		{"unreadable_link", target, errors.New("read failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(name string) (os.FileInfo, int) {
				if name != alias {
					t.Fatal("rejected link followed")
				}
				return link, 1000
			}
			read := func(string) (string, error) { return tc.dst, tc.err }
			if primaryAppDirectory(dir, real, uid, lookup, read) {
				t.Fatal("accepted invalid system link")
			}
		})
	}
	if runtime.GOOS != "android" && sameAndroidDirectory(dir, real) {
		t.Fatal("accepted an Android alias on another platform")
	}
}
