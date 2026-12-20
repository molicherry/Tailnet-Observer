package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

// Never accept raw bytes here. A 32-byte private seed can look exactly
// like a public key. The linker receives only a parsed SPKI public key.
func readReleasePublicKey(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	fail := errors.New("expected one Ed25519 PUBLIC KEY PEM file")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 4096 {
		return "", fail
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fail
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	defer clear(raw)
	if f.Close() != nil || err != nil || len(raw) > 4096 || !bytes.HasPrefix(raw, []byte("-----BEGIN PUBLIC KEY-----")) || bytes.Count(raw, []byte("-----BEGIN ")) != 1 {
		return "", fail
	}
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PUBLIC KEY" || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		return "", fail
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	key, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok || len(key) != ed25519.PublicKeySize || bytes.Equal(key, make([]byte, ed25519.PublicKeySize)) {
		return "", fail
	}
	return hex.EncodeToString(key), nil
}

func buildRecovery(ctx context.Context, root, key string, env []string) error {
	dir := filepath.Join(root, "Recovery")
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	recovery := component{"observer-migrate.exe", ".", "./cmd/observer-migrate", "ts_omit_logtail,observer_migration", "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate"}
	exe := filepath.Join(dir, recovery.file)
	ld := linkerFlags(recovery)
	status := "No trust anchor. Live migration disabled."
	if key != "" {
		ld += " -X main.trialPublicKey=" + key
		status = "Requires independent release verification and explicit local approval."
	}
	if err := pinned.Run(ctx, ".", env, nil, os.Stdout, "go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-tags="+recovery.tags, "-ldflags="+ld, "-o", exe, recovery.pkg); err != nil {
		return err
	}
	if err := checkImage(exe, "amd64", recovery); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil {
		return err
	}
	meta := fmt.Sprintf("Tailnet Observer Windows Recovery %s\nPrivate development build. Unsigned. %s\nWindows migration journal versions 1,2.\n%s\n", release.WindowsRecovery, status, info)
	if err := os.WriteFile(filepath.Join(dir, "BUILD.txt"), []byte(meta), 0644); err != nil {
		return err
	}
	for dest, mod := range map[string]string{"Go-LICENSE.txt": "", "WinIO-LICENSE.txt": "github.com/tailscale/go-winio", "Sys-LICENSE.txt": "golang.org/x/sys"} {
		source := runtime.GOROOT()
		if mod != "" {
			var b bytes.Buffer
			if err := pinned.Run(ctx, ".", nil, nil, &b, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", mod); err != nil {
				return err
			}
			source = strings.TrimSpace(b.String())
		}
		if !filepath.IsAbs(source) {
			return errors.New("missing license source")
		}
		raw, err := os.ReadFile(filepath.Join(source, "LICENSE"))
		if err != nil || len(raw) == 0 {
			return errors.New("missing recovery notice")
		}
		if err := os.WriteFile(filepath.Join(dir, dest), raw, 0644); err != nil {
			return err
		}
	}
	return release.Prepare(ctx, dir, release.Target{Version: release.WindowsRecovery, Arch: "amd64"})
}
