package pinned

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"os"
)

// ReadReleasePublicKey accepts only Ed25519 PKIX public PEM. A private seed can look exactly
// like a public key. The linker receives only a parsed SPKI public key.
func ReadReleasePublicKey(path string) (string, error) {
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
