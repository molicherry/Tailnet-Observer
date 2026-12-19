package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/winmsi"
)

type brokenOutput struct{}

func (brokenOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCheckWindowsPayloadCLI(t *testing.T) {
	const fake = "fixture-location-never-print"
	key := strings.Repeat("ab", ed25519.PublicKeySize)
	args := []string{"-public-key", key, "-version", "v0.0.0-dev", fake, fake + "-tree"}
	for _, tc := range []struct {
		name    string
		verdict error
		code    int
		hint    string
	}{
		{"match", nil, 0, "All 15"},
		{"reference", errors.Join(winmsi.ErrRelease, errors.New(fake)), 1, "signed x64 MSI release"},
		{"tree", errors.New(fake), 1, "supplied directory"},
		{"write", nil, 1, "cannot write"},
		{"interrupted", nil, 1, "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			check := func(c context.Context, release, tree, version string, pub ed25519.PublicKey) error {
				calls++
				deadline, ok := c.Deadline()
				if !ok || time.Until(deadline) > 3*time.Minute || release != fake || tree != fake+"-tree" ||
					version != "v0.0.0-dev" || !bytes.Equal(pub, bytes.Repeat([]byte{0xab}, ed25519.PublicKeySize)) {
					t.Fatal("wrong verification scope")
				}
				if tc.name == "interrupted" {
					cancel()
				}
				return tc.verdict
			}
			var out, diag bytes.Buffer
			var w io.Writer = &out
			if tc.name == "write" {
				w = brokenOutput{}
			}
			code := run(ctx, args, w, &diag, check)
			msg := out.String() + diag.String()
			if code != tc.code || calls != 1 || !strings.Contains(msg, tc.hint) || strings.Contains(msg, fake) ||
				strings.Contains(msg, key) || (out.Len() > 0) != (code == 0) || (diag.Len() > 0) != (code != 0) {
				t.Fatal("unexpected result or sensitive output")
			}
		})
	}
}

func TestCheckWindowsPayloadRejectArguments(t *testing.T) {
	key := strings.Repeat("ef", ed25519.PublicKeySize)
	for _, args := range [][]string{
		nil, {"-unrecognized", "test-only"}, {"-public-key", key, "dist", "tree"},
		{"-public-key", "test-only", "-version", "v1", "dist", "tree"},
		{"-public-key", strings.Repeat("x", 64), "-version", "v1", "dist", "tree"},
		{"-public-key", key, "-version", "v1", "dist"},
		{"-public-key", key, "-version", "v1", "", "tree"},
		{"-public-key", key, "-version", "v1", "dist", "tree", "test-only"},
	} {
		var out, diag bytes.Buffer
		if code := run(t.Context(), args, &out, &diag, nil); code != 2 || out.Len() != 0 ||
			diag.Len() == 0 || strings.Contains(diag.String(), key) || strings.Contains(diag.String(), "test-only") {
			t.Fatal("argument handling")
		}
	}
}
