package embedded

import (
	"os"
	"path"
	"strings"
)

// Some Android versions expose the primary user's app data through a single
// system symlink. Accept only that spelling of the caller's own files tree.
// See ADR-0041. All subsequent access uses the canonical directory.
func primaryAppDirectory(dir, real string, uid int, lstat func(string) (os.FileInfo, int), readlink func(string) (string, error)) bool {
	const alias, target = "/data/user/0", "/data/data"
	// android.os.Process.FIRST_APPLICATION_UID .. LAST_APPLICATION_UID.
	if uid < 10000 || uid > 19999 || path.Clean(dir) != dir {
		return false
	}
	suffix, ok := strings.CutPrefix(dir, alias+"/")
	app, rest, _ := strings.Cut(suffix, "/")
	if !ok || app == "" || !strings.HasPrefix(rest, "files/") || real != target+"/"+suffix {
		return false
	}
	link, owner := lstat(alias)
	if link == nil || link.Mode().Type() != os.ModeSymlink || (owner != 0 && owner != 1000) {
		return false
	}
	if dst, err := readlink(alias); err != nil || dst != target {
		return false
	}
	for part := suffix; part != "."; part = path.Dir(part) {
		a, ownerA := lstat(alias + "/" + part)
		b, ownerB := lstat(target + "/" + part)
		if a == nil || b == nil || ownerA != uid || ownerB != uid ||
			a.Mode().Type() != os.ModeDir || b.Mode().Type() != os.ModeDir ||
			(a.Mode()|b.Mode()).Perm()&0002 != 0 || !os.SameFile(a, b) {
			return false
		}
	}
	return true
}
