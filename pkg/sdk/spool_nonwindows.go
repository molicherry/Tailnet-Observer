//go:build !windows

package sdk

import (
	"fmt"
	"os"
)

func createSpoolTemp(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".spool-*.tmp")
}

func protectSpoolTemp(f *os.File) error {
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	return checkSpoolPermissions(f)
}

func checkSpoolPermissions(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if got := info.Mode().Perm(); got != 0o600 {
		return fmt.Errorf("expected mode 0600, got %04o", got)
	}
	return nil
}
