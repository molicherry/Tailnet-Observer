//go:build windows && amd64 && integration && observer_msi_refresh

package winsetup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

var (
	measurementA = flag.String("msi-trial-a", "", "absolute path to first local, unsigned MSI directory")
	measurementB = flag.String("msi-trial-b", "", "absolute path to second local, unsigned MSI directory")
)

// Measure a reproducible development candidate before requesting any
// production signature. Only disposable copies in t.TempDir are signed.
// readCleanCabinet uses read-only MSI database APIs; no install session.
func TestMeasureCleanCandidate(t *testing.T) {
	a, b := *measurementA, *measurementB
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		t.Fatal("two independent unsigned builds required")
	}
	first, e1 := os.Lstat(a)
	second, e2 := os.Lstat(b)
	if e1 != nil || e2 != nil || !first.IsDir() || !second.IsDir() || os.SameFile(first, second) {
		t.Fatal("invalid development directories")
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	type result struct {
		manifest, image, kit, daemon, code string
		msi, sbom, build                   [32]byte
	}
	read := func(src string) result {
		t.Helper()
		ctx, dir := t.Context(), t.TempDir()
		if err := CopyPart(ctx, os.DirFS(src), dir); err != nil {
			t.Fatal(err)
		}
		manifest, err := os.ReadFile(filepath.Join(dir, release.Manifest))
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(dir, release.Signature), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal("use unsigned development copies")
		}
		_, writeErr := f.Write(ed25519.Sign(key, manifest))
		if err := f.Close(); err != nil || writeErr != nil {
			t.Fatal("temporary signature")
		}
		var pins windowsfull.TrialLock
		defer func() {
			if e := pins.Close(); e != nil {
				t.Error(e)
			}
		}()
		if err := pins.VerifyInstaller(ctx, dir, pub); err != nil {
			t.Fatal(err)
		}
		image, err := extractClean(ctx, dir, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id, kit, daemon, err := windowsfull.CleanInventory(ctx, os.DirFS(image))
		m := windowsfull.ManifestDigest(ctx, dir)
		if err != nil || len(id) != 64 || len(kit) != 64 || len(daemon) != 64 || len(m) != 64 || windowsfull.CheckPackageDriver(ctx, image) != nil {
			t.Fatal("inventory, package or driver mismatch")
		}
		code, msi, sbom, build := compareWindowsPackage(t, dir)
		return result{m, id, kit, daemon, code, msi, sbom, build}
	}
	out := read(a)
	other := read(b)
	if out.manifest == other.manifest || out.code == other.code || out.image != other.image || out.kit != other.kit || out.daemon != other.daemon ||
		out.msi != other.msi || out.sbom != other.sbom || out.build != other.build {
		t.Fatal("two independent, unique packages with identical content required")
	}
	t.Logf("MSI %s inventory %s daemon %s", out.manifest, out.image, out.daemon)
	if out.manifest != targetMSI || out.image != windowsupdate.Clean || windowsfull.CleanSource(out.image) {
		t.Fatal("candidate is not the pinned, distinct maintenance target")
	}
}

// Compare only known output from the pinned 15-member build. This isn't a
// generic MSI reader. Fail on a changed storage layout. Each MSI has its own
// v4 package code, rounded local CAB times, CFB root write time and derived
// SBOM hashes. Authenticate raw bytes before comparing these in-memory copies.
func compareWindowsPackage(t *testing.T, dir string) (string, [32]byte, [32]byte, [32]byte) {
	t.Helper()
	read := func(name string) []byte {
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	msi := read(windowsfull.InstallerName)
	id := []byte(fmt.Sprintf("%x", sha256.Sum256(msi)))
	sbom := read("Observer-Setup-x64.cdx.json")
	if bytes.Count(sbom, id) != 3 {
		t.Fatal("SBOM digest references")
	}
	le := binary.LittleEndian
	const root = 8192
	const guid = 28244
	const cab = 61440
	if len(msi) < cab+512 || !bytes.Equal(msi[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) ||
		le.Uint16(msi[30:]) != 12 || le.Uint32(msi[48:]) != 1 ||
		string(msi[root:root+22]) != "R\x00o\x00o\x00t\x00 \x00E\x00n\x00t\x00r\x00y\x00\x00\x00" || msi[root+66] != 5 ||
		le.Uint32(msi[guid-8:]) != 30 || le.Uint32(msi[guid-4:]) != 39 || msi[guid+38] != 0 ||
		bytes.Index(msi, []byte("MSCF")) != cab || le.Uint32(msi[cab+16:]) != 44 || le.Uint16(msi[cab+28:]) != 15 {
		t.Fatal("unexpected CFB, summary or CAB layout")
	}
	code := string(msi[guid : guid+38])
	if !regexp.MustCompile("^[{][0-9A-F]{8}-[0-9A-F]{4}-4[0-9A-F]{3}-[89AB][0-9A-F]{3}-[0-9A-F]{12}[}]$").MatchString(code) ||
		bytes.Count(msi, []byte(code)) != 1 {
		t.Fatal("invalid package code")
	}
	stamp := le.Uint64(msi[root+108:])
	written := time.Unix(int64(stamp/10000000)-11644473600, 0)
	if written.Year() < 2026 || written.After(time.Now().Add(time.Minute)) {
		t.Fatal("invalid root timestamp")
	}
	clear(msi[guid+1 : guid+37])
	clear(msi[root+108 : root+116])
	for i := 0; i < 15; i++ {
		start := cab + 44 + 21*i
		member := msi[start : start+21]
		date, stamp := le.Uint16(member[10:]), le.Uint16(member[12:])
		if string(member[16:]) != fmt.Sprintf("F%03d\x00", i+1) || stamp>>11 > 23 || (stamp>>5)&63 > 59 || stamp&31 > 29 ||
			date&31 == 0 || date>>5&15 == 0 || date>>5&15 > 12 {
			t.Fatal("invalid cabinet member or timestamp")
		}
		clear(member[12:14])
	}
	return code, sha256.Sum256(msi), sha256.Sum256(bytes.ReplaceAll(sbom, id, []byte("[verified-msi]"))), sha256.Sum256(read("BUILD.txt"))
}
