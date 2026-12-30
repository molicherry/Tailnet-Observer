package winsetup

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Compile-time inputs for the launcher. Empty keys disable that route. No
// registry, environment variable or command line can provide a trust root.
type Keys struct {
	Setup, Migration, Installer string
}

func public(value string) ed25519.PublicKey {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != ed25519.PublicKeySize || bytes.Equal(raw, make([]byte, ed25519.PublicKeySize)) || hex.EncodeToString(raw) != value {
		return nil
	}
	return raw
}

func (k Keys) Valid() bool {
	if public(k.Setup) == nil || k.Migration == "" && k.Installer == "" {
		return false
	}
	if k.Migration != "" && (public(k.Migration) == nil || k.Migration == k.Setup) {
		return false
	}
	return k.Installer == "" || public(k.Installer) != nil && k.Installer != k.Migration && k.Installer != k.Setup
}

func (k Keys) supports(r route) bool {
	return k.Valid() && (r == clean && k.Installer != "" || (r == preserve || r == resume) && k.Migration != "")
}

var errPackage = errors.New("Windows setup package could not be authenticated")

// Verify the materialized bytes, including build pin, dedicated tags,
// fixed inventory, release target, driver and recovery trust anchor.
func CheckPayload(ctx context.Context, root string, keys Keys) (err error) {
	if !keys.Valid() {
		return errPackage
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if keys.Installer != "" {
		if err := lock.VerifyInstaller(ctx, filepath.Join(root, "Clean"), public(keys.Installer)); err != nil {
			return errPackage
		}
	}
	if keys.Migration != "" {
		key := public(keys.Migration)
		if err := lock.VerifyWizard(ctx, filepath.Join(root, "Recovery"), key); err != nil {
			return errPackage
		}
		p := windowsfull.TrialPaths{FullDir: filepath.Join(root, "Full")}
		if _, _, err := lock.VerifyPreservedTrial(ctx, p, key); err != nil {
			return errPackage
		}
	}
	maintenance := filepath.Join(root, "Maintenance")
	switch windowsfull.TrialLocation(ctx, maintenance, true) {
	case "missing":
	case "present":
		if keys.Migration == "" || keys.Installer == "" ||
			lock.VerifyMaintenance(ctx, maintenance, public(keys.Migration)) != nil ||
			windowsfull.ManifestDigest(ctx, maintenance) != targetMaintenance ||
			!matchesMaintenance(ctx, maintenance) ||
			windowsfull.ManifestDigest(ctx, filepath.Join(root, "Full")) != windowsupdate.Full ||
			windowsfull.ManifestDigest(ctx, filepath.Join(root, "Recovery")) != targetRecovery ||
			windowsfull.ManifestDigest(ctx, filepath.Join(root, "Clean")) != targetMSI {
			return errPackage
		}
	default:
		return errPackage
	}
	return ctx.Err()
}

// Copy only regular top-level files into a newly created directory. All
// payloads are rechecked by name and digest before build or publication.
func CopyPart(ctx context.Context, src fs.FS, dest string) (err error) {
	entries, err := fs.ReadDir(src, ".")
	if err != nil || len(entries) == 0 || len(entries) > 32 {
		return errPackage
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || !filepath.IsLocal(name) || name != filepath.Base(name) || strings.ContainsAny(name, ":/\\") || strings.HasSuffix(name, ".") || strings.TrimSpace(name) != name {
			return errPackage
		}
		st, err := entry.Info()
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 128<<20 {
			return errPackage
		}
		total += st.Size()
		if total > 192<<20 {
			return errPackage
		}
		if err := copyOne(ctx, root, src, name, st.Size()); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func copyOne(ctx context.Context, dst *os.Root, src fs.FS, name string, size int64) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	in, err := src.Open(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	out, err := dst.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	buf := make([]byte, 64<<10)
	n, err := io.CopyBuffer(out, io.LimitReader(checkedReader{ctx, in}, size+1), buf)
	if err != nil || n != size {
		return errors.Join(err, errPackage)
	}
	return errors.Join(ctx.Err(), out.Sync())
}

type checkedReader struct {
	ctx context.Context
	io.Reader
}

func (r checkedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func samePart(ctx context.Context, payload fs.FS, part, dir string) bool {
	signature, err := fs.ReadFile(payload, part+"/"+release.Signature)
	return err == nil && windowsfull.MatchSignature(ctx, dir, signature)
}
