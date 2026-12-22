package release

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Non-executable placeholders, with an in-memory test key only.
func setupFixture(t *testing.T, target Target, record string) (string, ed25519.PublicKey, []byte) {
	t.Helper()
	dir := t.TempDir()
	body := bytes.Repeat([]byte("synthetic launcher marker"), 6901)
	for file, raw := range map[string][]byte{
		"BUILD.txt":       []byte("synthetic\n" + record + "\n"),
		"Go-LICENSE.txt":  []byte("one"),
		"Sys-LICENSE.txt": []byte("two"),
		SetupName:         body,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Prepare(t.Context(), dir, target); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(priv)
	doc, err := os.ReadFile(filepath.Join(dir, Manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Signature), ed25519.Sign(priv, doc), 0600); err != nil {
		t.Fatal(err)
	}
	return dir, pub, body
}

func TestSingleSetupExactContent(t *testing.T) {
	ctx := t.Context()
	dir, key, body := setupFixture(t, Target{WindowsSetup, "amd64"}, SingleSetupRecord)
	var a, b bytes.Buffer
	for _, w := range []*bytes.Buffer{&a, &b} {
		if err := PackSetup(ctx, dir, key, w); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) || !bytes.HasPrefix(a.Bytes(), body) {
		t.Fatal("non-reproducible distribution")
	}
	image := a.Bytes()
	verify := func(raw []byte) error { return VerifySetupFile(ctx, bytes.NewReader(raw), int64(len(raw)), key) }
	if err := verify(image); err != nil {
		t.Fatal("valid image", err)
	}
	if VerifySetupFile(ctx, bytes.NewReader(image), int64(len(image)), make([]byte, 32)) == nil || VerifySetupFile(ctx, bytes.NewReader(image), int64(len(image)), key[2:]) == nil {
		t.Fatal("wrong signing identity")
	}
	m, n, err := readSetupMetadata(ctx, image[len(body):])
	if err != nil || n != len(image)-len(body) {
		t.Fatal("metadata framing", err)
	}
	for _, part := range setupEntries {
		b, err := os.ReadFile(filepath.Join(dir, part.name))
		if err != nil || !bytes.Equal(b, m[part.name]) {
			t.Fatal("member", part.name, err)
		}
		m[part.name][0] ^= 1
		changed, err := m.encode()
		if err != nil || verify(append(bytes.Clone(body), changed...)) == nil {
			t.Fatal("altered member accepted", part.name)
		}
		m[part.name][0] ^= 1
	}
	for _, i := range []int{0, len(body) / 2, len(body) - 1, len(body), len(body) + 8, len(image) - 8, len(image) - 1} {
		raw := bytes.Clone(image)
		raw[i] ^= 1
		if verify(raw) == nil {
			t.Fatal("unbound byte", i)
		}
	}
	for i, other := range [][]byte{nil, body, image[:len(image)-1], image[len(body):], image[1:], append(bytes.Clone(image), 0), append(bytes.Clone(body), image...)} {
		if verify(other) == nil {
			t.Fatal("bad length", i)
		}
	}
	for _, size := range []int64{-1, 0, setupLimit + trailerLimit + 1, int64(len(image) + 1)} {
		if VerifySetupFile(ctx, bytes.NewReader(image), size, key) == nil {
			t.Fatal("invalid declared size")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(VerifySetupFile(cancelled, bytes.NewReader(image), int64(len(image)), key), context.Canceled) || !errors.Is(PackSetup(cancelled, dir, key, io.Discard), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

type brokenSetupRead struct {
	r      io.ReaderAt
	failAt int64
}

func (f brokenSetupRead) ReadAt(p []byte, off int64) (int, error) {
	if off == f.failAt {
		return 0, errors.New("private read failure")
	}
	return f.r.ReadAt(p, off)
}

func TestSetupFailureCategories(t *testing.T) {
	dir, key, body := setupFixture(t, Target{WindowsSetup, "amd64"}, SingleSetupRecord)
	var out bytes.Buffer
	if err := PackSetup(t.Context(), dir, key, &out); err != nil {
		t.Fatal(err)
	}
	image := out.Bytes()
	size := int64(len(image))
	changed := bytes.Clone(image)
	changed[0] ^= 1
	for _, tc := range []struct {
		name string
		src  io.ReaderAt
		size int64
		want error
	}{
		{"signing input", bytes.NewReader(body), int64(len(body)), ErrSetupMetadata},
		{"truncated", bytes.NewReader(image), size - 1, ErrSetupMetadata},
		{"trailer unreadable", brokenSetupRead{bytes.NewReader(image), size - trailerLimit}, size, ErrSetupRead},
		{"image unreadable", brokenSetupRead{bytes.NewReader(image), 0}, size, ErrSetupRead},
		{"digest mismatch", bytes.NewReader(changed), size, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := VerifySetupFile(t.Context(), tc.src, tc.size, key)
			if !errors.Is(err, ErrInvalid) || err != tc.want {
				t.Fatalf("wrong failure classification: %v", err)
			}
		})
	}
}

func TestSingleSetupRejectsOtherRolesAndLegacy(t *testing.T) {
	for _, tc := range []struct {
		target Target
		record string
	}{
		{Target{WindowsSetup, "amd64"}, "legacy installer"},
		{Target{WindowsSetup, "amd64"}, SingleSetupRecord + "\n" + SingleSetupRecord},
		{Target{WindowsSetup, "amd64"}, SingleSetupRecord + "\nDistribution: older format"},
		{Target{WindowsRecovery, "amd64"}, SingleSetupRecord},
		{Target{WindowsSetup, "arm64"}, SingleSetupRecord},
	} {
		dir, key, _ := setupFixture(t, tc.target, tc.record)
		var out bytes.Buffer
		if PackSetup(t.Context(), dir, key, &out) == nil || out.Len() != 0 {
			t.Fatal("accepted wrong payload", tc.target)
		}
	}
}

func TestSetupMetadataRejectsUnexpectedEncodings(t *testing.T) {
	for _, mode := range []string{"compressed", "duplicate", "extra", "empty", "oversize", "path", "comment", "alien metadata"} {
		t.Run(mode, func(t *testing.T) {
			var b bytes.Buffer
			z := zip.NewWriter(&b)
			for i, part := range setupEntries {
				header := zip.FileHeader{Name: part.name, Method: zip.Store}
				data := []byte("fixture")
				if i == 1 {
					switch mode {
					case "compressed":
						header.Method = zip.Deflate
					case "duplicate":
						header.Name = setupEntries[0].name
					case "empty":
						data = nil
					case "oversize":
						data = make([]byte, part.limit+1)
					case "path":
						header.Name = "../" + part.name
					case "alien metadata":
						header.Comment = "unbound"
					}
				}
				w, err := z.CreateHeader(&header)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write(data); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "extra" {
				if _, err := z.Create("extra"); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "comment" {
				if err := z.SetComment("extra"); err != nil {
					t.Fatal(err)
				}
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if _, _, err := readSetupMetadata(t.Context(), b.Bytes()); err == nil {
				t.Fatal("accepted unexpected metadata")
			}
		})
	}
}
