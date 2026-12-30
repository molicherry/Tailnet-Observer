// Command prepare-linux-update emits an unsigned approval for an exact kit
// pair. Review and sign the output offline. No private keys are accepted.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

func main() {
	from := flag.String("from", "", "prior verified kit SHA256SUMS")
	to := flag.String("to", "", "new verified kit SHA256SUMS")
	core := flag.String("from-core", "", "prior Linux Full core")
	serial := flag.Uint64("sequence", 0, "increasing approval number")
	issue := flag.Int64("issued", 0, "UTC Unix seconds")
	expiry := flag.Int64("expires", 0, "UTC Unix seconds")
	out := flag.String("out", "", "new unsigned approval file")
	flag.Parse()
	if flag.NArg() != 0 || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := prepare(ctx, *from, *to, *core, *serial, time.Unix(*issue, 0), time.Unix(*expiry, 0), *out); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot prepare authorization. Check the selected manifests, source core, time, sequence and output.")
		os.Exit(1)
	}
	fmt.Println("Unsigned update request only. Independently verify both published kits and sign the exact record before use.")
}

func read(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil || filepath.Base(path) != up.Manifest || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 8192 {
		return nil, up.ErrKit
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, e1 := f.Stat()
	data, e2 := io.ReadAll(io.LimitReader(f, 8193))
	if errors.Join(e1, e2, f.Close()) != nil || !os.SameFile(st, info) || int64(len(data)) != st.Size() {
		return nil, up.ErrKit
	}
	return data, nil
}

func prepare(ctx context.Context, prev, next, core string, serial uint64, issued, expires time.Time, out string) error {
	old, e1 := read(prev)
	fresh, e2 := read(next)
	if e1 != nil || e2 != nil {
		return up.ErrKit
	}
	a := up.Approval{Format: up.Format, FromCore: core, ToCore: up.Current, Version: buildversion.Current, From: up.SHA(old), To: up.SHA(fresh), Sequence: serial, Issued: issued.Unix(), Expires: expires.Unix()}
	raw, err := a.Canonical()
	if err != nil || a.Matches(old, fresh) != nil || ctx.Err() != nil {
		return up.ErrAuthorization
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	n, err := f.Write(raw)
	if n != len(raw) {
		err = errors.Join(err, io.ErrShortWrite)
	}
	return errors.Join(err, f.Sync(), f.Close())
}
