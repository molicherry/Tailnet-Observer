package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/authinput"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"golang.org/x/sys/unix"
)

func freshKeyTarget(root string) bool {
	for _, file := range []string{"tsnet", "enrolled-node", "config.json"} {
		if _, err := os.Lstat(filepath.Join(root, file)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// Caller holds the enrollment lock. A failed key cannot replace an
// existing identity or leave an unpaired, empty store at the final path.
func enrollWithKey(ctx context.Context, root string) (err error) {
	if !freshKeyTarget(root) {
		return errMode
	}
	input, e := authinput.Read(ctx)
	if e != nil {
		return e
	}
	defer clear(input)
	dir, e := os.MkdirTemp(root, ".new-server-")
	if e != nil {
		return errState
	}
	keep := false
	defer func() {
		if !keep && os.RemoveAll(dir) != nil {
			err = errors.Join(err, errState)
		}
	}()
	s, fresh, e := provisionNode(ctx, dir)
	if e != nil || !fresh {
		return errState
	}
	live, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var id string
	e = joinkey.Consume(input, func(key string) error {
		s.AuthKey = key
		st, start := s.Up(live)
		closed := s.Close()
		s.AuthKey = ""
		if start != nil || closed != nil || st == nil || st.Self == nil || st.BackendState != "Running" || !st.HaveNodeKey ||
			st.Self.Expired || !ingest.ValidID(string(st.Self.ID)) {
			return errState
		}
		id = string(st.Self.ID)
		_, e := enrolledHost(s.Store, id)
		return e
	})
	if e != nil {
		return e
	}
	keep = true // never discard verified state if publishing the receipt fails
	if ctx.Err() != nil || !freshKeyTarget(root) {
		return errState
	}
	if unix.Renameat2(unix.AT_FDCWD, filepath.Join(dir, "tsnet"), unix.AT_FDCWD, filepath.Join(root, "tsnet"), unix.RENAME_NOREPLACE) != nil {
		return errState
	}
	keep = false
	return publishPrivate(ctx, filepath.Join(root, "enrolled-node"), []byte(id))
}
