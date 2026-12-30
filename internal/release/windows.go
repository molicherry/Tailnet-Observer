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

	// One measured Tailscale Inc. amd64 service image from the stock MSI.
	// Keep the complete runtime string. A PE version or a numeric revision
	// on its own cannot identify an approved service.
	WindowsStock1066Stamp   = "1.106.6-1-t30c547a20-g232ccd588"
	WindowsStock1066Service = "f3fd064ea705f36b073a54dee231f1ac16f265e3b01baaa9552bc17dc75f1bc5"
	WindowsRevisionRecord   = "Stock x64 revision: 1.106.6 " + WindowsStock1066Stamp + " sha256 " + WindowsStock1066Service + "."
)

// These are manifest hashes, not account- or machine-specific data. A
// side-by-side recovery generation may reuse only a complete, independently
// signed release, never individual files from the two preceding releases.
const (
	previousFull          = "00d53891f53e7d427930b254be56ea5e253557cd36705555f337feed30159d05"
	previousRecovery      = "a1a7bc0654e0ff21bda72f2b9c1e1bab010f246daac4eb5124f20953daea4ea0"
	stableFull            = "0316265622e711d66643f1373b1f4bd1da76b69c8f2a6ff77ee330c78c1e9742"
	stableRecovery        = "7ad562a9ef0bf0ca25b82aba3e135e373d4fbae43ef76b23cff8bbb2be6df2a6"
	WindowsPreparedRecord = "Prepared x64 manifest pairs: " + previousFull + "/" + previousRecovery + "," + stableFull + "/" + stableRecovery + "."
)

// These three source inventories precede passive quality. The recovery
// inventory for a staged v2 update is verified separately from its base.
const (
	RevisionFullManifest     = "9f2f95d0f07867cc29df4d99e91f943c594bbade14e065199e4c0a1a6765ed1e"
	RevisionRecoveryManifest = "77ab13cdc1c176f2f7d69f3e9b418b40538a9c092cb705a671c4c8747c4a78c6"
	ManagedQualityFull       = "912d3c2004eda3da1ae00efda5bc817887d3f403d832c6aef8dd17e2d379b701"
	ManagedPathFull          = "dee56fdcc167998e701aad59122f1726d8003b8a3bbfefba5feb31fe67196a62"
	ManagedPathRecovery      = "1108024144e2cd1e56f9d418f7a9300542fe621a5e84ce5ed3f244058338b626"
	Managed25dFull           = "348dc9fc3af476ded5ad11b9ab72328cd76eedaa4dc32901c9d4fb5cc41d90c3"
	Managed25dRecovery       = "75516a7caa466f3592510b53514986b7c28a49c3732cfa4bcf0fec4245d43193"
	Managed25eRecovery       = "4d54decee1a7370827cf6e370b8cb37b91e13fa1eafe9d252f5a8a1e0737fb2d"
	Managed25gRecovery       = "d0878609521332e27edf7e0f192d5ee5d7253b72fb544cd214d8967f851b6a4d"
	MaintenanceMark          = "Managed Full update v1."
)

// Only signed operators distributed with this exact core may occupy
// its former v5 slot. A v2 update was only available after 25d.
func Recovery25d(id string) bool {
	return id == Managed25dRecovery || Updated25d(id)
}

func Updated25d(id string) bool {
	return id == Managed25eRecovery || id == Managed25gRecovery
}

func RefreshSource(full string) bool {
	return full == Managed25dFull || Pre25dSource(full)
}

func Pre25dSource(full string) bool {
	return full == ManagedPathFull || PrePathSource(full)
}

func PrePathSource(full string) bool {
	return full == ManagedQualityFull || PreQualitySource(full)
}

// EarlierFull restricts a historical transition to its original source set.
// Adding a newer source must not make an older record valid in reverse.
func EarlierFull(source, target string) bool {
	switch target {
	case ManagedQualityFull:
		return PreQualitySource(source)
	case ManagedPathFull:
		return PrePathSource(source)
	case Managed25dFull:
		return Pre25dSource(source)
	}
	return false
}

func PreQualitySource(full string) bool {
	return full == previousFull || full == stableFull || full == RevisionFullManifest
}

func ApprovedWindowsPair(full, recovery string) bool {
	return full == previousFull && recovery == previousRecovery ||
		full == stableFull && recovery == stableRecovery
}

// WindowsRevisionMatch is only for a pinned, authenticated stock image
// and a response from its verified Windows LocalAPI server. It does not
// change the portable parser or allow an arbitrary suffix on a release.
func WindowsRevisionMatch(file, digest, runtime string) bool {
	return file == "1.106.6" && CanPreserveWindows(file) &&
		digest == WindowsStock1066Service && runtime == WindowsStock1066Stamp
}

