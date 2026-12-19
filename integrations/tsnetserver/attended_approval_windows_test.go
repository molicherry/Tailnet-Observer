//go:build windows && ts_omit_logtail

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

// Only attended tests opt in. Empty request files cannot supply a URL or
// approve a device. Files belong to the caller and are never overwritten.
var approvalRepeatDir = flag.String("approval-reopen-dir", "", "private, per-run directory for empty reopen requests")

type attendedPage struct {
	dir      string
	open     func(string) error
	out      io.Writer
	next     int
	original [sha256.Size]byte
}

func (p *attendedPage) marker(n int) string {
	return filepath.Join(p.dir, fmt.Sprintf("reopen-%d.signal", n))
}

const maxReopens = 3

// Check the coordinator's directory before waiting for login. The general
// sign-in loop deliberately hides errors from the browser callback.
func (p *attendedPage) checkReopenDir() error {
	if p.dir == "" {
		return nil
	}
	if checkLiteDir(p.dir, false) != nil {
		return errors.New("use a local directory with a protected ACL for the current user only (-approval-reopen-dir)")
	}
	for i := 1; i <= maxReopens; i++ {
		if _, err := os.Lstat(p.marker(i)); !errors.Is(err, os.ErrNotExist) {
			return errors.New("approval reopen marker already exists or cannot be checked")
		}
	}
	return nil
}

func (p *attendedPage) present(link string) error {
	if !approvalURL.MatchString(link) {
		return errors.New("unexpected approval destination")
	}
	// A marker or permission change during login invalidates the preflight.
	if err := p.checkReopenDir(); err != nil {
		return err
	}
	if err := p.open(link); err != nil {
		return errors.New("cannot open approval page")
	}
	p.original = sha256.Sum256([]byte(link))
	p.next = 1
	return nil
}

// Called only by the existing status poll. Use the latest LocalAPI value
// and never extend the deadline, retain the link or spawn a second login.
func (p *attendedPage) poll(ctx context.Context, st *ipnstate.Status) {
	if p.dir == "" || p.next == 0 || p.next > maxReopens || ctx.Err() != nil || st == nil {
		return
	}
	if st.BackendState != "NeedsLogin" || !approvalURL.MatchString(st.AuthURL) ||
		sha256.Sum256([]byte(st.AuthURL)) != p.original {
		p.next = 0
		return
	}
	if checkLiteDir(p.dir, false) != nil {
		p.next = 0
		return
	}
	info, err := os.Lstat(p.marker(p.next))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 || ctx.Err() != nil {
		p.next = 0
		return
	}
	n := p.next
	p.next++
	accepted := p.open(st.AuthURL) == nil
	if _, err := fmt.Fprintf(p.out, "APPROVAL REOPEN request=%d accepted=%t\n", n, accepted); err != nil {
		p.next = 0
	}
}

func awaitTestApproval(ctx context.Context, lc *local.Client, notice string) error {
	page := attendedPage{dir: *approvalRepeatDir, open: openApproval, out: os.Stdout}
	if err := page.checkReopenDir(); err != nil {
		return err
	}
	return waitForApproval(ctx, func(ctx context.Context) (*ipnstate.Status, error) {
		st, err := lc.StatusWithoutPeers(ctx)
		if err == nil {
			page.poll(ctx, st)
		}
		return st, err
	}, func(link string) error {
		if err := page.present(link); err != nil {
			return err
		}
		fmt.Println(notice)
		return nil
	}, os.Stdout)
}
