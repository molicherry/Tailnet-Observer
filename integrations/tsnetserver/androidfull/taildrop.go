package androidfull

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/tailscale/apitype"
	_ "tailscale.com/feature/taildrop"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

type filesAPI interface {
	FileTargets(context.Context) ([]apitype.FileTarget, error)
	WaitingFiles(context.Context) ([]apitype.WaitingFile, error)
	PushFile(context.Context, tailcfg.StableNodeID, int64, string, io.Reader) error
	GetWaitingFile(context.Context, string) (io.ReadCloser, int64, error)
	DeleteWaitingFile(context.Context, string) error
}
type filesSource interface{ files() filesAPI }

func (c *core) files() filesAPI { return c.client }

type Waiting struct {
	Key, Name string
	Size      int64
}

func safeName(name string) bool {
	return name != "" && len(name) <= 240 && utf8.ValidString(name) && strings.TrimSpace(name) == name &&
		!strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".") && !strings.ContainsAny(name, "/\\:*?\"<>|") &&
		!strings.HasSuffix(strings.ToLower(name), ".partial") && !strings.HasSuffix(strings.ToLower(name), ".deleted") &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

func (c *Client) dropView(ctx context.Context, s status, v *Tools) {
	fs, ok := c.engine.(filesSource)
	if !ok {
		return
	}
	api := fs.files()
	if targets, err := api.FileTargets(ctx); err == nil {
		v.DropAvailable = true
		for _, t := range c.fileTargets(s, targets) {
			v.Targets = append(v.Targets, t.choice)
		}
	}
	if items, err := api.WaitingFiles(ctx); err == nil {
		v.InboxAvailable = true
		v.Waiting = c.waiting(items)
	}
}

type dropTarget struct {
	id     tailcfg.StableNodeID
	choice Choice
}

func (c *Client) fileTargets(s status, all []apitype.FileTarget) []dropTarget {
	if s.Owner == 0 {
		return nil
	}
	approved := map[string]bool{}
	for _, item := range all {
		n := item.Node
		if n == nil || n.Expired || n.Sharer != 0 || n.IsJailed || n.IsWireGuardOnly || len(n.Tags) != 0 || uint64(n.User) != s.Owner || item.PeerAPIURL == "" ||
			(!n.KeyExpiry.IsZero() && !time.Now().Before(n.KeyExpiry)) || (n.StableTailnetID != "" && string(n.StableTailnetID) != s.Network) {
			continue
		}
		approved[string(n.StableID)] = true
	}
	var out []dropTarget
	s.each(func(p protocol.PeerLinkSample, o peerOptions) {
		if approved[o.ID] && o.UserID == s.Owner && eligible(p) && o.TaildropTarget == ipnstate.TaildropTargetAvailable {
			out = append(out, dropTarget{tailcfg.StableNodeID(o.ID), Choice{c.ref("drop", o.ID), label(p)}})
		}
	})
	return out
}
func (c *Client) waiting(all []apitype.WaitingFile) []Waiting {
	var out []Waiting
	for _, v := range all {
		if !safeName(v.Name) || v.Size < 0 {
			continue
		}
		key := c.ref("inbox", v.Name+"\x00"+strconv.FormatInt(v.Size, 10))
		out = append(out, Waiting{key, v.Name, v.Size})
		if len(out) == 128 {
			break
		}
	}
	return out
}

// The worker owns transfer pointers. The only values written by the file
// goroutine are the byte count and the sanitized terminal state.
type transfer struct {
	cancel context.CancelFunc
	done   chan struct{}
	size   int64
	bytes  atomic.Int64
	state  atomic.Pointer[string]
}
type TransferView struct {
	State       string
	Bytes, Size int64
}

func (t *transfer) view() TransferView {
	state := t.state.Load()
	if state == nil {
		return TransferView{}
	}
	return TransferView{*state, t.bytes.Load(), t.size}
}
func (t *transfer) busy() bool {
	if t.done == nil {
		return false
	}
	select {
	case <-t.done:
		return false
	default:
		return true
	}
}
func (t *transfer) stop() {
	if t.cancel != nil {
		t.cancel()
		<-t.done
	}
	t.state.Store(nil)
	t.cancel = nil
	t.done = nil
}
func (c *Client) stopPersonal() {
	c.device.shares.stop()
	c.transfer.stop()
}

type measuredReader struct {
	rd    io.Reader
	ctx   context.Context
	count *atomic.Int64
}

