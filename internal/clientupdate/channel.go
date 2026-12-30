// Package clientupdate verifies public channel records before offering an
// existing, signed Windows Full setup. Nothing in this package starts it.
package clientupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/release"
)

const (
	Format   = "tailnet-observer-channel-1"
	Platform = "windows-amd64"
	MaxSize  = 256<<20 + 64<<10
	Lifetime = 30 * 24 * time.Hour
)

var (
	ErrPolicy    = errors.New("no trusted upgrade channel")
	ErrSource    = errors.New("update source unavailable")
	ErrSignature = errors.New("update could not be verified")
	ErrStale     = errors.New("release is expired or superseded")
	ErrLocal     = errors.New("local update file unavailable")
)

type Trust struct{ Root, Channel, FeedKey, SetupKey string }
type Client struct {
	trust                Trust
	channelKey, setupKey ed25519.PublicKey
	transport            http.RoundTripper
	now                  func() time.Time
}

type Record struct {
	Format   string `json:"format"`
	Platform string `json:"platform"`
	Channel  string `json:"channel"`
	Version  string `json:"version"`
	Sequence uint64 `json:"sequence"`
	Issued   int64  `json:"issued"`
	Expires  int64  `json:"expires"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

// Candidate is an opaque capability. Callers cannot inject alternative URLs,
// arguments, digests or trusted signing identities between check and download.
type Candidate struct {
	record    Record
	signature []byte
}

func (c Candidate) Info() Record { return c.record }

type Floor struct {
	Sequence    uint64
	Version     string
	Fingerprint string
}

func (c Candidate) Floor() Floor {
	return Floor{c.record.Sequence, c.record.Version, fmt.Sprintf("%x", sha256.Sum256(c.signature))}
}

var sourceRoot = regexp.MustCompile(`^https://[a-z0-9.-]+(?:/[A-Za-z0-9_-]+)*/$`)

func compare(channel, a, b string) (int, bool) { return buildversion.Compare(channel, a, b) }

func validHex(s string) bool {
	if len(s) != 64 || strings.Trim(s, "0") == "" || strings.ToLower(s) != s {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}

func (t Trust) Valid(current string) bool {
	if _, ok := buildversion.Parts(t.Channel, current); !ok || !validHex(t.FeedKey) || !validHex(t.SetupKey) || t.FeedKey == t.SetupKey ||
		len(t.Root) > 256 || !sourceRoot.MatchString(t.Root) {
		return false
	}
	u, err := url.Parse(t.Root)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() != u.Host || len(u.Host) > 253 ||
		net.ParseIP(u.Host) != nil || !strings.Contains(u.Host, ".") || strings.HasSuffix(u.Host, ".local") || strings.HasSuffix(u.Host, ".localhost") {
		return false
	}
	for _, p := range strings.Split(u.Host, ".") {
		if len(p) == 0 || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' {
			return false
		}
	}
	tail := u.Host[strings.LastIndexByte(u.Host, '.')+1:]
	return len(tail) >= 2 && strings.Trim(tail, "0123456789") != ""
}

func New(t Trust, current string) (*Client, error) {
	if !t.Valid(current) {
		return nil, ErrPolicy
	}
	a, e1 := hex.DecodeString(t.FeedKey)
	b, e2 := hex.DecodeString(t.SetupKey)
	if e1 != nil || e2 != nil {
		return nil, ErrPolicy
	}
	tr := &http.Transport{Proxy: nil, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: (&net.Dialer{Timeout: 8 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second}
	return &Client{trust: t, channelKey: a, setupKey: b, transport: tr, now: time.Now}, nil
}

func (c *Client) Scope() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{Format, c.trust.Root, c.trust.Channel, c.trust.FeedKey, c.trust.SetupKey}, "\x00"))))
}

// Canonical returns the only signing input accepted by this client. This is
// also used by the offline publishing tool. No signing key is needed here.
func Canonical(r Record) ([]byte, error) {
	if _, ok := buildversion.Parts(r.Channel, r.Version); !ok || r.Platform != Platform || r.Format != Format || r.Size < 1 || r.Size > MaxSize || !validHex(r.SHA256) ||
		r.Sequence == 0 || r.Issued <= 0 || r.Expires <= r.Issued || r.Expires-r.Issued > int64(Lifetime/time.Second) {
		return nil, ErrSignature
	}
	p, err := json.Marshal(r)
	if err != nil {
		return nil, ErrSignature
	}
	return append(p, '\n'), nil
}

