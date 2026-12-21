// Package release verifies a detached Windows release manifest against a
// public key obtained out of band. It has no private key or signing logic.
package release

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The application version, bundled upstream baseline and MSI product
// version are separate. This directory has no approved upgrade channel.
const (
	WindowsDevelopment  = "v0.0.0-dev"
	WindowsMigration    = "v0.0.0-dev.migration"
	WindowsPreserve     = "v0.0.0-dev.preserve"
	WindowsRecovery     = "v0.0.0-dev.recovery"
	WindowsSetup        = "v0.0.0-dev.setup"
	WindowsPreview      = "v0.0.0-dev.preview"
	WindowsTrialTags    = "ts_omit_logtail,observer_full,observer_migration"
	WindowsPreserveTags = "ts_omit_logtail,observer_full,observer_preserve"
	WindowsCoreBase     = "1.106.6"
	WindowsRevision     = "bd219a1824803eebe7d61aa7454d94c684f2d22d"
	WindowsModuleSum    = "h1:B74p2QKw74hoeP8ZMTW33+xxdfD81ZA6IQrC5pWStM4="
	WindowsCoreShort    = WindowsCoreBase + "-dev"
	WindowsCoreLong     = WindowsCoreShort + "-observer-full"
	WindowsWizard       = "Windows setup wizard v1 for " + WindowsCoreBase + "."
)

// CanPreserveWindows is deliberately narrower than the relogin version
// check. Each entry requires a stock -> Full -> stock -> Full store test.
func CanPreserveWindows(version string) bool {
	switch version {
	case "1.104.7", "1.106.4", "1.106.6":
		return true
	}
	return false
}

// Read only the build record bound to the already verified release.
func BuildRecord(ctx context.Context, dir string, want [sha256.Size]byte) (data []byte, err error) {
	root, err := openRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	var b bytes.Buffer
	if err := read(ctx, root, "BUILD.txt", 4<<20, &b); err != nil || sha256.Sum256(b.Bytes()) != want {
		return nil, ErrInvalid
	}
	return b.Bytes(), nil
}

// Signed development targets from previous baselines share a version label.
func CurrentWindowsBuild(record []byte, version string) bool {
	if version != WindowsPreserve && version != WindowsMigration && version != WindowsDevelopment || len(record) > 4<<20 {
		return false
	}
	// Don't match isolated strings elsewhere in the Go build information.
	header, _, ok := bytes.Cut(record, []byte("\n\n"))
	if !ok || len(header) > 4096 {
		return false
	}
	lines := strings.Split(string(header), "\n")
	patches := []string{"0001-magicsock-observer-hooks.patch", "0002-linux-full-localapi.patch", "0003-windows-isolated-migration.patch"}
	if version == WindowsPreserve {
		patches = append(patches, "0004-windows-preserve-identity.patch")
	}
	patches = append(patches, "0005-windows-full-revision.patch")
	if len(lines) != 7+len(patches) || lines[0] != "Tailnet Observer Windows Full amd64 "+version ||
		!strings.HasPrefix(lines[1], "Private development build. Unsigned. ") ||
		lines[2] != "Toolchain go1.27.4" || lines[3] != "Upstream tailscale.com@v"+WindowsCoreBase ||
		lines[4] != "Revision "+WindowsRevision || lines[5] != "Module "+WindowsModuleSum ||
		lines[6] != "Core and CLI "+WindowsCoreLong+" ("+WindowsCoreShort+")" {
		return false
	}
	for index, name := range patches {
		digest, tail, ok := strings.Cut(strings.TrimPrefix(lines[index+7], "Patch "), "  ")
		if !ok || !strings.HasPrefix(lines[index+7], "Patch ") || tail != name || !patchDigest.MatchString(digest) {
			return false
		}
	}
	for _, prefix := range []string{"Toolchain ", "Upstream ", "Revision ", "Module ", "Core and CLI "} {
		if bytes.Count(record, []byte("\n"+prefix)) != 1 {
			return false
		}
	}
	return bytes.Count(record, []byte("\nPatch ")) == len(patches)
}

var patchDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

const (
	Sums      = "SHA256SUMS"
	Manifest  = "RELEASE_MANIFEST.txt"
	Signature = Manifest + ".sig"
)

