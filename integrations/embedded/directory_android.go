package embedded

import (
	"os"
	"syscall"
)

func sameAndroidDirectory(dir, real string) bool {
	return primaryAppDirectory(dir, real, os.Geteuid(), androidFileOwner, os.Readlink)
}

func androidFileOwner(name string) (os.FileInfo, int) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, -1
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return nil, -1
	}
	return info, int(stat.Uid)
}
