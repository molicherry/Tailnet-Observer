package linuxupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
)

const (
	Prepared   = "prepared"
	Ready      = "verified-backup"
	Stopped    = "stopped"
	Exchanging = "exchanging"
	Starting   = "starting"
	Waiting    = "awaiting-business-check"
	Confirming = "confirming"
	Committed  = "committed"
	Recovering = "recovering"
	Restored   = "restored"
	Console    = "console-required"
	Aborted    = "aborted"
	Window     = 15 * time.Minute
	Attempts   = 3
)

var (
	ErrState    = errors.New("upgrade stage cannot be confirmed")
	ErrTime     = errors.New("upgrade deadline or clock changed")
	ErrRecovery = errors.New("upgrade needs independent recovery")
	ErrTrial    = errors.New("upgrade trial failed, inspect its state")
	id          = regexp.MustCompile("^[0-9a-f]{32}$")
)

type Clock struct {
	Boot   string
	Uptime time.Duration
	UTC    int64
}

func (c Clock) valid() bool { return good(c.Boot) && c.UTC > 0 && c.Uptime > 0 }
func (c Clock) Live(now Clock) bool {
	return c.valid() && now.valid() && now.Boot == c.Boot && now.UTC >= c.UTC && now.UTC-c.UTC < int64(Window/time.Second) &&
		now.Uptime >= c.Uptime && now.Uptime-c.Uptime < Window
}

type Baseline struct {
	// Fingerprint includes the local identity, address set, account and policy.
	Fingerprint   string
	OldInvocation string
	Migration     string
	AutoCore      bool
	AutoAgent     bool
	LiveAgent     bool
}

type Record struct {
	Schema        int
	ID            string
	Approval      Approval
	Baseline      Baseline
	Stage         string
	Start         Clock
	Before        string
	Quiescent     string
	NewInvocation string
	Retries       int
}

func (r Record) Finished() bool {
	return r.Stage == Committed || r.Stage == Restored || r.Stage == Aborted
}
func (r Record) CanReplace(next Approval) bool {
	if !r.Valid() || !r.Finished() {
		return false
	}
	if _, err := next.Canonical(); err != nil {
		return false
	}
	a := r.Approval
	if r.Stage == Committed {
		return next.Sequence > a.Sequence && next.From == a.To && next.FromCore == a.ToCore && buildversion.Newer(next.Version, a.Version)
	}
	return next == a || next.Sequence > a.Sequence && next.From == a.From && next.FromCore == a.FromCore
}
func (r Record) Valid() bool {
	b := r.Baseline
	if r.Schema != 1 || !id.MatchString(r.ID) || !good(b.Fingerprint) || !id.MatchString(b.OldInvocation) ||
		b.Migration != "" && !good(b.Migration) || r.Retries < 0 || r.Retries > Attempts {
		return false
	}
	if _, err := r.Approval.Canonical(); err != nil {
		return false
	}
	if r.Stage == Prepared || r.Stage == Aborted {
		return r.Start == (Clock{}) && r.Before == "" && r.Quiescent == "" && r.NewInvocation == "" && r.Retries == 0
	}
	if !r.Start.valid() || !good(r.Before) || r.Quiescent != "" && !good(r.Quiescent) ||
		r.NewInvocation != "" && (!id.MatchString(r.NewInvocation) || r.NewInvocation == b.OldInvocation || r.Quiescent == "") {
		return false
	}
	switch r.Stage {
	case Ready, Stopped:
		return r.Quiescent == "" && r.NewInvocation == "" && r.Retries == 0
	case Exchanging, Starting:
		return r.Quiescent != "" && r.NewInvocation == "" && r.Retries == 0
	case Waiting, Confirming, Committed:
		return r.NewInvocation != "" && r.Retries == 0
	case Recovering, Console, Restored:
		return r.Retries > 0
	default:
		return false
	}
}

func Decode(raw []byte) (Record, error) {
	var r Record
	if len(raw) > 8192 || json.Unmarshal(raw, &r) != nil || !r.Valid() {
		return Record{}, ErrState
	}
	exact, err := json.Marshal(r)
	if err != nil || !bytes.Equal(exact, raw) {
		return Record{}, ErrState
	}
	return r, nil
}

// Host operations verify their own preconditions using the live services,
// signed file identities and local monotonic deadline. Never infer which
// directory is live from a journal that may precede a power failure.
type Host interface {
	Now() (Clock, error)
	Save(Record) error
	Ready(context.Context, Record) error
	Backup(context.Context, Record, bool) (string, error)
	Stop(context.Context, Record) error
	Exchange(context.Context, Record) error
	Start(context.Context, Record) (string, error)
	Check(context.Context, Record) error
	Resume(context.Context, Record) error
	Restore(context.Context, Record) error
}

func (r Record) Live(now Clock) bool {
	return r.Start.Live(now) && r.Approval.Issued <= now.UTC && now.UTC < r.Approval.Expires
}

