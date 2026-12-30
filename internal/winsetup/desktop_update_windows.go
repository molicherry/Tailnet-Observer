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

	"github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

func archiveRevisions() []string {
	return []string{"21h", "22b", "22d", "22e", "23a", "23b", "23c", "23d", "23e", "23f", "24a", "24b", "24c", "24d", "25c", "25d", "25e", "25f", "25g", "25h", "25h-r4", "25i"}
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
			if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
				errors.Is(err, windows.ERROR_USER_MAPPED_FILE) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				if name == desktopExe {
					return desktopImage
				}
				return desktopAgent
			}
			return errDesktop
		}
		if windows.CloseHandle(h) != nil {
			return errDesktop
		}
	}
	return nil
}

// All read pins owned by the close operation must be released first.
// A missing or invalid file is not a transient lock. Never wait it out.
func waitDesktopIdle(ctx context.Context, dir string) error {
	var last error
	err := waitClient(ctx, func() bool {
		last = idleDesktop(dir)
		return !errors.Is(last, errDesktopBusy)
	})
	if last != nil {
		return last
	}
	return err
}

// A reader can acquire the executable again between process exit and the
// final inventory check. Wait only on a sharing conflict. After waiting,
// check the directory identity and the entire release again, including
// notices and build records. A failed move is never repeated here.
func verifyIdleRelease(ctx context.Context, dir, revision string, verify func(context.Context, string) (string, error)) error {
	original, err := directoryID(dir)
	if err != nil {
		return errDesktop
	}
	for attempt := 0; ; attempt++ {
		if found, e := verify(ctx, dir); e != nil || found != revision {
			return errDesktop
		}
		if current, e := directoryID(dir); e != nil || !os.SameFile(original, current) || ctx.Err() != nil {
			return errDesktop
		}
		if err = idleDesktop(dir); !errors.Is(err, errDesktopBusy) || attempt >= 3 {
			return err
		}
		if attempt == 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
		}
		if err = waitDesktopIdle(ctx, dir); err != nil {
			return err
		}
	}
}

// The old desktop is archived outside the ephemeral stage. If power fails
// after the first rename, the next run verifies the archive before resuming.
// Neither installed directory is ever recursively removed.
func exchangeDesktop(ctx context.Context, src, live, revision string, activate wincollector.Activate, validate func(context.Context, string, bool) error) (err error) {
	if activate == nil || validate == nil || !slices.Contains(archiveRevisions(), revision) || filepath.Clean(live) != live || !filepath.IsAbs(live) || filepath.Base(live) != windowsfull.DesktopDirectory ||
		filepath.Dir(filepath.Dir(src)) != filepath.Dir(live) || filepath.Base(src) != "Desktop" || ctx.Err() != nil {
		return errDesktop
	}
	archive := live + ".previous-" + revision
	if _, e := os.Lstat(archive); !errors.Is(e, os.ErrNotExist) {
		return errDesktop
	}
	if validate(ctx, src, false) != nil {
		return errDesktop
	}
	if err := validate(ctx, live, true); err != nil {
		return errors.Join(errDesktop, err)
	}
	oldID, e := directoryID(live)
	if e != nil {
		return errDesktop
	}
	newID, e := directoryID(src)
	if e != nil || ctx.Err() != nil || moveNew(live, archive) != nil {
		return errDesktop
	}
	published, validated := false, false
	defer func() {
		if err == nil || errors.Is(err, wincollector.ErrInUse) {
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
			destination := live + ".unverified"
			if validated {
				// A launch failure is retryable. Only a still-verified, idle
				// candidate may go back into our private staging directory.
				if validate(rollback, live, false) != nil || idleDesktop(live) != nil {
					err = errors.Join(err, errChanged)
					return
				}
				destination = src
			}
			if fi, e := directoryID(live); e != nil || !os.SameFile(fi, newID) || moveNew(live, destination) != nil {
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
	validated = true
	return activate(ctx)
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
		verify := func(c context.Context, previous bool) bool {
			if !previous {
				return pinDesktop(c, live, files) == nil
			}
			old, err := previousDesktop(c, live)
			return err == nil && old == revision
		}
		return wincollector.WithUpdate(ctx, live, verify, func(activate wincollector.Activate) error {
			// Do not disturb a running client until the entire replacement
			// has been staged and verified. Never signal an archival fixture.
			if idleDesktop(live) != nil {
				if err := closePriorDesktop(ctx, live, revision); err != nil {
					return err
				}
			}
			return exchangeDesktop(ctx, src, live, revision, activate, func(c context.Context, path string, old bool) error {
				if old {
					return verifyIdleRelease(c, path, revision, previousDesktop)
				}
				return pinDesktop(c, path, files)
			})
		})
	})
}
