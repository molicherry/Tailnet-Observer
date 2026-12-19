//go:build !android

package embedded

func sameAndroidDirectory(_, _ string) bool { return false }
