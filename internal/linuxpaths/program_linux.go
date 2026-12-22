// Package linuxpaths resolves the fixed administrative programs used by
// the installed Linux client and migration operator. No PATH search.
package linuxpaths

import (
	"os"
	"path/filepath"
	"syscall"
)

func trusted(name string, dir bool) bool {
	info, err := os.Lstat(name)
	if err != nil || info.Mode()&(os.ModeSymlink|0022) != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 {
		return false
	}
	if dir {
		return info.IsDir()
	}
	return info.Mode().IsRegular() && info.Mode()&0111 != 0
}

func executable(path string) bool {
	if !trusted(path, false) {
		return false
	}
	for p := filepath.Dir(path); p != "/"; p = filepath.Dir(p) {
		if !trusted(p, true) {
			return false
		}
	}
	return true
}

// Debian-derived systems can ship separate /usr and root directories.
// On merged systems use the canonical /usr path, never a symlink or cwd.
// The empty result is deliberately not executable.
func fixed(name string) string {
	switch name {
	case "/bin/systemctl", "/sbin/runuser", "/bin/pgrep":
	default:
		return ""
	}
	for _, file := range []string{"/usr" + name, name} {
		if executable(file) {
			return file
		}
	}
	return ""
}

func Systemctl() string { return fixed("/bin/systemctl") }
func Runuser() string   { return fixed("/sbin/runuser") }
func Pgrep() string     { return fixed("/bin/pgrep") }
