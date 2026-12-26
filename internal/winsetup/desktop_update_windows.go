//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

func archiveRevisions() []string {
	return []string{"21h", "22b", "22d", "22e", "23a", "23b", "23c", "23d", "23e", "23f", "24a"}
}

func previousDesktop(ctx context.Context, dir string) (string, error) {
	var lock windowsfull.TrialLock
	revision, err := lock.PinPreviousDesktop(ctx, dir)
	return revision, errors.Join(err, lock.Close())
}

// An exclusive write handle is still mandatory after the normal exit
// request. A closing window alone says nothing about mapped executables.
func idleDesktop(dir string) error {
	for _, name := range []string{desktopExe, "observer-agent-full.exe"} {
		path, err := windows.UTF16PtrFromString(filepath.Join(dir, name))
		if err != nil {
			return errDesktop
		}
		h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return errDesktop
		}
		if windows.CloseHandle(h) != nil {
			return errDesktop
		}
	}
	return nil
}

// The old desktop is archived outside the ephemeral stage. If power fails
// after the first rename, the next run verifies the archive before resuming.
// Neither installed directory is ever recursively removed.
func exchangeDesktop(ctx context.Context, src, live, revision string, validate func(context.Context, string, bool) error) (err error) {
	if !slices.Contains(archiveRevisions(), revision) || filepath.Clean(live) != live || !filepath.IsAbs(live) || filepath.Base(live) != windowsfull.DesktopDirectory ||
		filepath.Dir(filepath.Dir(src)) != filepath.Dir(live) || filepath.Base(src) != "Desktop" || ctx.Err() != nil {
		return errDesktop
	}
	archive := live + ".previous-" + revision
	if _, e := os.Lstat(archive); !errors.Is(e, os.ErrNotExist) {
		return errDesktop
	}
	if validate(ctx, src, false) != nil || validate(ctx, live, true) != nil {
		return errDesktop
	}
	oldID, e := directoryID(live)
	if e != nil {
		return errDesktop
	}
	newID, e := directoryID(src)
	if e != nil || ctx.Err() != nil || moveNew(live, archive) != nil {
		return errDesktop
	}
	published := false
	defer func() {
		if err == nil {
			return
		}
		rollback, done := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer done()
		if fi, e := directoryID(archive); e != nil || !os.SameFile(fi, oldID) || validate(rollback, archive, true) != nil {
			err = errors.Join(err, errChanged)
			return
		}
		if published {
			// Retain an unverified installation outside the temporary stage.
			// A failed final check never authorizes executing or deleting it.
			if fi, e := directoryID(live); e != nil || !os.SameFile(fi, newID) || moveNew(live, live+".unverified") != nil {
				err = errors.Join(err, errChanged)
				return
			}
		}
		if moveNew(archive, live) != nil || validate(rollback, live, true) != nil {
			err = errors.Join(err, errChanged)
		}
	}()
	if fi, e := directoryID(archive); e != nil || !os.SameFile(fi, oldID) || validate(ctx, archive, true) != nil || ctx.Err() != nil {
		return errDesktop
	}
	if moveNew(src, live) != nil {
		return errDesktop
	}
	published = true
	if fi, e := directoryID(live); e != nil || !os.SameFile(fi, newID) || validate(ctx, live, false) != nil || ctx.Err() != nil {
		return errDesktop
	}
	return nil
}

func updateDesktop(ctx context.Context, live string, files fs.FS) error {
	revision, err := previousDesktop(ctx, live)
	if err != nil || windowsfull.TrialLocation(ctx, live+".previous-"+revision, true) != "missing" ||
		windowsfull.TrialLocation(ctx, live+".unverified", true) != "missing" {
		return errDesktop
	}
	return withStage(ctx, filepath.Dir(live), func(stage string) error {
		src := filepath.Join(stage, "Desktop")
		if newDir(ctx, src, true) != nil || CopyPart(ctx, files, src) != nil || pinDesktop(ctx, src, files) != nil {
			return errDesktop
		}
		// Do not disturb a running client until the entire replacement
		// has been staged and verified. Never signal an archival fixture.
		if idleDesktop(live) != nil {
			if err := closePriorDesktop(ctx, live, revision); err != nil {
				return err
			}
		}
		return exchangeDesktop(ctx, src, live, revision, func(c context.Context, path string, old bool) error {
			if old {
				if found, err := previousDesktop(c, path); err != nil || found != revision || idleDesktop(path) != nil {
					return errDesktop
				}
				return nil
			}
			return pinDesktop(c, path, files)
		})
	})
}