func (r measuredReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	n, err := r.rd.Read(p)
	r.count.Add(int64(n))
	return n, err
}

type job struct {
	source source
	origin identity
	fs     filesAPI
	peer   tailcfg.StableNodeID
	name   string
	size   int64
}

func (j job) matches(ctx context.Context) bool {
	s, err := j.source.status(ctx)
	return err == nil && s.state == "ready" && s.identity == j.origin && ctx.Err() == nil
}
func (j job) send(ctx context.Context, f *os.File, count *atomic.Int64) error {
	if !j.matches(ctx) {
		return errUnavailable
	}
	input := measuredReader{io.LimitReader(f, j.size), ctx, count}
	if j.fs.PushFile(ctx, j.peer, j.size, j.name, input) != nil || count.Load() != j.size || !j.matches(ctx) {
		return errUnavailable
	}
	return nil
}
func (j job) save(ctx context.Context, f *os.File, count *atomic.Int64) error {
	if !j.matches(ctx) {
		return errUnavailable
	}
	r, n, err := j.fs.GetWaitingFile(ctx, j.name)
	if err != nil || r == nil {
		return errUnavailable
	}
	if n != j.size {
		return errors.Join(errUnavailable, r.Close())
	}
	total, err := io.CopyN(f, measuredReader{r, ctx, count}, j.size)
	if closeErr := r.Close(); err != nil || closeErr != nil || total != j.size || ctx.Err() != nil || f.Sync() != nil {
		return errUnavailable
	}
	return nil
}
func (t *transfer) run(ctx context.Context, j job, f *os.File) {
	defer close(t.done)
	defer t.cancel()
	stop := context.AfterFunc(ctx, func() {
		if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.state.Store(textState("failed"))
		}
	})
	var err error
	result := "sent"
	if j.peer != "" {
		err = j.send(ctx, f, &t.bytes)
	} else {
		result = "saved"
		err = j.save(ctx, f, &t.bytes)
	}
	stop()
	if closeErr := f.Close(); err != nil || closeErr != nil || ctx.Err() != nil {
		result = "failed"
		if ctx.Err() != nil {
			result = "canceled"
		}
	} else if j.peer == "" {
		// Never remove the original until the destination is flushed and
		// closed and the same origin is still current.
		if !j.matches(ctx) || j.fs.DeleteWaitingFile(ctx, j.name) != nil {
			result = "savedPending"
		}
	}
	t.state.Store(&result)
}
func textState(state string) *string { return &state }

// Transfer consumes one descriptor obtained by a foreground document picker.
// It never accepts a filesystem path, URL, socket, pipe or unverified handle.
func (c *Client) Transfer(raw string, f *os.File) (err error) {
	if f == nil {
		return errUnavailable
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.Close())
		}
	}()
	fs, ok := c.engine.(filesSource)
	if !ok || c.transfer.busy() || c.attached == 0 || c.attached != c.plan.ID {
		return errUnavailable
	}
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Second)
	defer cancel()
	a, s, err := c.validateAction(ctx, raw)
	if err != nil {
		return err
	}
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() < 0 {
		return errUnavailable
	}
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil || pos != 0 {
		return errUnavailable
	}
	j := job{source: c.engine, origin: s.identity, fs: fs.files()}
	switch a.Kind {
	case "send":
		if !safeName(a.Name) {
			return errUnavailable
		}
		list, err := j.fs.FileTargets(ctx)
		if err != nil {
			return errUnavailable
		}
		for _, item := range c.fileTargets(s, list) {
			if item.choice.Key == a.Key {
				j.peer = item.id
			}
		}
		if j.peer == "" {
			return errUnavailable
		}
		j.size, j.name = stat.Size(), a.Name
	case "save":
		if stat.Size() != 0 {
			return errUnavailable
		}
		list, err := j.fs.WaitingFiles(ctx)
		if err != nil {
			return errUnavailable
		}
		for _, item := range c.waiting(list) {
			if item.Key == a.Key && item.Name == a.Name {
				j.size, j.name = item.Size, item.Name
			}
		}
		if j.name == "" {
			return errUnavailable
		}
	default:
		return errUnavailable
	}
	c.transfer.stop()
	work, stop := context.WithTimeout(c.ctx, 30*time.Minute)
	t := &c.transfer
	t.cancel, t.done, t.size = stop, make(chan struct{}), j.size
	t.bytes.Store(0)
	t.state.Store(textState(a.Kind))
	go t.run(work, j, f)
	return nil
}
