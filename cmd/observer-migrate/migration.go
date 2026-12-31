package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"runtime"
	"time"

	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
)

const (
	schema              = 1
	preserveSchema      = 2
	linuxPreserveSchema = 3
	window              = 15 * time.Minute

	switching        = "switching"
	waiting          = "awaiting-login"
	awaitingIdentity = "awaiting-identity"
	verified         = "awaiting-business-check"
	committing       = "committing"
	committed        = "committed"
	recovering       = "recovering"
	rescue           = "console-required"
	restored         = "restored"
	maxAttempts      = 3
)

var (
	errInvalid  = errors.New("invalid migration journal, use the independent recovery console")
	errExpired  = errors.New("trial deadline, clock change or reboot detected")
	errIdentity = errors.New("client identity, network or original settings could not be verified")
	errPreserve = errors.New("same-device migration requires a supported original, verified addresses, policy and a matching kit")
	errPending  = errors.New("official login and machine approval are still pending")
	errState    = errors.New("command does not match the current transaction or phase")
	errRestore  = errors.New("automatic recovery incomplete, check the independent console")
	digest      = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type stamp struct {
	Boot   string
	Uptime time.Duration
	UTC    int64
}

func (s stamp) deadline() time.Time { return time.Unix(s.UTC, 0).UTC().Add(window) }

func (s stamp) valid() bool {
	return digest.MatchString(s.Boot) && s.UTC > 0 && s.Uptime > 0
}

func (s stamp) live(now stamp) bool {
	return s.valid() && now.valid() && s.Boot == now.Boot &&
		s.UTC <= now.UTC && now.UTC-s.UTC < int64(window/time.Second) &&
		s.Uptime <= now.Uptime && now.Uptime-s.Uptime < window
}

type policy struct {
	DNS, Routes, SSH, Shields, MagicDNS bool
	Unattended                          bool `json:",omitempty"`
}

// IDs are only compared locally. Neither the journal nor the status command
// needs raw machine IDs, IPs, login URLs or the contents of the native store.
type identity struct {
	Node, Network string
	Policy        policy
	Addresses     string `json:",omitempty"`
	Device        string `json:",omitempty"`
}

type baseline struct {
	Identity     identity
	Version      string
	Enabled      bool
	Installation string
	Invocation   string
	Daemon       string `json:",omitempty"`
}

type transaction struct {
	Schema                int
	ID, Phase             string
	Start                 stamp
	Original              baseline
	Before, Stopped       string
	Invocation, Candidate string
	Attempts              int
}

func hash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (t transaction) preserves() bool {
	return t.Schema == preserveSchema || t.Schema == linuxPreserveSchema
}

func (b baseline) validMode(preserve bool) bool {
	if !preserve {
		return b.Identity.Addresses == "" && b.Identity.Device == "" && b.Daemon == ""
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		return b.canPreserveLinux()
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		return currentLinuxRelease(b.Version) && b.canPreserveLinux()
	}
	return runtime.GOOS == "windows" && runtime.GOARCH == "amd64" &&
		kitrelease.CanPreserveWindows(b.Version) && b.Identity.Policy.Unattended &&
		!b.Identity.Policy.SSH && digest.MatchString(b.Identity.Addresses) && digest.MatchString(b.Identity.Device) && digest.MatchString(b.Daemon)
}

func (t transaction) valid() bool {
	b := t.Original
	if t.Schema == preserveSchema && runtime.GOOS != "windows" || t.Schema == linuxPreserveSchema && runtime.GOOS != "linux" {
		return false
	}
	if t.Schema != schema && !t.preserves() || !b.validMode(t.preserves()) || !runID.MatchString(t.ID) || !t.Start.valid() ||
		!nativeVersion(b.Version) || !digest.MatchString(b.Identity.Node) || !digest.MatchString(b.Identity.Network) ||
		!runID.MatchString(b.Invocation) || !digest.MatchString(b.Installation) || !digest.MatchString(t.Before) ||
		t.Attempts < 0 || t.Attempts > maxAttempts ||
		t.Stopped != "" && !digest.MatchString(t.Stopped) ||
		t.Invocation != "" && !runID.MatchString(t.Invocation) ||
		t.Candidate != "" && (!digest.MatchString(t.Candidate) || (t.Candidate == b.Identity.Node) != t.preserves()) {
		return false
	}
	switch t.Phase {
	case switching, recovering, rescue, restored:
		return true
	case waiting:
		return !t.preserves() && t.Stopped != "" && t.Invocation != ""
	case awaitingIdentity, verified, committing, committed:
		return (t.Phase != awaitingIdentity || t.preserves()) && t.Stopped != "" && t.Invocation != "" && t.Candidate != ""
	}
	return false
}

// All these operations run under a non-blocking, process-scoped lock. A
// separate timer obtains the same lock after a crash. It never waits for a
// human or sends a request to the Tailscale control plane.
type machine interface {
	now() (stamp, error)
	save(transaction) error
	preflight(context.Context) (baseline, error)
	backup(context.Context, transaction, bool) (string, error)
	stopOriginal(context.Context, transaction) error
	startFull(context.Context, transaction) (string, error)
	inspect(context.Context, transaction) (identity, error)
	enableFull(context.Context, transaction) error
	prepareRevert(context.Context, transaction) error
	restore(context.Context, transaction) error
}

func execute(ctx context.Context, m machine, t *transaction, cmd command) error {
	if t.ID != "" && !t.valid() {
		return errInvalid
	}
	if cmd.action == "status" {
		return nil
	}
	if cmd.action == "plan" || cmd.action == "begin" {
		if t.ID != "" && t.Phase != restored {
			return errState
		}
		old, err := m.preflight(ctx)
		if err != nil {
			return err
		}
		if !old.validMode(cmd.preserve) {
			return errPreserve
		}
		if cmd.action == "plan" {
			return nil
		}
		return begin(ctx, m, t, old)
	}
	if cmd.action == "watch" {
		switch t.Phase {
		case "", committed, restored, rescue:
			return nil
		case switching, committing, recovering:
			return revert(m, t, nil)
		}
	} else if t.ID == "" || t.ID != cmd.id {
		return errState
	}
	if cmd.action == "rollback" {
		if t.Phase == restored {
			return nil
		}
		if t.Phase == committed {
			if err := m.prepareRevert(ctx, *t); err != nil {
				return err
			}
		}
		t.Attempts = 0
		return revert(m, t, nil)
	}
	if cmd.action == "verify" && (t.Phase != waiting && t.Phase != awaitingIdentity ||
		cmd.sameNode && t.Schema != linuxPreserveSchema) || cmd.action == "confirm" && t.Phase != verified {
		return errState
	}
	if err := checkTrial(ctx, m, *t); err != nil {
		return revert(m, t, err)
	}
	fresh, err := m.inspect(ctx, *t)
	// An inspection may use the very last seconds of the trial. Recheck
	// before the pending-login or already-pinned fast path can return.
	if check := checkTrial(ctx, m, *t); check != nil {
		return revert(m, t, check)
	}
	if errors.Is(err, errPending) && t.Phase == waiting && t.Candidate == "" {
		if cmd.action == "watch" {
			return nil
		}
		return errPending
	}
	if t.preserves() && errors.Is(err, errPending) {
		return revert(m, t, errIdentity)
	}
	if err != nil {
		return revert(m, t, err)
	}
	old := t.Original.Identity
	if !digest.MatchString(fresh.Node) || fresh.Network != old.Network || (fresh.Node == old.Node) != t.preserves() ||
		fresh.Addresses != old.Addresses || fresh.Device != old.Device || fresh.Policy != old.Policy ||
		t.Candidate != "" && fresh.Node != t.Candidate ||
		cmd.action == "verify" && !cmd.sameNode && fresh.Node != hash([]byte(cmd.expected)) {
		return revert(m, t, errIdentity)
	}
	if cmd.action == "watch" && t.Candidate != "" {
		return nil
	}
	t.Candidate = fresh.Node
	next := *t
	switch cmd.action {
	case "verify":
		next.Phase = verified
	case "confirm":
		// Persist this intent before touching boot policy. A crash after
		// enable but before the final durable decision is a failed switch,
		// including when there was no enablement change to observe.
		next.Phase = committing
		if err := m.save(next); err != nil {
			return revert(m, t, err)
		}
		*t = next
		if err := checkTrial(ctx, m, *t); err != nil {
			return revert(m, t, err)
		}
		if err := m.enableFull(ctx, *t); err != nil {
			return revert(m, t, err)
		}
		// Enabling at boot is a separate write. Bind the final decision to
		// a live, unchanged instance after it as well.
		next.Phase = committed
		if current, err := m.inspect(ctx, next); err != nil || current != fresh {
			return revert(m, t, errIdentity)
		}
	case "watch":
		// Pin the first observed authenticated identity even before verify.
	default:
		return errState
	}
	if err := checkTrial(ctx, m, *t); err != nil {
		return revert(m, t, err)
	}
	if err := m.save(next); err != nil {
		return revert(m, t, err)
	}
	*t = next
	// The final commit is a durable decision, not another trial record.
	// Check all provisional writes again before returning to the caller.
	if t.Phase != committed {
		if err := checkTrial(ctx, m, *t); err != nil {
			return revert(m, t, err)
		}
	}
	return nil
}

func checkTrial(ctx context.Context, m machine, t transaction) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now, err := m.now()
	if err != nil || !t.Start.live(now) {
		return errExpired
	}
	return ctx.Err()
}

