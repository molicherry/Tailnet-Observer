package derpipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Each component has its own private volume. A directory containing keys
// or a transaction must never be writable by the other components.
func directory(path string) error {
	f, err := os.Lstat(filepath.Dir(path))
	if err != nil || !f.IsDir() || f.Mode().Perm()&0077 != 0 {
		return ErrDenied
	}
	return nil
}

func Load(path string, v any) error {
	if err := directory(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return ErrDenied
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, d.MaxWire+1))
	defer clear(b)
	if err != nil {
		return err
	}
	return Decode(b, v)
}

func Save(ctx context.Context, path string, v any) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = directory(path); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	defer clear(b)
	if err != nil || len(b) > d.MaxWire {
		return ErrDenied
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".replace-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if e := os.Remove(f.Name()); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
	}()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}
