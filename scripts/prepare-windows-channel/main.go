// Command prepare-windows-channel produces unsigned channel metadata for a
// reviewed, independently signed full installer. It never accepts secrets.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func main() {
	exe := flag.String("setup", "", "signed single-file installer")
	public := flag.String("setup-pub", "", "Ed25519 setup signing public PEM")
	channel := flag.String("channel", "", "preview, beta or stable")
	version := flag.String("version", "", "exact Observer version in the setup build record")
	seq := flag.Uint64("sequence", 0, "increasing publication sequence in this channel")
	issued := flag.Int64("issued", 0, "UTC publication time in Unix seconds")
	expires := flag.Int64("expires", 0, "UTC expiration time in Unix seconds")
	out := flag.String("out", "", "new metadata file")
	flag.Parse()
	if flag.NArg() != 0 || *out == "" || *issued <= 0 || *expires <= *issued {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := prepare(ctx, *exe, *public, *channel, *version, *seq, *issued, *expires, *out)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Channel metadata not prepared. Check the signed package, version, dates, sequence and new output path.")
		os.Exit(1)
	}
	fmt.Println("Unsigned channel record prepared. Verify the publication policy and sign independently before promotion.")
}

func prepare(ctx context.Context, exe, public, channel, version string, seq uint64, issued, expires int64, out string) (err error) {
	key, e := pinned.ReadReleasePublicKey(public)
	if e != nil || key == "" || filepath.Base(exe) != release.SetupName {
		return clientupdate.ErrPolicy
	}
	pub, e := hex.DecodeString(key)
	if e != nil {
		return clientupdate.ErrPolicy
	}
	st, e := os.Lstat(exe)
	if e != nil || !st.Mode().IsRegular() {
		return clientupdate.ErrLocal
	}
	f, e := os.Open(exe)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	current, e := f.Stat()
	if e != nil || !os.SameFile(st, current) {
		return clientupdate.ErrLocal
	}
	data, e := clientupdate.Prepare(ctx, f, st.Size(), pub, channel, version, seq, time.Unix(issued, 0), time.Unix(expires, 0))
	if e != nil || ctx.Err() != nil {
		return errors.Join(e, ctx.Err())
	}
	after, e := f.Stat()
	if e != nil || st.Size() != after.Size() || !after.ModTime().Equal(st.ModTime()) {
		return clientupdate.ErrLocal
	}
	dest, e := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	n, e := dest.Write(data)
	if n != len(data) {
		e = errors.Join(e, clientupdate.ErrLocal)
	}
	return errors.Join(e, dest.Sync(), dest.Close())
}
