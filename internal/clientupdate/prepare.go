package clientupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// Prepare verifies a signed offline setup and produces the exact bytes for
// the independent channel signer. This code never signs or publishes a file.
func Prepare(ctx context.Context, src io.ReaderAt, size int64, setup ed25519.PublicKey, channel, version string, sequence uint64, issued, expires time.Time) ([]byte, error) {
	if src == nil || size <= 0 || size > MaxSize || sequence == 0 {
		return nil, ErrPolicy
	}
	if _, ok := buildversion.Parts(channel, version); !ok {
		return nil, ErrPolicy
	}
	if err := release.VerifySetupVersion(ctx, src, size, setup, version); err != nil {
		return nil, ErrSignature
	}
	sum, err := digest(ctx, src, size)
	if err != nil {
		return nil, err
	}
	return Canonical(Record{Format: Format, Platform: Platform, Channel: channel, Version: version, Sequence: sequence, Issued: issued.Unix(), Expires: expires.Unix(), Size: size, SHA256: sum})
}

func digest(ctx context.Context, src io.ReaderAt, size int64) (string, error) {
	h := sha256.New()
	buf := make([]byte, 64<<10)
	rd := io.NewSectionReader(src, 0, size)
	for size > 0 {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, e := io.ReadFull(rd, buf[:min(int64(len(buf)), size)])
		if e != nil || n <= 0 {
			return "", ErrLocal
		}
		if _, err := h.Write(buf[:n]); err != nil {
			return "", ErrLocal
		}
		size -= int64(n)
	}
	return hex.EncodeToString(h.Sum(nil)), ctx.Err()
}