// Keep the first inspection separate from any subsequent rollback error.
// Only the generic identity failure is visible to error traversal or logs.
type firstIdentityFailure struct{ reason error }

func (firstIdentityFailure) Error() string { return errIdentity.Error() }
func (firstIdentityFailure) Unwrap() error { return errIdentity }

func begin(ctx context.Context, m machine, t *transaction, old baseline) error {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return errInvalid
	}
	next := transaction{Schema: schema, ID: hex.EncodeToString(id[:]), Original: old, Phase: switching}
	if old.Daemon != "" {
		next.Schema = preserveSchema
		if runtime.GOOS == "linux" {
			next.Schema = linuxPreserveSchema
		}
	}
	var err error
	next.Before, err = m.backup(ctx, next, false)
	if err != nil {
		return err
	}
	// An identity, service or startup change during backup invalidates the
	// authorization. Do not stop an unrecognized original.
	if current, err := m.preflight(ctx); err != nil || current != old {
		return errors.Join(errIdentity, err)
	}
	if next.Start, err = m.now(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = m.save(next); err != nil {
		return err
	}
	*t = next
	if err = checkTrial(ctx, m, *t); err != nil {
		return revert(m, t, err)
	}
	if err = m.stopOriginal(ctx, *t); err != nil {
		return revert(m, t, err)
	}
	if t.Stopped, err = m.backup(ctx, *t, true); err != nil {
		return revert(m, t, err)
	}
	if err = m.save(*t); err != nil {
		return revert(m, t, err)
	}
	if err = checkTrial(ctx, m, *t); err != nil {
		return revert(m, t, err)
	}
	if t.Invocation, err = m.startFull(ctx, *t); err != nil {
		return revert(m, t, err)
	}
	if err = checkTrial(ctx, m, *t); err != nil {
		return revert(m, t, err)
	}
	if t.preserves() {
		// Never invite a fresh login against the original store. Pin the
		// running instance before asking for independent business proof.
		current, observeErr := m.inspect(ctx, *t)
		if observeErr != nil || current != old.Identity {
			cause := errIdentity
			if t.Schema == preserveSchema {
				cause = firstIdentityFailure{reason: observeErr}
			}
			return revert(m, t, cause)
		}
		if err = checkTrial(ctx, m, *t); err != nil {
			return revert(m, t, err)
		}
		t.Candidate, t.Phase = current.Node, awaitingIdentity
	} else {
		t.Phase = waiting
	}
	if err = m.save(*t); err != nil {
		return revert(m, t, err)
	}
	if err = checkTrial(ctx, m, *t); err != nil {
		return revert(m, t, err)
	}
	return nil
}

func revert(m machine, t *transaction, cause error) error {
	// A caller disappearing must not cancel the work needed to get them
	// back online. Never start a rollback of a committed run without first
	// arming the independent recovery path.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	next := *t
	next.Phase = recovering
	armErr := m.save(next)
	if armErr != nil && t.Phase == committed {
		return armErr
	}
	*t = next
	if err := m.restore(ctx, *t); err != nil {
		t.Attempts++
		if t.Attempts >= maxAttempts {
			t.Phase = rescue
		}
		return errors.Join(cause, errRestore, err, armErr, m.save(*t))
	}
	t.Phase = restored
	return errors.Join(cause, armErr, m.save(*t))
}
