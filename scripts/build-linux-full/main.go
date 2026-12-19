// Command build-linux-full replays the pinned Tailscale patch chain in a
// disposable tree. It neither installs services nor touches a running daemon.
package main

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	integration = "integrations/tsnetserver"
	upstream    = "tailscale.com@v1.106.4"
	revision    = "495fc46e0376ace00c2c941cafd9d43a7be01e73"
	moduleSum   = "h1:ovVFRX+0ftg1mEtfiA6ZO+M3U5UGbQmZE7M9mgA4L7M="
	toolchain   = "go1.27.4"
)

var patches = []string{"0001-magicsock-observer-hooks.patch", "0002-linux-full-localapi.patch"}

func main() {
	race := flag.Bool("race", false, "also run the two patched packages' Observer tests under the native race detector")
	transfer := flag.String("transfer-dir", "", "stage the kit and 2 MiB transport volumes in a new named directory under build")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := build(ctx, *race, *transfer)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build Linux Full:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dir string, env []string, stdin io.Reader, output io.Writer, program string, args ...string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	cmd.Stderr, cmd.Stdout, cmd.Stdin = os.Stderr, output, stdin
	cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOEXPERIMENT=")
	cmd.Env = append(cmd.Env, env...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s in %s: %w", program, dir, err)
	}
	return nil
}

func stage(ctx context.Context, dest string) error {
	var meta struct{ Path, Version, Sum, Zip string }
	var output bytes.Buffer
	if err := run(ctx, integration, nil, nil, &output, "go", "mod", "download", "-json", upstream); err != nil {
		return err
	}
	if err := json.Unmarshal(output.Bytes(), &meta); err != nil {
		return err
	}
	if meta.Path+"@"+meta.Version != upstream || meta.Sum != moduleSum || !filepath.IsAbs(meta.Zip) {
		return errors.New("unexpected module identity")
	}
	return extract(ctx, meta.Zip, dest, moduleSum)
}

// Recompute Go's h1 hash over the actual uncompressed file names and
// bytes. A cached .ziphash sidecar alone does not verify a local archive.
func extract(ctx context.Context, archive, dest, want string) (err error) {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, z.Close()) }()
	slices.SortFunc(z.File, func(a, b *zip.File) int { return cmp.Compare(a.Name, b.Name) })
	h := sha256.New()
	remaining := uint64(256 << 20)
	for _, file := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, ok := strings.CutPrefix(file.Name, upstream+"/")
		if !ok || !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\r\n") ||
			!file.Mode().IsRegular() || file.UncompressedSize64 > remaining {
			return errors.New("unexpected module archive entry")
		}
		remaining -= file.UncompressedSize64
		path := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			return errors.Join(err, src.Close())
		}
		hash := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(src, int64(file.UncompressedSize64)+1))
		if err := errors.Join(copyErr, out.Close(), src.Close()); err != nil {
			return err
		}
		if uint64(n) != file.UncompressedSize64 {
			return errors.New("module entry length mismatch")
		}
		fmt.Fprintf(h, "%x  %s\n", hash.Sum(nil), file.Name)
	}
	if "h1:"+base64.StdEncoding.EncodeToString(h.Sum(nil)) != want {
		return errors.New("Tailscale module checksum mismatch")
	}
	return nil
}

func patch(ctx context.Context, src string) error {
	for _, name := range patches {
		data, err := os.ReadFile(filepath.Join("upstream", "tailscale", name))
		if err != nil {
			return err
		}
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		args := []string{"-c", "core.autocrlf=false", "apply", "--whitespace=error-all", "--directory=" + filepath.ToSlash(src)}
		for _, extra := range [][]string{{"--check"}, nil} {
			if err := run(ctx, ".", nil, bytes.NewReader(data), os.Stdout, "git", append(args, extra...)...); err != nil {
				return fmt.Errorf("apply %s: %w", name, err)
			}
		}
	}
	var files bytes.Buffer
	if err := run(ctx, src, nil, nil, &files, "gofmt", "-l", "wgengine/magicsock/derp.go", "wgengine/magicsock/endpoint.go",
		"wgengine/magicsock/magicsock.go", "wgengine/magicsock/observer.go", "wgengine/magicsock/observer_test.go",
		"wgengine/magicsock/observer_journal.go", "wgengine/magicsock/observer_journal_test.go", "ipn/localapi/observer_full.go", "ipn/localapi/observer_full_test.go"); err != nil {
		return err
	}
	if files.Len() != 0 {
		return fmt.Errorf("unformatted patched files: %s", files.String())
	}
	return nil
}

func build(parent context.Context, race bool, transfer string) (err error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Minute)
	defer cancel()
	if runtime.Version() != toolchain {
		return fmt.Errorf("use %s for the pinned upstream", toolchain)
	}
	if err := os.Mkdir("build", 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat("build")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("expected a local build directory")
	}
	output := filepath.Join("build", kitName)
	if transfer != "" {
		output, err = transferTarget("build", transfer)
		if err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp("build", "full-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	src := filepath.Join(work, "core")
	fmt.Println("Verifying", upstream, "and applying", len(patches), "patches")
	if err := stage(ctx, src); err != nil {
		return err
	}
	if err := patch(ctx, src); err != nil {
		return err
	}
	args := []string{"test", "-mod=readonly", "-count=1", "-tags=ts_omit_logtail,observer_full", "-run", "^TestObserver"}
	env := []string{"CGO_ENABLED=0"}
	if race {
		args = append(args, "-race")
		env = []string{"CGO_ENABLED=1"}
	}
	if err := run(ctx, src, env, nil, os.Stdout, "go", append(args, "./wgengine/magicsock", "./ipn/localapi")...); err != nil {
		return err
	}
	linux := []string{"GOOS=linux", "GOARCH=amd64", "GOAMD64=v1", "CGO_ENABLED=0"}
	bin, err := filepath.Abs(filepath.Join(work, "bin"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(bin, 0755); err != nil {
		return err
	}
	for _, b := range []struct{ name, dir, pkg, tags string }{
		{"tailscaled", src, "./cmd/tailscaled", "ts_omit_logtail,observer_full"},
		{"tailscale", src, "./cmd/tailscale", "ts_omit_logtail"},
		{"observer-agent-full", integration, ".", "ts_omit_logtail"},
		{"observer-migrate", ".", "./cmd/observer-migrate", "ts_omit_logtail"},
	} {
		ld := "-s -w"
		if b.dir == src {
			ld += " -X tailscale.com/version.shortStamp=1.106.4 -X tailscale.com/version.longStamp=1.106.4-observer-full -X tailscale.com/version.gitCommitStamp=" + revision
		}
		fmt.Println("Building Linux amd64", b.name)
		if err := run(ctx, b.dir, linux, nil, os.Stdout, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags="+b.tags, "-ldflags="+ld, "-o", filepath.Join(bin, b.name), b.pkg); err != nil {
			return err
		}
	}
	return pack(ctx, work, src, bin, output, transfer != "")
}