func (c *Client) validate(v Candidate, current string, old Floor) (bool, error) {
	r := v.record
	b, err := Canonical(r)
	if err != nil || r.Channel != c.trust.Channel || !ed25519.Verify(c.channelKey, b, v.signature) {
		return false, ErrSignature
	}
	now := c.now().Unix()
	if r.Issued > now || r.Expires <= now {
		return false, ErrStale
	}
	rel, ok := compare(r.Channel, r.Version, current)
	if !ok {
		return false, ErrPolicy
	}
	if old != (Floor{}) {
		prev, ok := compare(r.Channel, r.Version, old.Version)
		if !ok || old.Sequence == 0 || !validHex(old.Fingerprint) || r.Sequence < old.Sequence ||
			r.Sequence == old.Sequence && v.Floor() != old || prev < 0 {
			return false, ErrStale
		}
	}
	if rel < 0 {
		return false, ErrStale
	}
	return rel > 0, nil
}

// Fetch a fresh pair on each explicit or opted-in check. If the publisher
// replaces files between the two requests the verification naturally fails.
func (c *Client) Check(ctx context.Context, current string, old Floor) (Candidate, bool, error) {
	var empty Candidate
	if c == nil || !c.trust.Valid(current) {
		return empty, false, ErrPolicy
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	path := Platform + "/" + c.trust.Channel + ".json"
	var raw, sig bytes.Buffer
	if err := c.fetch(ctx, path, &raw, 2048, -1); err != nil {
		return empty, false, err
	}
	if err := c.fetch(ctx, path+".sig", &sig, ed25519.SignatureSize, ed25519.SignatureSize); err != nil {
		return empty, false, err
	}
	var r Record
	if !ed25519.Verify(c.channelKey, raw.Bytes(), sig.Bytes()) || json.Unmarshal(raw.Bytes(), &r) != nil {
		return empty, false, ErrSignature
	}
	doc, err := Canonical(r)
	if err != nil || !bytes.Equal(doc, raw.Bytes()) {
		return empty, false, ErrSignature
	}
	v := Candidate{r, sig.Bytes()}
	newer, err := c.validate(v, current, old)
	if err != nil {
		return empty, false, err
	}
	if ctx.Err() != nil {
		return empty, false, ctx.Err()
	}
	return v, newer, nil
}

type Image interface {
	io.Writer
	io.ReaderAt
	Sync() error
}

func (c *Client) Download(ctx context.Context, v Candidate, current string, old Floor, dst Image) error {
	if c == nil || dst == nil || old != v.Floor() {
		return ErrPolicy
	}
	if newer, err := c.validate(v, current, old); err != nil || !newer {
		return ErrStale
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	h := sha256.New()
	r := v.record
	if err := c.fetch(ctx, "sha256/"+r.SHA256+"/"+release.SetupName, io.MultiWriter(dst, h), r.Size, r.Size); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return ErrSignature
	}
	if dst.Sync() != nil {
		return ErrLocal
	}
	return c.Verify(ctx, v, current, old, dst, r.Size)
}

// Verify checks both signatures and the exact bytes at rest. The Windows
// launcher calls this again with the download and parent directory pinned.
func (c *Client) Verify(ctx context.Context, v Candidate, current string, old Floor, src io.ReaderAt, size int64) error {
	if c == nil || src == nil || old != v.Floor() {
		return ErrPolicy
	}
	newer, err := c.validate(v, current, old)
	if err != nil {
		return err
	}
	if !newer {
		return ErrStale
	}
	if size != v.record.Size {
		return ErrSignature
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if release.VerifySetupVersion(ctx, src, size, c.setupKey, v.record.Version) != nil {
		return ErrSignature
	}
	sum, e := digest(ctx, src, size)
	if e != nil {
		return e
	}
	if sum != v.record.SHA256 {
		return ErrSignature
	}
	_, err = c.validate(v, current, old)
	return err
}

func (c *Client) fetch(ctx context.Context, rel string, w io.Writer, limit, want int64) (err error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, c.trust.Root+rel, nil)
	if e != nil {
		return ErrPolicy
	}
	req.Header.Set("User-Agent", "Tailnet-Observer-Update")
	req.Header.Set("Cache-Control", "no-cache")
	client := http.Client{Transport: c.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrSource
	}
	defer func() {
		if res.Body.Close() != nil && err == nil {
			err = ErrSource
		}
	}()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "" || res.ContentLength > limit ||
		want >= 0 && res.ContentLength >= 0 && res.ContentLength != want {
		return ErrSource
	}
	n, e := io.Copy(w, io.LimitReader(res.Body, limit+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil || n == 0 || n > limit || want >= 0 && n != want {
		return ErrSource
	}
	return nil
}
