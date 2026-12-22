package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

var errPairIncomplete = errors.New("Windows profile saved but Linux setup is unconfirmed. Check both sides. Do not retry, delete or replace the profile")

func validLiteAuto(args []string) bool {
	if len(args) != 5 || !validTalusServer(args[2], args[3]) || strings.TrimSpace(args[3]) == "" ||
		strings.Contains(args[3], `"`) || strings.IndexFunc(args[3], unicode.IsControl) >= 0 || !fieldHostSHA.MatchString(args[4]) {
		return false
	}
	for _, dir := range args[:2] {
		if !localRoot(dir) || filepath.Clean(dir) != dir || strings.IndexFunc(dir, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

func autoLite(parent context.Context, args []string) error {
	if !validLiteAuto(args) {
		return errors.New("usage: lite-auto ABSOLUTE_DIR PLUGIN_DIR SERVER_ID NAME SHA256")
	}
	if err := checkEnvironment(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	return initLiteAuto(ctx, args[0], args[1], args[2:])
}

// ADR-0011. A successful exchange includes the local adapter exit. Once
// credentials have been published, any later failure requires reconciliation,
// even if the child delivered DONE before it failed.
func pairLiteAuto(ctx context.Context, src liveNode, approve func(string) error, save func(fieldPair) error,
	runAdapter func(func(fieldBridge) error) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	saved := false
	err := runAdapter(func(b fieldBridge) error {
		p, err := b.pairWith(servicePairing, src, "", func(link string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return approve(link)
		})
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := save(p); err != nil {
			return err
		}
		saved = true
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := b.send("TOP1OK." + serviceProof(p, "client")); err != nil {
			return err
		}
		last, err := b.next()
		if err != nil {
			return err
		}
		if last != "DONE" || b.events.Scan() || b.events.Err() != nil {
			return errors.New("missing or invalid Linux completion receipt")
		}
		return ctx.Err()
	})
	if saved && err != nil {
		return errors.Join(errPairIncomplete, err)
	}
	return err
}
