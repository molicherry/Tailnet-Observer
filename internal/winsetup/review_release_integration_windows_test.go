//go:build windows && amd64 && integration && observer_setup_serverlab && observer_setup_ui && observer_stock_revision

package winsetup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Only the disposable server review uses this barrier. A Windows child can
// exit before the image can be removed. Bind the copy while the signature
// verifier still pins it. Never retry recursive removal of a directory.
type reviewedSetup struct {
	root       string
	dir, image fs.FileInfo
	digest     string
}

func rememberReviewCopy(base, digest string) (reviewedSetup, error) {
	r := reviewedSetup{root: filepath.Join(base, "Client"), digest: digest}
	var err error
	if r.dir, err = directoryID(r.root); err != nil {
		return reviewedSetup{}, err
	}
	f, err := os.Open(filepath.Join(r.root, windowsfull.SetupName))
	if err != nil {
		return reviewedSetup{}, err
	}
	r.image, err = f.Stat()
	if err = errors.Join(err, f.Close()); err != nil {
		return reviewedSetup{}, err
	}
	if !r.image.Mode().IsRegular() || r.image.Size() < 1 || len(digest) != 2*sha256.Size {
		return reviewedSetup{}, errPackage
	}
	return r, nil
}

func (r reviewedSetup) release(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	path := filepath.Join(r.root, windowsfull.SetupName)
	pending := false
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		current, err := directoryID(r.root)
		if err != nil || !os.SameFile(current, r.dir) {
			return errPackage
		}
		info, err := os.Lstat(path)
		if pending && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			if !info.Mode().IsRegular() || info.Size() != r.image.Size() || !os.SameFile(info, r.image) {
				return errPackage
			}
			if !pending {
				err = r.releaseHandle(ctx, path)
				if err == nil {
					pending = true
					continue
				}
			}
		}
		if err != nil && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) &&
			!errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION) &&
			!errors.Is(err, windows.ERROR_DELETE_PENDING) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Recheck the signed digest under exclusive access and dispose of only
// this handle. A changed path, reparse point or second link stops review.
func (r reviewedSetup) releaseHandle(ctx context.Context, path string) (err error) {
	u, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(u, windows.GENERIC_READ|windows.DELETE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	defer func() { err = errors.Join(err, f.Close()) }()
	var info windows.ByHandleFileInformation
	obj, err := f.Stat()
	const forbidden = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DEVICE | windows.FILE_ATTRIBUTE_OFFLINE
	if err != nil || !os.SameFile(r.image, obj) || windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 || info.FileAttributes&forbidden != 0 {
		return errPackage
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(f, r.image.Size()+1))
	if err != nil || n != r.image.Size() || hex.EncodeToString(sum.Sum(nil)) != r.digest {
		return errPackage
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var dispose byte = 1
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &dispose, 1)
}

func TestReviewCopyRelease(t *testing.T) {
	for _, name := range []string{"temporary-hold", "timeout", "changed", "replaced", "linked", "different-directory", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "Client")
			path := filepath.Join(root, windowsfull.SetupName)
			body := []byte("review fixture")
			makeCopy := func() {
				t.Helper()
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			makeCopy()
			r, err := rememberReviewCopy(base, labDigest(body))
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "temporary-hold", "timeout":
				// Real file sharing, deterministic retry and expiry clocks.
				synctest.Test(t, func(t *testing.T) {
					hold, e := os.Open(path)
					if e != nil {
						t.Fatal(e)
					}
					closeFile := func() {
						if e := hold.Close(); e != nil {
							t.Error(e)
						}
					}
					if name == "temporary-hold" {
						time.AfterFunc(250*time.Millisecond, closeFile)
					} else {
						defer closeFile()
					}
					start := time.Now()
					e = r.release(t.Context())
					if name == "temporary-hold" {
						if e != nil || time.Since(start) < 250*time.Millisecond {
							t.Fatal("early or failed release", e)
						}
						if _, e = os.Lstat(path); !errors.Is(e, fs.ErrNotExist) {
							t.Fatal("review image still present")
						}
					} else if !errors.Is(e, context.DeadlineExceeded) || time.Since(start) != 15*time.Second {
						t.Fatal("unbounded wait", e)
					}
				})
				if name == "temporary-hold" {
					return
				}
			case "cancelled":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if !errors.Is(r.release(ctx), context.Canceled) {
					t.Fatal("ignored cancellation")
				}
			default:
				switch name {
				case "changed":
					if err := os.WriteFile(path, []byte("review fixturX"), 0600); err != nil {
						t.Fatal(err)
					}
				case "replaced":
					if err := os.Rename(path, path+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, body, 0600); err != nil {
						t.Fatal(err)
					}
				case "linked":
					if err := os.Link(path, path+".other"); err != nil {
						t.Fatal(err)
					}
				case "different-directory":
					if err := os.Rename(root, root+".old"); err != nil {
						t.Fatal(err)
					}
					makeCopy()
				}
				if !errors.Is(r.release(t.Context()), errPackage) {
					t.Fatal("did not refuse changed evidence")
				}
			}
			if info, e := os.Lstat(path); e != nil || !info.Mode().IsRegular() {
				t.Fatal("unverified copy removed")
			}
		})
	}
}
