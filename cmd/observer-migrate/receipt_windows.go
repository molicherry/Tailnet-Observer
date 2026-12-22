package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// The only mutable bytes in a handoff are the two raw SHA-256 slots.
// The recovery side creates and retires the file. Only the verified core
// advances a slot, before replacing the store. See ADR-0048 and patch 0004.
const (
	receiptHead = 5 + 32 + 64 + 64 + 64
	receiptSize = receiptHead + 2*sha256.Size
)

func receiptHeader(t transaction, kind string) []byte {
	if !t.preserves() || !t.valid() || t.Stopped == "" || kind != "file" && kind != "tpm" {
		return nil
	}
	return []byte("TOH1" + kind[:1] + t.ID + t.Stopped + t.Original.Daemon + t.Original.Identity.Node)
}

func (v winVault) onlyHandoff(expected string) error {
	entries, err := os.ReadDir(v.dir)
	if err != nil {
		return errStore
	}
	found := ""
	for _, e := range entries {
		if !strings.EqualFold(filepath.Ext(e.Name()), ".handoff") {
			continue
		}
		if found != "" || e.Name() != expected || !e.Type().IsRegular() {
			return errStore
		}
		found = e.Name()
	}
	if found != expected {
		return errStore
	}
	return nil
}

func (v winVault) armHandoff(t transaction, kind string) error {
	header := receiptHeader(t, kind)
	stopped, err := hex.DecodeString(t.Stopped)
	if len(header) != receiptHead || t.Phase != switching || t.Invocation != "" || err != nil || v.onlyHandoff("") != nil {
		return errStore
	}
	if _, e := v.read(t.ID+".closed", receiptSize); !errors.Is(e, os.ErrNotExist) {
		return errStore
	}
	data := append(append(header, stopped...), stopped...)
	return v.write(t.ID+".handoff", data, false)
}

func (v winVault) verifiedWrite(t transaction, kind string, data []byte, check originalStoreCheck) error {
	header := receiptHeader(t, kind)
	if len(header) != receiptHead || windowsEnvelope(data, true) != kind {
		return errStore
	}
	name := t.ID + ".handoff"
	// The writer may be updating the other slot. The matching one remains
	// intact until the atomic replacement has finished.
	f, err := v.open(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_EXISTING)
	if errors.Is(err, os.ErrNotExist) && check == restoreStopped && v.onlyHandoff("") == nil {
		f, err = v.open(t.ID+".closed", windows.GENERIC_READ, windows.FILE_SHARE_READ, windows.OPEN_EXISTING)
		if errors.Is(err, os.ErrNotExist) && t.Invocation == "" && hash(data) == t.Stopped {
			// The service never started and the initial arm may not have run.
			return nil
		}
	} else if err == nil && v.onlyHandoff(name) != nil {
		return errors.Join(errStore, f.Close())
	}
	if err != nil {
		return errStore
	}
	b, err := readWinBounded(f, receiptSize)
	sum := sha256.Sum256(data)
	if err != nil || len(b) != receiptSize || !bytes.Equal(header, b[:receiptHead]) ||
		!bytes.Equal(b[receiptHead:receiptHead+sha256.Size], sum[:]) && !bytes.Equal(b[receiptHead+sha256.Size:], sum[:]) {
		return errStore
	}
	return nil
}

func (m *winMachine) currentWrite(ctx context.Context, t transaction) error {
	// A reader which spans two complete replacements may see an older
	// snapshot. Read the current file once more without locking the writer.
	for range 2 {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := m.state(ctx)
		if err == nil {
			err = m.vault.verifiedWrite(t, windowsFormat(data), data, requireFrozen)
		}
		clear(data)
		if err == nil {
			return ctx.Err()
		}
	}
	return errStore
}

// Only after a final stopped-state check. A crash between the rename and
// starting the original is replayable using the sealed journal and .closed.
func (v winVault) closeHandoff(t transaction) error {
	if !t.preserves() || !t.valid() || t.Phase != recovering {
		return errStore
	}
	if v.onlyHandoff("") == nil {
		return nil
	}
	name := t.ID + ".handoff"
	if v.onlyHandoff(name) != nil {
		return errStore
	}
	src, e1 := windows.UTF16PtrFromString(filepath.Join(v.dir, name))
	dst, e2 := windows.UTF16PtrFromString(filepath.Join(v.dir, t.ID+".closed"))
	if e1 != nil || e2 != nil || windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH) != nil {
		return errStore
	}
	return v.onlyHandoff("")
}