func live(ctx context.Context, h Host, r Record) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now, e := h.Now()
	if e != nil || !r.Live(now) {
		return ErrTime
	}
	return nil
}

func save(h Host, r *Record, n Record) error {
	if !n.Valid() {
		return ErrState
	}
	if err := h.Save(n); err != nil {
		return err
	}
	*r = n
	return nil
}

func Begin(ctx context.Context, h Host, r *Record) error {
	if r == nil || !r.Valid() || r.Stage != Prepared || ctx.Err() != nil {
		return ErrState
	}
	if err := h.Ready(ctx, *r); err != nil {
		return err
	}
	first, e := h.Backup(ctx, *r, false)
	if e != nil || !good(first) {
		return errors.Join(ErrState, e)
	}
	if err := h.Ready(ctx, *r); err != nil {
		return err
	}
	at, e := h.Now()
	if e != nil || !at.valid() || r.Approval.Issued > at.UTC || r.Approval.Expires-at.UTC < int64(Window/time.Second) {
		return ErrTime
	}
	next := *r
	next.Stage, next.Start, next.Before = Ready, at, first
	if err := save(h, r, next); err != nil {
		return err
	}
	if err := switchKit(ctx, h, r); err != nil {
		return fallback(h, r, err)
	}
	return nil
}

func switchKit(ctx context.Context, h Host, r *Record) error {
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	if err := h.Stop(ctx, *r); err != nil {
		return err
	}
	next := *r
	next.Stage = Stopped
	if err := save(h, r, next); err != nil {
		return err
	}
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	second, e := h.Backup(ctx, *r, true)
	if e != nil || !good(second) {
		return errors.Join(ErrState, e)
	}
	next.Stage, next.Quiescent = Exchanging, second
	if err := save(h, r, next); err != nil {
		return err
	}
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	if err := h.Exchange(ctx, *r); err != nil {
		return err
	}
	next.Stage = Starting
	if err := save(h, r, next); err != nil {
		return err
	}
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	service, err := h.Start(ctx, *r)
	if err != nil {
		return err
	}
	next.NewInvocation = service
	next.Stage = Waiting
	if !next.Valid() {
		return ErrState
	}
	if err := h.Check(ctx, next); err != nil {
		return err
	}
	if err := live(ctx, h, next); err != nil {
		return err
	}
	return save(h, r, next)
}

func Confirm(ctx context.Context, h Host, r *Record) error {
	if r == nil || !r.Valid() || r.Stage != Waiting {
		return ErrState
	}
	if err := confirm(ctx, h, r); err != nil {
		return fallback(h, r, err)
	}
	return nil
}

func confirm(ctx context.Context, h Host, r *Record) error {
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	if err := h.Check(ctx, *r); err != nil {
		return err
	}
	next := *r
	next.Stage = Confirming
	if err := save(h, r, next); err != nil {
		return err
	}
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	if err := h.Resume(ctx, *r); err != nil {
		return err
	}
	if err := h.Check(ctx, *r); err != nil {
		return err
	}
	if err := live(ctx, h, *r); err != nil {
		return err
	}
	next.Stage = Committed
	return save(h, r, next)
}

// Watch is always called with an exclusive lock. An intermediate phase
// without its owning process means interruption, even before the deadline.
func Watch(ctx context.Context, h Host, r *Record) error {
	if r == nil || !r.Valid() {
		return ErrState
	}
	if r.Finished() || r.Stage == Prepared {
		return nil
	}
	if r.Stage == Console {
		return ErrRecovery
	}
	if r.Stage == Waiting && live(ctx, h, *r) == nil && h.Check(ctx, *r) == nil && live(ctx, h, *r) == nil {
		return nil
	}
	return fallback(h, r, nil)
}

func Rollback(h Host, r *Record) error {
	if r == nil || !r.Valid() || r.Stage == Committed {
		return ErrState
	}
	if r.Finished() {
		return nil
	}
	if r.Stage == Prepared {
		next := *r
		next.Stage = Aborted
		return save(h, r, next)
	}
	return fallback(h, r, nil)
}

func fallback(h Host, r *Record, cause error) error {
	if cause != nil {
		cause = errors.Join(ErrTrial, cause)
	}
	next := *r
	if next.Retries >= Attempts {
		next.Stage = Console
		return errors.Join(ErrRecovery, cause, save(h, r, next))
	}
	next.Stage = Recovering
	next.Retries++
	if err := save(h, r, next); err != nil {
		return errors.Join(err, cause, ErrRecovery)
	}
	// A cancelled operator or expired trial never cancels rollback.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if e := h.Restore(ctx, *r); e != nil {
		var mark error
		if r.Retries == Attempts {
			next.Stage = Console
			mark = save(h, r, next)
		}
		return errors.Join(ErrRecovery, cause, e, mark)
	}
	next.Stage = Restored
	return errors.Join(cause, save(h, r, next))
}