// PreviousWindowsOriginal is the fixed compatibility set of the previous
// recovery operator. Reopening a prepared kit never upgrades that operator.
func PreviousWindowsOriginal(version string) bool {
	switch version {
	case "1.104.7", "1.106.4", "1.106.6":
		return true
	}
	return false
}

// WindowsOriginals returns a fresh copy of the precise stable-version list.
// Each entry needs both the stock and the patched store round trip. Never
// infer compatibility from an adjacent release or an open version range.
func WindowsOriginals() []string {
	return []string{
		"1.104.0", "1.104.1", "1.104.2", "1.104.4", "1.104.5", "1.104.6", "1.104.7",
		"1.106.0", "1.106.1", "1.106.2", "1.106.3", "1.106.4", "1.106.5", "1.106.6",
	}
}

func CanPreserveWindows(version string) bool {
	for _, allowed := range WindowsOriginals() {
		if version == allowed {
			return true
		}
	}
	return false
}

// WindowsOriginalRecord binds the set to the independently signed recovery
// program. A newer launcher cannot extend the coverage of an old operator.
func WindowsOriginalRecord() string {
	return "Same-device originals: " + strings.Join(WindowsOriginals(), ",") + "."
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

// WindowsGo and the ordered patch list change together. The original
// upstream installer has its own independent provenance check.
const (
	WindowsGo       = "go1.27.5"
	WindowsLegacyGo = "go1.27.4"
)

// Signed development targets from previous baselines share a version label.
func CurrentWindowsBuild(record []byte, version string) bool {
	return WindowsBuildToolchain(record, version) != ""
}

// WindowsBuildToolchain binds a verified build record to the exact compiler
// expected in the daemon. An incomplete or mixed generation returns "".
func WindowsBuildToolchain(record []byte, version string) string {
	if version != WindowsPreserve && version != WindowsMigration && version != WindowsDevelopment || len(record) > 4<<20 {
		return ""
	}
	// Don't match isolated strings elsewhere in the Go build information.
	header, _, ok := bytes.Cut(record, []byte("\n\n"))
	if !ok || len(header) > 4096 {
		return ""
	}
	lines := strings.Split(string(header), "\n")
	patches := []string{"0001-magicsock-observer-hooks.patch", "0002-linux-full-localapi.patch", "0003-windows-isolated-migration.patch"}
	if version == WindowsPreserve {
		patches = append(patches, "0004-windows-preserve-identity.patch")
	}
	patches = append(patches, "0005-windows-full-revision.patch")
	// Recognize only complete ordered generations, including the
	// previously signed generations needed for upgrades and rollback.
	toolchain := WindowsLegacyGo
	extra := len(lines) - 7 - len(patches)
	switch extra {
	case 0:
	case 2:
		patches = append(patches, "0006-passive-quality.patch", "wireguard-go/0001-passive-receive.patch")
	case 3, 4, 5, 6, 8, 9:
		// The new compiler, dependency fixes and consecutive-rule
		// failback ship as one generation. There was no 7-patch release.
		ordered := []string{
			"0006-passive-quality.patch", "0007-observed-relays.patch", "wireguard-go/0001-passive-receive.patch",
			"0013-full-private-path.patch", "0014-cached-network.patch", "0015-path-progress.patch",
			"0016-security-deps.patch", "0017-path-failback.patch", "0019-windows-background-feed.patch",
		}
		patches = append(patches, ordered[:extra]...)
		if extra == 8 || extra == len(ordered) {
			toolchain = WindowsGo
		}
	default:
		return ""
	}
	if len(lines) != 7+len(patches) || lines[0] != "Tailnet Observer Windows Full amd64 "+version ||
		!strings.HasPrefix(lines[1], "Private development build. Unsigned. ") ||
		lines[2] != "Toolchain "+toolchain || lines[3] != "Upstream tailscale.com@v"+WindowsCoreBase ||
		lines[4] != "Revision "+WindowsRevision || lines[5] != "Module "+WindowsModuleSum ||
		lines[6] != "Core and CLI "+WindowsCoreLong+" ("+WindowsCoreShort+")" {
		return ""
	}
	for index, name := range patches {
		digest, tail, ok := strings.Cut(strings.TrimPrefix(lines[index+7], "Patch "), "  ")
		if !ok || !strings.HasPrefix(lines[index+7], "Patch ") || tail != name || !patchDigest.MatchString(digest) {
			return ""
		}
	}
	for _, prefix := range []string{"Toolchain ", "Upstream ", "Revision ", "Module ", "Core and CLI "} {
		if bytes.Count(record, []byte("\n"+prefix)) != 1 {
			return ""
		}
	}
	if bytes.Count(record, []byte("\nPatch ")) != len(patches) {
		return ""
	}
	return toolchain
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
