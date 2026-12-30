package release

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
)

// A single customer executable contains the exact signed launcher followed
// by a canonical ZIP of its six small, non-executable release files. The
// authenticated content is identical to the publisher's detached directory.
const (
	SetupName         = "Observer-Setup-x64.exe"
	SingleSetupRecord = "Distribution: self-contained Windows setup v1 with integrated diagnostics."
	setupLimit        = 256 << 20
	trailerLimit      = 64 << 10
)

// Both categories remain invalid releases. Never include file data or
// underlying I/O messages in the result used by the Windows launcher.
type setupFileError string

func (e setupFileError) Error() string { return string(e) }
func (e setupFileError) Unwrap() error { return ErrInvalid }

const (
	ErrSetupRead     setupFileError = "cannot read setup image"
	ErrSetupMetadata setupFileError = "missing or malformed setup metadata"
)

var setupEntries = [...]struct {
	name  string
	limit int64
}{
	{"BUILD.txt", 16 << 10},
	{"Go-LICENSE.txt", 12 << 10},
	{"Sys-LICENSE.txt", 16 << 10},
	{Sums, 1024},
	{Manifest, 512},
	{Signature, ed25519.SignatureSize},
}

type setupMetadata map[string][]byte

func (m setupMetadata) encode() ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, part := range setupEntries {
		raw := m[part.name]
		if len(raw) == 0 || int64(len(raw)) > part.limit {
			return nil, ErrInvalid
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: part.name, Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if n, err := w.Write(raw); err != nil || n != len(raw) {
			return nil, ErrInvalid
		}
	}
	if err := z.Close(); err != nil || buf.Len() > trailerLimit {
		return nil, ErrInvalid
	}
	return buf.Bytes(), nil
}

// Only stored, bounded data is accepted. No names are ever resolved on
// disk. Exact re-encoding also binds ordering, offsets and every ZIP header.
func readSetupMetadata(ctx context.Context, tail []byte) (setupMetadata, int, error) {
	z, err := zip.NewReader(bytes.NewReader(tail), int64(len(tail)))
	if err != nil || len(z.File) != len(setupEntries) || z.Comment != "" {
		return nil, 0, ErrInvalid
	}
	m := make(setupMetadata, len(setupEntries))
	for i, part := range setupEntries {
		f := z.File[i]
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if f.Name != part.name || f.Method != zip.Store || f.UncompressedSize64 == 0 ||
			f.UncompressedSize64 > uint64(part.limit) || f.CompressedSize64 != f.UncompressedSize64 {
			return nil, 0, ErrInvalid
		}
		src, err := f.Open()
		if err != nil {
			return nil, 0, ErrInvalid
		}
		raw, err := io.ReadAll(io.LimitReader(src, part.limit+1))
		if src.Close() != nil || err != nil || uint64(len(raw)) != f.UncompressedSize64 {
			return nil, 0, ErrInvalid
		}
		m[part.name] = raw
	}
	canonical, err := m.encode()
	if err != nil || !bytes.HasSuffix(tail, canonical) {
		return nil, 0, ErrInvalid
	}
	return m, len(canonical), nil
}

func (m setupMetadata) authorized(key ed25519.PublicKey) bool {
	expected, err := Describe(Target{WindowsSetup, "amd64"}, m[Sums])
	return err == nil && bytes.Count(m["BUILD.txt"], []byte("Distribution:")) == 1 &&
		bytes.Contains(m["BUILD.txt"], []byte("\n"+SingleSetupRecord+"\n")) &&
		len(key) == ed25519.PublicKeySize && bytes.Equal(expected, m[Manifest]) &&
		ed25519.Verify(key, expected, m[Signature])
}

func (m setupMetadata) matches(body []byte) bool {
	var sums bytes.Buffer
	for _, name := range []string{"BUILD.txt", "Go-LICENSE.txt", SetupName, "Sys-LICENSE.txt"} {
		if name == SetupName {
			fmt.Fprintf(&sums, "%x  %s\n", body, name)
		} else {
			fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(m[name]), name)
		}
	}
	return bytes.Equal(sums.Bytes(), m[Sums])
}

// PackSetup copies one already signed and pinned release. The caller must
// discard any partial output and verify the completed file before publishing.
func PackSetup(ctx context.Context, dir string, key ed25519.PublicKey, dst io.Writer) (err error) {
	if dst == nil {
		return ErrInvalid
	}
	if err := Verify(ctx, dir, Target{WindowsSetup, "amd64"}, key); err != nil {
		return err
	}
	root, err := openRoot(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	m := make(setupMetadata, len(setupEntries))
	for _, part := range setupEntries {
		var b bytes.Buffer
		if err := read(ctx, root, part.name, part.limit, &b); err != nil {
			return err
		}
		m[part.name] = b.Bytes()
	}
	if !m.authorized(key) {
		return ErrInvalid
	}
	h := sha256.New()
	if err := read(ctx, root, SetupName, setupLimit, io.MultiWriter(h, dst)); err != nil {
		return err
	}
	if !m.matches(h.Sum(nil)) {
		return ErrInvalid
	}
	data, err := m.encode()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if n, err := dst.Write(data); err != nil || n != len(data) {
		return errors.Join(err, io.ErrShortWrite)
	}
	return ctx.Err()
}

// VerifySetupFile validates a complete self-contained x64 distribution
// with an independently pinned key. It never executes or extracts the file.
func VerifySetupFile(ctx context.Context, src io.ReaderAt, size int64, key ed25519.PublicKey) error {
	return verifySetupFile(ctx, src, size, key, "")
}

const UpdateVersionLine = "Observer update version: "

// VerifySetupVersion additionally requires the setup signer's build record
// to name the version independently offered by the channel signer. Earlier
// signed offline packages remain valid only for manual installation.
func VerifySetupVersion(ctx context.Context, src io.ReaderAt, size int64, key ed25519.PublicKey, version string) error {
	if version == "" || len(version) > 64 || bytes.ContainsAny([]byte(version), "\r\n\x00") {
		return ErrInvalid
	}
	return verifySetupFile(ctx, src, size, key, version)
}

func verifySetupFile(ctx context.Context, src io.ReaderAt, size int64, key ed25519.PublicKey, version string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if src == nil || size <= 0 || size > setupLimit+trailerLimit || len(key) != ed25519.PublicKeySize {
		return ErrInvalid
	}
	tail := make([]byte, min(int64(trailerLimit), size))
	if n, err := src.ReadAt(tail, size-int64(len(tail))); err != nil || n != len(tail) {
		return ErrSetupRead
	}
	m, n, err := readSetupMetadata(ctx, tail)
	if errors.Is(err, ErrInvalid) {
		return ErrSetupMetadata
	}
	if err != nil {
		return err
	}
	payload := size - int64(n)
	if payload <= 0 || payload > setupLimit || !m.authorized(key) {
		return ErrInvalid
	}
	if version != "" && (bytes.Count(m["BUILD.txt"], []byte(UpdateVersionLine)) != 1 ||
		!bytes.Contains(m["BUILD.txt"], []byte("\n"+UpdateVersionLine+version+"\n"))) {
		return ErrInvalid
	}
	body := io.NewSectionReader(src, 0, payload)
	buf := make([]byte, 64<<10)
	h := sha256.New()
	for payload > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(body, buf[:min(payload, int64(len(buf)))])
		if err != nil || n == 0 {
			return ErrSetupRead
		}
		if _, err := h.Write(buf[:n]); err != nil {
			return err
		}
		payload -= int64(n)
	}
	if !m.matches(h.Sum(nil)) {
		return ErrInvalid
	}
	return ctx.Err()
}
