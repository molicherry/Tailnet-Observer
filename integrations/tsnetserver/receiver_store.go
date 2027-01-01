//go:build linux || windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	receiverDir  = "receiver-bindings"
	receiverFile = "selection"
	originalSlot = "original"
)

// Public commands always take the original directory. Entering an internal
// slot directly would bypass the selected profile and the outer writer lock.
func publicClientRoot(root string) bool {
	if !localRoot(root) || filepath.Clean(root) != root {
		return false
	}
	for p := root; p != filepath.Dir(p); p = filepath.Dir(p) {
		if strings.EqualFold(filepath.Base(p), receiverDir) {
			return false
		}
	}
	return true
}

// The original directory is never renamed. Every new grant has a separate
// private directory, including its token, pending data and probe state.
type receiverProfile struct {
	writer liteCredential
	reader liteCredential // only a paired Windows profile has a reader
}

func (p receiverProfile) paired() bool { return p.reader.Role == "reader" }

func (p receiverProfile) fingerprint() string {
	c := p.writer
	id := sha256.Sum256([]byte(fmt.Sprintf("observer-receiver-v1/%s/%s/%s/%s/%t",
		c.Namespace.Key(), c.AgentID, c.LocalIP, c.ServerIP, p.paired())))
	return hex.EncodeToString(id[:])
}

func loadReceiver(ctx context.Context, dir string) (receiverProfile, error) {
	if err := checkLiteDir(dir, false); err != nil {
		return receiverProfile{}, err
	}
	if _, err := os.Lstat(filepath.Join(dir, writerFile)); errors.Is(err, os.ErrNotExist) {
		return loadPairedReceiver(ctx, dir)
	}
	ok, err := writerDirectory(dir)
	if err != nil || !ok {
		return receiverProfile{}, errProfile
	}
	c, err := loadWriter(ctx, dir)
	if err != nil {
		return receiverProfile{}, err
	}
	return receiverProfile{writer: c}, nil
}

// This is a change of receiver for the same collector, never an account
// transfer, capability change or implicit downgrade to scheme A.
func (p receiverProfile) canMoveTo(q receiverProfile) bool {
	a, b := p.writer, q.writer
	return p.paired() == q.paired() && a.Token != b.Token && (!p.paired() || p.reader.Token != q.reader.Token &&
		p.reader.Token != b.Token && a.Token != q.reader.Token) &&
		a.Namespace.LocalNodeID == b.Namespace.LocalNodeID && a.Namespace.TailnetID == b.Namespace.TailnetID &&
		ingest.FullCollector(a.AgentID) == ingest.FullCollector(b.AgentID) &&
		(a.Namespace.Channel != protocol.TransportModeSchemeCPublicDomainHTTPS || b.Namespace.Channel == a.Namespace.Channel) &&
		(a.Namespace.ServerNodeID != b.Namespace.ServerNodeID || a.ServerIP != b.ServerIP || a.Namespace.ServerURL != b.Namespace.ServerURL) &&
		a.Namespace.Key() != b.Namespace.Key()
}

type receiverRef struct {
	Slot string `json:"slot"`
	ID   string `json:"id"`
}

func (r receiverRef) valid() bool {
	return (r.Slot == originalSlot || fieldHostSHA.MatchString(r.Slot)) && fieldHostSHA.MatchString(r.ID)
}

func (r receiverRef) path(root string) string {
	if r.Slot == originalSlot {
		return root
	}
	return filepath.Join(root, receiverDir, r.Slot)
}

func (r receiverRef) load(ctx context.Context, root string) (receiverProfile, error) {
	if !r.valid() {
		return receiverProfile{}, errProfile
	}
	p, err := loadReceiver(ctx, r.path(root))
	if err != nil || p.fingerprint() != r.ID {
		return receiverProfile{}, errProfile
	}
	return p, nil
}

type receiverSelection struct {
	Active   receiverRef `json:"active"`
	Pending  receiverRef `json:"pending"`
	Previous receiverRef `json:"previous"`
}

func (s receiverSelection) valid() bool {
	if !s.Active.valid() || s.Pending.Slot == originalSlot {
		return false
	}
	seen := map[string]bool{}
	for _, r := range []receiverRef{s.Active, s.Pending, s.Previous} {
		if r == (receiverRef{}) {
			continue
		}
		if !r.valid() || seen["slot/"+r.Slot] || seen["id/"+r.ID] {
			return false
		}
		seen["slot/"+r.Slot], seen["id/"+r.ID] = true, true
	}
	return true
}