var ErrInvalid = errors.New("release identity, signature or payload invalid")
var fileName = regexp.MustCompile("^[A-Za-z0-9][a-zA-Z0-9._-]{0,95}$")
var semver = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[a-z0-9]+([.-][a-z0-9]+)*)?$`)

type Target struct{ Version, Arch string }

func (t Target) valid() bool {
	return (t.Arch == "amd64" || t.Arch == "arm64") && len(t.Version) <= 64 && semver.MatchString(t.Version)
}

func Describe(t Target, sums []byte) ([]byte, error) {
	if !t.valid() || len(sums) == 0 || len(sums) > 32768 {
		return nil, ErrInvalid
	}
	return fmt.Appendf(nil, "Tailnet Observer Windows Full v1\nversion=%s\narch=%s\nsha256sums=%x\n", t.Version, t.Arch, sha256.Sum256(sums)), nil
}

func validName(name string) bool {
	if !fileName.MatchString(name) || strings.HasSuffix(name, ".") || strings.Contains(name, "..") || !filepath.IsLocal(name) {
		return false
	}
	stem, _, _ := strings.Cut(strings.ToLower(name), ".")
	switch stem {
	case "con", "prn", "aux", "nul":
		return false
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "com") || strings.HasPrefix(stem, "lpt")) && stem[3] >= '0' && stem[3] <= '9' {
		return false
	}
	return true
}

func openRoot(ctx context.Context, path string) (*os.Root, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" {
		return nil, ErrInvalid
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, ErrInvalid
	}
	return os.OpenRoot(path)
}

func read(ctx context.Context, root *os.Root, name string, limit int64, w io.Writer) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validName(name) {
		return ErrInvalid
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit {
		return ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return ErrInvalid
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || actual.Size() != st.Size() {
		return ErrInvalid
	}
	buf := make([]byte, 64<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := f.Read(buf)
		total += int64(n)
		if total > st.Size() {
			return ErrInvalid
		}
		if n > 0 {
			if num, writeErr := w.Write(buf[:n]); writeErr != nil || num != n {
				return ErrInvalid
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil || n == 0 {
			return ErrInvalid
		}
	}
	after, err := root.Lstat(name)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(st, after) || after.Size() != total || total != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return ErrInvalid
	}
	return ctx.Err()
}

func inventory(ctx context.Context, root *os.Root, metadata int, measured map[string][sha256.Size]byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	all, readErr := dir.ReadDir(132)
	if err := errors.Join(readErr, dir.Close()); err != nil || len(all) > 128+metadata || len(all) <= metadata {
		return nil, ErrInvalid
	}
	names := make([]string, 0, len(all))
	seen := make(map[string]bool)
	meta := map[string]bool{Sums: true, Manifest: true, Signature: true}
	for _, e := range all {
		name := e.Name()
		key := strings.ToLower(name)
		if !validName(name) || !e.Type().IsRegular() || seen[key] {
			return nil, ErrInvalid
		}
		seen[key] = true
		if meta[name] {
			continue
		}
		if strings.EqualFold(name, Sums) || strings.EqualFold(name, Manifest) || strings.EqualFold(name, Signature) {
			return nil, ErrInvalid
		}
		names = append(names, name)
	}
	if len(names)+metadata != len(all) || !seen["build.txt"] {
		return nil, ErrInvalid
	}
	sort.Strings(names)
	var buf bytes.Buffer
	for _, name := range names {
		h := sha256.New()
		if err := read(ctx, root, name, 1<<30, h); err != nil {
			return nil, err
		}
		digest := [sha256.Size]byte(h.Sum(nil))
		fmt.Fprintf(&buf, "%x  %s\n", digest, name)
		if measured != nil {
			measured[name] = digest
		}
	}
	return buf.Bytes(), nil
}

// Prepare creates unsigned checksums only, exclusively in a fresh build
// tree. The builder drops the entire temporary tree on any failure.
func Prepare(ctx context.Context, dir string, t Target) (err error) {
	if !t.valid() {
		return ErrInvalid
	}
	root, err := openRoot(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	sums, err := inventory(ctx, root, 0, nil)
	if err != nil {
		return err
	}
	manifest, err := Describe(t, sums)
	if err != nil {
		return err
	}
	for _, part := range []struct {
		name string
		data []byte
	}{{Sums, sums}, {Manifest, manifest}} {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := root.OpenFile(part.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		n, werr := f.Write(part.data)
		if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
			return err
		}
		if n != len(part.data) {
			return io.ErrShortWrite
		}
	}
	return ctx.Err()
}

// Verify authenticates exact manifest bytes before reading any executable.
// A missing signature, unexpected target or extra directory entry is fatal.
func Verify(ctx context.Context, dir string, want Target, key ed25519.PublicKey) error {
	return verify(ctx, dir, want, key, nil)
}

// VerifiedFiles returns the exact digests measured by a successful Verify.
// Consumers must not reopen an unauthenticated checksum file to compare a
// second set of files. No partial result escapes on error, even at close.
func VerifiedFiles(ctx context.Context, dir string, want Target, key ed25519.PublicKey) (map[string][sha256.Size]byte, error) {
	measured := make(map[string][sha256.Size]byte)
	if err := verify(ctx, dir, want, key, measured); err != nil {
		return nil, err
	}
	return measured, nil
}

func verify(ctx context.Context, dir string, want Target, key ed25519.PublicKey, measured map[string][sha256.Size]byte) (err error) {
	if len(key) != ed25519.PublicKeySize || !want.valid() {
		return ErrInvalid
	}
	root, err := openRoot(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	var sig, manifest, sums bytes.Buffer
	for _, item := range []struct {
		name string
		size int64
		dst  *bytes.Buffer
	}{{Signature, ed25519.SignatureSize, &sig}, {Manifest, 512, &manifest}, {Sums, 32768, &sums}} {
		if err := read(ctx, root, item.name, item.size, item.dst); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return ErrInvalid
			}
			return err
		}
	}
	if !ed25519.Verify(key, manifest.Bytes(), sig.Bytes()) {
		return ErrInvalid
	}
	expected, err := Describe(want, sums.Bytes())
	if err != nil || !bytes.Equal(expected, manifest.Bytes()) {
		return ErrInvalid
	}
	actual, err := inventory(ctx, root, 3, measured)
	if err != nil {
		return err
	}
	if !bytes.Equal(sums.Bytes(), actual) {
		return ErrInvalid
	}
	return ctx.Err()
}
