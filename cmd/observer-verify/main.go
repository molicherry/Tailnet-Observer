// Command observer-verify checks a release directory or a single x64 setup
// image. Obtain both the verifier and the public key independently.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	result := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(result)
}

func run(parent context.Context, args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("observer-verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	public := fs.String("public-key", "", "trusted public key from a separate channel")
	version := fs.String("version", "", "exact expected version including the v prefix")
	arch := fs.String("arch", "amd64", "Windows architecture")
	single := fs.Bool("setup-file", false, "verify a self-contained x64 setup file without executing it")
	if fs.Parse(args) != nil || fs.NArg() != 1 || len(*public) != 64 || *version == "" {
		fmt.Fprintln(diag, "usage: observer-verify -public-key HEX -version VERSION [-arch amd64|arm64] [-setup-file] PATH")
		return 2
	}
	key, err := hex.DecodeString(*public)
	if err != nil || len(key) != ed25519.PublicKeySize {
		fmt.Fprintln(diag, "invalid public key")
		return 2
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if *single {
		if *version != release.WindowsSetup || *arch != "amd64" {
			fmt.Fprintln(diag, "expected a Windows setup target for amd64")
			return 2
		}
		err = verifyInstaller(ctx, fs.Arg(0), key)
	} else {
		err = release.Verify(ctx, fs.Arg(0), release.Target{Version: *version, Arch: *arch}, key)
	}
	if err != nil {
		fmt.Fprintln(diag, "Windows manifest and payload verification failed")
		return 1
	}
	if _, err := fmt.Fprintln(out, "Windows manifest signature, target and all payload digests verified. Driver and installation checks are separate."); err != nil {
		return 1
	}
	return 0
}

func verifyInstaller(ctx context.Context, path string, key ed25519.PublicKey) (err error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || ctx.Err() != nil {
		return release.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || actual.Size() != st.Size() {
		return release.ErrInvalid
	}
	if err := release.VerifySetupFile(ctx, f, st.Size(), key); err != nil {
		return err
	}
	after, err := os.Lstat(path)
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(st, after) || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return release.ErrInvalid
	}
	return ctx.Err()
}