func (s receiverSelection) next(rollback bool) (receiverSelection, error) {
	if !s.valid() || rollback && s.Pending != (receiverRef{}) {
		return s, errProfile
	}
	dst := s.Pending
	if rollback {
		dst = s.Previous
	}
	if !dst.valid() {
		return s, errors.New("no matching receiver to select")
	}
	return receiverSelection{Active: dst, Previous: s.Active}, nil
}

func receiverState(ctx context.Context, root string) (receiverSelection, error) {
	var s receiverSelection
	dir := filepath.Join(root, receiverDir)
	if err := ctx.Err(); err != nil {
		return s, err
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if checkLiteDir(dir, false) != nil {
		return s, errProfile
	}
	path := filepath.Join(dir, receiverFile)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		// A lost selection after staging cannot silently restart the old
		// destination. Only an empty, newly initialized store is unbound.
		entries, err := os.ReadDir(dir)
		if err == nil && (len(entries) == 0 || len(entries) == 1 && entries[0].Name() == "lite.lock" && entries[0].Type().IsRegular()) {
			return s, nil
		}
		return s, errProfile
	}
	if checkWriterFile(path) != nil {
		return s, errProfile
	}
	data, err := readPrivate(ctx, path)
	if err != nil {
		return s, err
	}
	defer clear(data)
	plain, err := protectReceiver(data, dir, false)
	if err != nil {
		return s, errProfile
	}
	defer clear(plain)
	if json.Unmarshal(plain, &s) != nil || !s.valid() {
		return receiverSelection{}, errProfile
	}
	canonical, err := json.Marshal(s)
	if err != nil || !bytes.Equal(plain, canonical) {
		return receiverSelection{}, errProfile
	}
	return s, nil
}

// Caller holds the selection lock. Prepare, sync and replace one opaque
// selector in the same private directory, never a credential or queue.
func saveReceiverState(ctx context.Context, root string, s receiverSelection) (err error) {
	dir := filepath.Join(root, receiverDir)
	if !s.valid() || checkLiteDir(dir, false) != nil {
		return errProfile
	}
	data, err := json.Marshal(s)
	if err != nil {
		return errProfile
	}
	sealed, err := protectReceiver(data, dir, true)
	if err != nil {
		return errProfile
	}
	defer clear(sealed)
	dst := filepath.Join(dir, receiverFile)
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		if err := publishPrivate(ctx, dst, sealed); err != nil {
			return err
		}
		return syncReceiverDir(dir)
	}
	if checkWriterFile(dst) != nil {
		return errProfile
	}
	tmp, err := os.CreateTemp(dir, ".selection-")
	if err != nil {
		return errWriteProfile
	}
	moved := false
	defer func() {
		if !moved && os.Remove(tmp.Name()) != nil {
			err = errors.Join(err, errWriteProfile)
		}
	}()
	n, writeErr := tmp.Write(sealed)
	syncErr := tmp.Sync()
	if tmp.Close() != nil || writeErr != nil || n != len(sealed) || syncErr != nil {
		return errWriteProfile
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if checkWriterFile(dst) != nil || replaceReceiver(tmp.Name(), dst) != nil {
		return errWriteProfile
	}
	moved = true
	return syncReceiverDir(dir)
}

// Only the original profile path is a public entry point. If the selection
// changed between resolution and the original writer's lock, fail closed.
func originalReceiver(ctx context.Context, root string) error {
	s, err := receiverState(ctx, root)
	if err != nil {
		return err
	}
	if s == (receiverSelection{}) {
		return nil
	}
	if s.Active.Slot != originalSlot {
		return errTargetChanged
	}
	_, err = s.Active.load(ctx, root)
	return err
}

// Writers running in a separate slot keep the original lock as well, so
// an apply or rollback cannot race a running collector. Read-only commands
// resolve once and continue to use that one private profile.
func clientRoot(ctx context.Context, root string, running bool) (string, func() error, error) {
	noop := func() error { return nil }
	if !publicClientRoot(root) || checkLiteDir(root, false) != nil {
		return "", noop, errProfile
	}
	s, err := receiverState(ctx, root)
	if err != nil {
		return "", noop, err
	}
	if s == (receiverSelection{}) {
		return root, noop, nil
	}
	if _, err := s.Active.load(ctx, root); err != nil {
		return "", noop, err
	}
	if !running || s.Active.Slot == originalSlot {
		return s.Active.path(root), noop, nil
	}
	lock, err := lockLite(root)
	if err != nil {
		return "", noop, err
	}
	current, err := receiverState(ctx, root)
	if err != nil || current.Active != s.Active {
		return "", noop, errors.Join(errProfile, lock.Close())
	}
	return s.Active.path(root), lock.Close, nil
}
