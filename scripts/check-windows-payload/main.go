// Command check-windows-payload compares a static Windows Full x64 payload
// with its signed MSI release. Run this trusted tool outside both directories.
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

	"github.com/molicherry/Tailnet-Observer/scripts/internal/winmsi"
)

const usage = "usage: check-windows-payload -public-key HEX -version VERSION RELEASE_DIRECTORY PAYLOAD_DIRECTORY"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, winmsi.VerifyPayload)
	cancel()
	os.Exit(code)
}

type verifier func(context.Context, string, string, string, ed25519.PublicKey) error

func run(ctx context.Context, args []string, out, diag io.Writer, verify verifier) int {
	fs := flag.NewFlagSet("check-windows-payload", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	public := fs.String("public-key", "", "trusted public key from an independent source")
	version := fs.String("version", "", "exact expected version")
	if fs.Parse(args) != nil || fs.NArg() != 2 || fs.Arg(0) == "" || fs.Arg(1) == "" ||
		*version == "" || len(*public) != 2*ed25519.PublicKeySize {
		fmt.Fprintln(diag, usage)
		return 2
	}
	key, err := hex.DecodeString(*public)
	if err != nil {
		fmt.Fprintln(diag, "invalid public key")
		return 2
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	err = verify(check, fs.Arg(0), fs.Arg(1), *version, key)
	switch {
	case check.Err() != nil:
		fmt.Fprintln(diag, "Windows file check was interrupted")
	case errors.Is(err, winmsi.ErrRelease):
		fmt.Fprintln(diag, "cannot verify the signed x64 MSI release, version and file inventory")
	case err != nil:
		fmt.Fprintln(diag, "cannot match the supplied directory to the signed installer files")
	default:
		if _, err := fmt.Fprintln(out, "All 15 Windows x64 files match the signed MSI inventory and build record. Service, driver loading and VPN remain untested."); err == nil {
			return 0
		}
		fmt.Fprintln(diag, "cannot write check result")
	}
	return 1
}
