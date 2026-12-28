package windowsfull

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

// OwnershipFiles is the complete inventory of the already signed, verified
// Full directory. A desktop update lives in a different directory.
func OwnershipFiles() []string {
	return append(append([]string{}, trialPayload...), release.Manifest, release.Signature, release.Sums)
}

// PinCommittedBackups locks only immutable artifacts of a confirmed trial.
// Do not unseal backups. The core's live receipt, the heartbeat and the state
// file must remain writable by their original owners throughout conversion.
func (l *TrialLock) PinCommittedBackups(ctx context.Context, p TrialPaths, admin *windows.SID, id string) error {
	if l == nil || !ownershipID(id) || !TrialDirectory(ctx, admin, p.Private, false) {
		return errTrial
	}
	initial := len(l.files)
	files := []string{"trial.record", id + "-before.bin", id + "-stopped.bin"}
	if l.pin(ctx, p.Private, files) != nil {
		return errTrial
	}
	for i, f := range l.files[initial+1:] {
		sizeLimit := int64(MaxTrialState + 16384)
		if i == 0 {
			sizeLimit = 8192 + 16384
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > sizeLimit ||
			!TrialHandle(admin, windows.Handle(f.Fd()), false, false) {
			return errTrial
		}
	}
	return ctx.Err()
}

func ownershipID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

// PinRestoredBackups also freezes the retired receipt. The signed migration
// operator (not setup) authenticates its contents and both sealed backups.
func (l *TrialLock) PinRestoredBackups(ctx context.Context, p TrialPaths, admin *windows.SID, id string) error {
	if l.PinCommittedBackups(ctx, p, admin, id) != nil || l.pin(ctx, p.Private, []string{id + ".closed"}) != nil {
		return errTrial
	}
	f := l.files[len(l.files)-1]
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != ownerRecord ||
		!TrialHandle(admin, windows.Handle(f.Fd()), false, false) {
		return errTrial
	}
	return ctx.Err()
}

// RestoredInventory limits a guard handover to the single closed transaction
// covered by ADR-0117. Never infer permission from a count of backup files.
func RestoredInventory(ctx context.Context, dir, id string) (ok bool) {
	if !ownershipID(id) || ctx.Err() != nil {
		return false
	}
	want := map[string]bool{
		"trial.record": true, "writer.lock": true, "wizard.lock": true, "recovery.pulse": true,
		id + "-before.bin": true, id + "-stopped.bin": true, id + ".closed": true,
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer func() {
		if f.Close() != nil {
			ok = false
		}
	}()
	names, err := f.ReadDir(len(want) + 1)
	if err != nil || len(names) != len(want) {
		return false
	}
	for _, entry := range names {
		if !entry.Type().IsRegular() || !want[entry.Name()] {
			return false
		}
		delete(want, entry.Name())
	}
	return ctx.Err() == nil && len(want) == 0
}

// The shared receipt layout is defined by ADR-0048 and Tailscale patch
// 0004. Its two slots allow the running daemon to replace the identity store
// without waiting for this check. Only compare the exact current bytes.
const (
	ownerHeader = 5 + 32 + 3*sha256.Size*2
	ownerRecord = ownerHeader + 2*sha256.Size
)

func matchesLiveHandoff(receipt []byte, kind, id, image, node string, data []byte) bool {
	if !ownershipID(id) || node == "" || len(data) == 0 || len(receipt) != ownerRecord ||
		(kind != "file" && kind != "tpm") || len(image) != 2*sha256.Size ||
		string(receipt[:5]) != "TOH1"+kind[:1] || string(receipt[5:37]) != id ||
		len(bytes.Trim(receipt[5:ownerHeader], "0123456789abcdef")) != 0 ||
		string(receipt[101:165]) != image {
		return false
	}
	identity := sha256.Sum256([]byte(node))
	if string(receipt[165:ownerHeader]) != hex.EncodeToString(identity[:]) {
		return false
	}
	sum := sha256.Sum256(data)
	return bytes.Equal(receipt[ownerHeader:ownerHeader+sha256.Size], sum[:]) ||
		bytes.Equal(receipt[ownerHeader+sha256.Size:], sum[:])
}

// CheckLiveHandoff checks the same ID, image, node and store as the running
// service without transferring a state file, profile or digest to the UI.
func (p TrialPaths) CheckLiveHandoff(ctx context.Context, admin *windows.SID, id, image, node string) error {
	if ctx.Err() != nil || !ownershipID(id) || !TrialDirectory(ctx, admin, p.Private, false) {
		return errTrial
	}
	path := filepath.Join(p.Private, id+".handoff")
	if TrialLocation(ctx, path, false) != "present" || TrialLocation(ctx, filepath.Join(p.Private, id+".closed"), false) != "missing" {
		return errTrial
	}
	// A reader spanning two atomic replacements may see an older snapshot.
	for range 2 {
		data, err := p.ReadPreservedState(ctx, admin)
		if err != nil {
			clear(data)
			return errTrial
		}
		ok, err := matchReceiptFile(ctx, admin, path, id, image, node, data)
		clear(data)
		if err != nil {
			return errTrial
		}
		if ok {
			return ctx.Err()
		}
	}
	return errTrial
}

func matchReceiptFile(ctx context.Context, admin *windows.SID, path, id, image, node string, data []byte) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	f, err := openStateHandle(path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return false, errTrial
	}
	return compareReceipt(f, admin, id, image, node, data)
}

func compareReceipt(f *os.File, admin *windows.SID, id, image, node string, data []byte) (ok bool, err error) {
	defer func() { err = errors.Join(err, f.Close()) }()
	if !TrialHandle(admin, windows.Handle(f.Fd()), false, false) {
		return false, errTrial
	}
	var b [ownerRecord + 1]byte
	defer clear(b[:])
	if n, e := f.ReadAt(b[:], 0); n != ownerRecord || !errors.Is(e, io.EOF) {
		return false, errTrial
	}
	return matchesLiveHandoff(b[:ownerRecord], StateEnvelope(data, true), id, image, node, data), nil
}
