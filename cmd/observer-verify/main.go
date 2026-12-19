// Command observer-verify checks a directory using an independently trusted
// Ed25519 public key. Never use a verifier or trust root from that directory.
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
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
	if fs.Parse(args) != nil || fs.NArg() != 1 || len(*public) != 64 || *version == "" {
		fmt.Fprintln(diag, "usage: observer-verify -public-key HEX -version VERSION [-arch amd64|arm64] DIRECTORY")
		return 2
	}
	key, err := hex.DecodeString(*public)
	if err != nil || len(key) != ed25519.PublicKeySize {
		fmt.Fprintln(diag, "invalid public key")
		return 2
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	if release.Verify(ctx, fs.Arg(0), release.Target{Version: *version, Arch: *arch}, key) != nil {
		fmt.Fprintln(diag, "Windows manifest and payload verification failed")
		return 1
	}
	if _, err := fmt.Fprintln(out, "Windows manifest signature, target and all payload digests verified. Driver and installation checks are separate."); err != nil {
		return 1
	}
	return 0
}
