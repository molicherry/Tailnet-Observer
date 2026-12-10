package g06derprunner

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultConfirmWindow is the default T80 Dead Man's Switch confirmation window (PRD 9.8.1).
	DefaultConfirmWindow = 5 * time.Minute

	// MaxConfirmWindow bounds the confirmation window so confirmation timers cannot be extended indefinitely.
	MaxConfirmWindow = 15 * time.Minute

	// DefaultManualPublishWindow is the default validity window for AwaitingManualPublish candidates.
	DefaultManualPublishWindow = 30 * time.Minute

	// MinManagerSecretBytes enforces sufficient entropy for Manager-only HMAC confirmation keys.
	MinManagerSecretBytes = 16
)

var (
	// ErrInvalidTransition indicates an action is not valid from the current state machine state.
	ErrInvalidTransition = errors.New("invalid state transition")

	// ErrUnauthorizedApprover indicates an unauthorized actor (such as Observer Server) attempted approval or commit (AT16, D10, T52).
	ErrUnauthorizedApprover = errors.New("unauthorized approver or issuer role")

	// ErrInsecureApprovalChannel indicates approval arrived via HTTP or public Tunnel instead of Tailnet HTTPS or local CLI (D10, T52).
	ErrInsecureApprovalChannel = errors.New("insecure approval channel: only Tailnet HTTPS or local CLI is permitted")

	// ErrPlanDigestMismatch indicates plan parameters changed or token/confirmation digest does not match current plan (AT16, T70).
	ErrPlanDigestMismatch = errors.New("plan digest mismatch")

	// ErrTokenExpired indicates an approval token or commit confirmation has expired (T70, T80).
	ErrTokenExpired = errors.New("token or confirmation expired")

	// ErrReplayDetected indicates a previously consumed nonce was replayed (AT16, AT21, T80).
	ErrReplayDetected = errors.New("nonce replay detected")

	// ErrHeartbeatNotAllowed indicates a regular heartbeat attempted to act as a T80 commit confirmation (PRD 9.8.1).
	ErrHeartbeatNotAllowed = errors.New("heartbeat cannot substitute for Manager commit confirmation")

	// ErrInvalidSignature indicates an empty, malformed, or forged HMAC-SHA256 commit confirmation signature.
	ErrInvalidSignature = errors.New("invalid or forged commit confirmation signature")

	// ErrConfirmationMismatch indicates JobID, ResourceID, or TargetVersion in CommitConfirmation does not match the job.
	ErrConfirmationMismatch = errors.New("commit confirmation target mismatch")

	// ErrCommitDeadlineExceeded indicates confirmation arrived at or after ConfirmDeadline (PRD 9.8.1, T80).
	ErrCommitDeadlineExceeded = errors.New("confirm deadline already exceeded; rollback triggered")

	// ErrMissingPreviousVersion indicates an upgrade lacked persisted previous version or config digest before switching.
	ErrMissingPreviousVersion = errors.New("upgrade requires non-empty previous_version and previous_config_digest")

	// ErrFakePreviousVersionForbidden indicates an attempt to attach a previous version to a first-time deployment (AT32).
	ErrFakePreviousVersionForbidden = errors.New("first-time deployment must not specify or fabricate a previous version")

	// ErrInsufficientMapPropagation indicates fewer than two authorized nodes verified the new DERP Map (PRD 9.7).
	ErrInsufficientMapPropagation = errors.New("at least 2 authorized nodes must observe the updated DERP Map")

	// ErrLocalUnhealthy indicates transition to AwaitingCommit cannot proceed while local healthcheck is failing.
	ErrLocalUnhealthy = errors.New("local healthcheck is not healthy")

	// ErrMapConflict412 simulates or represents an HTTP 412 ETag precondition failure from the control plane (T49, AT20).
	ErrMapConflict412 = errors.New("control plane HTTP 412 ETag precondition failed")

	// ErrControlPlaneUnreachable represents control plane unreachability during publish or Map rollback (AT21, AT32).
	ErrControlPlaneUnreachable = errors.New("control plane unreachable")

	// ErrMissingStatePath indicates no state dir or state file path was configured for atomic persistence.
	ErrMissingStatePath = errors.New("state directory or state file path is required")

	// ErrInvalidConfig indicates invalid state machine constructor configuration.
	ErrInvalidConfig = errors.New("invalid state machine configuration")
)

// Clock provides injectable time for deterministic T80 timer and recovery testing.
type Clock interface {
	Now() time.Time
}

// RealClock returns wall-clock time.
type RealClock struct{}

// Now implements Clock using time.Now().
func (RealClock) Now() time.Time { return time.Now() }

// JobState represents the 17 DERP deployment lifecycle states defined in docs/DERP.md §5.1.
type JobState string

const (
	StateDraft                 JobState = "Draft"
	StateValidated             JobState = "Validated"
	StateAwaitingApproval      JobState = "AwaitingApproval"
	StateApproved              JobState = "Approved"
	StateDeploying             JobState = "Deploying"
	StateVerifying             JobState = "Verifying"
	StatePublishing            JobState = "Publishing"
	StateAwaitingManualPublish JobState = "AwaitingManualPublish"
	StateMonitoring            JobState = "Monitoring"
	StateAwaitingCommit        JobState = "AwaitingCommit"
	StateCommitted             JobState = "Committed"
	StateCompleted             JobState = "Completed"
	StateRollingBack           JobState = "RollingBack"
	StateRolledBack            JobState = "RolledBack"
	StateRollbackPending       JobState = "RollbackPending"
	StateCancelled             JobState = "Cancelled"
	StateFailed                JobState = "Failed"
)

var validJobStates = map[JobState]struct{}{
	StateDraft:                 {},
	StateValidated:             {},
	StateAwaitingApproval:      {},
	StateApproved:              {},
	StateDeploying:             {},
	StateVerifying:             {},
	StatePublishing:            {},
	StateAwaitingManualPublish: {},
	StateMonitoring:            {},
	StateAwaitingCommit:        {},
	StateCommitted:             {},
	StateCompleted:             {},
	StateRollingBack:           {},
	StateRolledBack:            {},
	StateRollbackPending:       {},
	StateCancelled:             {},
	StateFailed:                {},
}

var terminalJobStates = map[JobState]struct{}{
	StateCompleted:       {},
	StateRolledBack:      {},
	StateRollbackPending: {},
	StateCancelled:       {},
	StateFailed:          {},
}

// AllJobStates returns all 17 JobStates defined in docs/DERP.md §5.1.
func AllJobStates() []JobState {
	return []JobState{
		StateDraft,
		StateValidated,
		StateAwaitingApproval,
		StateApproved,
		StateDeploying,
		StateVerifying,
		StatePublishing,
		StateAwaitingManualPublish,
		StateMonitoring,
		StateAwaitingCommit,
		StateCommitted,
		StateCompleted,
		StateRollingBack,
		StateRolledBack,
		StateRollbackPending,
		StateCancelled,
		StateFailed,
	}
}

// IsValid reports whether s is one of the 17 valid states.
func (s JobState) IsValid() bool {
	_, ok := validJobStates[s]
	return ok
}

// IsTerminal reports whether s is a terminal lifecycle state.
func (s JobState) IsTerminal() bool {
	_, ok := terminalJobStates[s]
	return ok
}

// ApproverRole identifies the actor issuing high-risk approvals or commit confirmations.
type ApproverRole string

const (
	ApproverServer       ApproverRole = "server"
	ApproverManagerHTTPS ApproverRole = "manager_https"
	ApproverManagerCLI   ApproverRole = "manager_cli"
)

// ApprovalChannel identifies the transport channel used to submit a high-risk approval.
type ApprovalChannel string

const (
	ChannelTailnetHTTPS ApprovalChannel = "tailnet_https"
	ChannelLocalCLI     ApprovalChannel = "local_cli"
	ChannelTailnetHTTP  ApprovalChannel = "tailnet_http"
	ChannelPublicTunnel ApprovalChannel = "public_tunnel"
)

// ApprovalToken binds an administrative approval to a specific plan digest, target, and nonce.
type ApprovalToken struct {
	JobID         string          `json:"job_id"`
	PlanDigest    string          `json:"plan_digest"`
	ResourceID    string          `json:"resource_id"`
	TargetVersion string          `json:"target_version"`
	Approver      ApproverRole    `json:"approver"`
	Channel       ApprovalChannel `json:"channel"`
	ActorID       string          `json:"actor_id"`
	Nonce         string          `json:"nonce"`
	IssuedAt      time.Time       `json:"issued_at"`
	ExpiresAt     time.Time       `json:"expires_at"`
}

// CommitConfirmation represents the T80 Manager-issued confirmation required to prevent auto-rollback.
type CommitConfirmation struct {
	JobID         string       `json:"job_id"`
	PlanDigest    string       `json:"plan_digest"`
	ResourceID    string       `json:"resource_id"`
	TargetVersion string       `json:"target_version"`
	Nonce         string       `json:"nonce"`
	IssuedAt      time.Time    `json:"issued_at"`
	ExpiresAt     time.Time    `json:"expires_at"`
	Issuer        ApproverRole `json:"issuer"`
	IsHeartbeat   bool         `json:"is_heartbeat"`
	Signature     string       `json:"signature"`
}

// CommitVerifier verifies cryptographic authenticity of CommitConfirmation payloads.
type CommitVerifier interface {
	Verify(conf CommitConfirmation, now time.Time) error
}

// HMACCommitVerifier signs and verifies CommitConfirmations with a Manager-only HMAC-SHA256 secret.
type HMACCommitVerifier struct {
	secret []byte
}

// NewHMACCommitVerifier constructs an HMACCommitVerifier after validating secret length.
func NewHMACCommitVerifier(managerSecret []byte) (*HMACCommitVerifier, error) {
	if len(managerSecret) < MinManagerSecretBytes {
		return nil, fmt.Errorf("%w: manager secret must be at least %d bytes", ErrInvalidConfig, MinManagerSecretBytes)
	}
	copied := make([]byte, len(managerSecret))
	copy(copied, managerSecret)
	return &HMACCommitVerifier{secret: copied}, nil
}

// Sign computes and attaches the HMAC-SHA256 hex signature to conf.
func (v *HMACCommitVerifier) Sign(conf CommitConfirmation) (CommitConfirmation, error) {
	if v == nil || len(v.secret) < MinManagerSecretBytes {
		return CommitConfirmation{}, ErrInvalidSignature
	}
	sig, err := v.computeMAC(conf)
	if err != nil {
		return CommitConfirmation{}, err
	}
	conf.Signature = sig
	return conf, nil
}

// Verify validates signature integrity and confirmation expiry against now.
func (v *HMACCommitVerifier) Verify(conf CommitConfirmation, now time.Time) error {
	if v == nil || len(v.secret) < MinManagerSecretBytes {
		return ErrInvalidSignature
	}
	if conf.Signature == "" {
		return fmt.Errorf("%w: empty signature", ErrInvalidSignature)
	}
	gotBytes, err := hex.DecodeString(conf.Signature)
	if err != nil {
		return fmt.Errorf("%w: invalid hex signature", ErrInvalidSignature)
	}
	expectedHex, err := v.computeMAC(conf)
	if err != nil {
		return err
	}
	expectedBytes, err := hex.DecodeString(expectedHex)
	if err != nil {
		return fmt.Errorf("%w: internal decode error", ErrInvalidSignature)
	}
	if !hmac.Equal(gotBytes, expectedBytes) {
		return fmt.Errorf("%w: signature mismatch", ErrInvalidSignature)
	}
	if conf.ExpiresAt.IsZero() || !now.Before(conf.ExpiresAt) || conf.IssuedAt.After(now) || conf.ExpiresAt.Before(conf.IssuedAt) {
		return ErrTokenExpired
	}
	return nil
}

func (v *HMACCommitVerifier) computeMAC(conf CommitConfirmation) (string, error) {
	mac := hmac.New(sha256.New, v.secret)
	payload := canonicalCommitPayload(conf)
	if _, err := mac.Write(payload); err != nil {
		return "", fmt.Errorf("compute hmac: %w", err)
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func canonicalCommitPayload(conf CommitConfirmation) []byte {
	var buf []byte
	fields := []string{
		conf.JobID,
		conf.PlanDigest,
		conf.ResourceID,
		conf.TargetVersion,
		conf.Nonce,
		conf.IssuedAt.UTC().Format(time.RFC3339Nano),
		conf.ExpiresAt.UTC().Format(time.RFC3339Nano),
		string(conf.Issuer),
		strconv.FormatBool(conf.IsHeartbeat),
	}
	for _, f := range fields {
		buf = strconv.AppendInt(buf, int64(len(f)), 10)
		buf = append(buf, ':')
		buf = append(buf, f...)
		buf = append(buf, '|')
	}
	return buf
}

// CompensationStep describes a structured manual recovery step recorded when entering RollbackPending.
type CompensationStep struct {
	Order       int    `json:"order"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Detail      string `json:"detail"`
	CommandHint string `json:"command_hint"`
}

// AuditEntry captures a sanitized state transition record without secrets (T40, T58).
type AuditEntry struct {
	Timestamp time.Time `json:"timestamp"`
	FromState JobState  `json:"from_state"`
	ToState   JobState  `json:"to_state"`
	Actor     string    `json:"actor"`
	Reason    string    `json:"reason"`
}

// RecoveryPoint captures the durable disk state required to resume or auto-rollback across Runner restarts.
type RecoveryPoint struct {
	JobID                    string             `json:"job_id"`
	ResourceID               string             `json:"resource_id"`
	IsUpgrade                bool               `json:"is_upgrade"`
	PreviousVersion          string             `json:"previous_version"`
	PreviousConfigDigest     string             `json:"previous_config_digest"`
	TargetVersion            string             `json:"target_version"`
	PlanDigest               string             `json:"plan_digest"`
	ConfirmDeadline          time.Time          `json:"confirm_deadline"`
	MapPublished             bool               `json:"map_published"`
	ManualPublishMode        bool               `json:"manual_publish_mode"`
	State                    JobState           `json:"state"`
	Spec                     DERPDeploymentSpec `json:"spec"`
	ManualPublishDeadline    time.Time          `json:"manual_publish_deadline,omitempty"`
	ConfirmWindow            time.Duration      `json:"confirm_window"`
	ManualPublishWindow      time.Duration      `json:"manual_publish_window"`
	LocalHealthy             bool               `json:"local_healthy"`
	Approved                 bool               `json:"approved"`
	ApprovedPlanDigest       string             `json:"approved_plan_digest,omitempty"`
	ApprovedBy               ApproverRole       `json:"approved_by,omitempty"`
	ApprovalChannel          ApprovalChannel    `json:"approval_channel,omitempty"`
	ApprovalInvalidated      bool               `json:"approval_invalidated"`
	RequiresReApproval       bool               `json:"requires_reapproval"`
	ConsumedApprovalNonces   []string           `json:"consumed_approval_nonces,omitempty"`
	ConsumedCommitNonces     []string           `json:"consumed_commit_nonces,omitempty"`
	RollbackTriggered        bool               `json:"rollback_triggered"`
	RollbackReason           string             `json:"rollback_reason,omitempty"`
	CandidateAborted         bool               `json:"candidate_aborted"`
	CandidateCleaned         bool               `json:"candidate_cleaned"`
	ExistingServiceUntouched bool               `json:"existing_service_untouched"`
	LocalServiceIntact       bool               `json:"local_service_intact"`
	ManualCompensationSteps  []CompensationStep `json:"manual_compensation_steps,omitempty"`
	StateHistory             []JobState         `json:"state_history,omitempty"`
	AuditTrail               []AuditEntry       `json:"audit_trail,omitempty"`
	UpdatedAt                time.Time          `json:"updated_at"`
}

// RollbackFunc executes an external compensation step (control-plane Map rollback, local restore, or candidate cleanup).
type RollbackFunc func(ctx context.Context, rp RecoveryPoint) error

// StateMachineConfig configures a new DeploymentStateMachine.
type StateMachineConfig struct {
	JobID                string
	ResourceID           string
	IsUpgrade            bool
	PreviousVersion      string
	PreviousConfigDigest string
	Spec                 DERPDeploymentSpec
	ManualPublishMode    bool
	ConfirmWindow        time.Duration
	ManualPublishWindow  time.Duration
	StateDir             string
	StateFilePath        string
	Clock                Clock
	CommitVerifier       CommitVerifier
	MapRollbackFunc      RollbackFunc
	LocalRollbackFunc    RollbackFunc
	CandidateAbortFunc   RollbackFunc
}

// RecoveryOption customizes runtime callbacks when reloading a DeploymentStateMachine via RecoverFromDisk.
type RecoveryOption func(*DeploymentStateMachine)

// WithMapRollbackFunc injects the control-plane Map rollback callback during recovery.
func WithMapRollbackFunc(fn RollbackFunc) RecoveryOption {
	return func(sm *DeploymentStateMachine) {
		sm.mapRollbackFunc = fn
	}
}

// WithLocalRollbackFunc injects the local service restore callback during recovery.
func WithLocalRollbackFunc(fn RollbackFunc) RecoveryOption {
	return func(sm *DeploymentStateMachine) {
		sm.localRollbackFunc = fn
	}
}

// WithCandidateAbortFunc injects the candidate cleanup callback during recovery.
func WithCandidateAbortFunc(fn RollbackFunc) RecoveryOption {
	return func(sm *DeploymentStateMachine) {
		sm.candidateAbortFunc = fn
	}
}

// DeploymentStateMachine implements the 17-state DERP deployment and T80 Dead Man's Switch lifecycle.
type DeploymentStateMachine struct {
	opMu sync.Mutex
	mu   sync.Mutex

	rp                     RecoveryPoint
	statePath              string
	clock                  Clock
	verifier               CommitVerifier
	mapRollbackFunc        RollbackFunc
	localRollbackFunc      RollbackFunc
	candidateAbortFunc     RollbackFunc
	consumedApprovalNonces map[string]struct{}
	consumedCommitNonces   map[string]struct{}
}

// NewDeploymentStateMachine initializes a new Draft deployment job and persists its initial RecoveryPoint.
func NewDeploymentStateMachine(cfg StateMachineConfig) (*DeploymentStateMachine, error) {
	if err := validateSafeIdentifier("job_id", cfg.JobID); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := validateSafeIdentifier("resource_id", cfg.ResourceID); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if cfg.IsUpgrade {
		if cfg.PreviousVersion == "" || cfg.PreviousConfigDigest == "" {
			return nil, ErrMissingPreviousVersion
		}
	} else {
		if cfg.PreviousVersion != "" || cfg.PreviousConfigDigest != "" {
			return nil, ErrFakePreviousVersionForbidden
		}
	}

	statePath := cfg.StateFilePath
	if statePath == "" {
		if cfg.StateDir == "" {
			return nil, ErrMissingStatePath
		}
		statePath = filepath.Join(cfg.StateDir, cfg.JobID+".recovery.json")
	}

	clock := cfg.Clock
	if clock == nil {
		clock = RealClock{}
	}

	confirmWin := cfg.ConfirmWindow
	if confirmWin <= 0 {
		confirmWin = DefaultConfirmWindow
	}
	if confirmWin > MaxConfirmWindow {
		confirmWin = MaxConfirmWindow
	}

	manualWin := cfg.ManualPublishWindow
	if manualWin <= 0 {
		manualWin = DefaultManualPublishWindow
	}

	sanitizedSpec := cfg.Spec.Sanitized()
	now := clock.Now().UTC()

	rp := RecoveryPoint{
		JobID:                cfg.JobID,
		ResourceID:           cfg.ResourceID,
		IsUpgrade:            cfg.IsUpgrade,
		PreviousVersion:      cfg.PreviousVersion,
		PreviousConfigDigest: cfg.PreviousConfigDigest,
		TargetVersion:        sanitizedSpec.TargetVersion,
		PlanDigest:           sanitizedSpec.ComputePlanDigest(),
		ManualPublishMode:    cfg.ManualPublishMode,
		State:                StateDraft,
		Spec:                 sanitizedSpec,
		ConfirmWindow:        confirmWin,
		ManualPublishWindow:  manualWin,
		LocalServiceIntact:   cfg.IsUpgrade,
		StateHistory:         []JobState{StateDraft},
		AuditTrail: []AuditEntry{
			{
				Timestamp: now,
				FromState: "",
				ToState:   StateDraft,
				Actor:     "manager",
				Reason:    "job_created",
			},
		},
		UpdatedAt: now,
	}

	sm := &DeploymentStateMachine{
		rp:                     rp,
		statePath:              statePath,
		clock:                  clock,
		verifier:               cfg.CommitVerifier,
		mapRollbackFunc:        cfg.MapRollbackFunc,
		localRollbackFunc:      cfg.LocalRollbackFunc,
		candidateAbortFunc:     cfg.CandidateAbortFunc,
		consumedApprovalNonces: make(map[string]struct{}),
		consumedCommitNonces:   make(map[string]struct{}),
	}

	if err := writeRecoveryPointAtomic(sm.statePath, sm.rp); err != nil {
		return nil, fmt.Errorf("persist initial recovery point: %w", err)
	}
	return sm, nil
}

// RecoverFromDisk reloads a persisted RecoveryPoint after a simulated Runner crash/restart,
// restores ConfirmDeadline and consumed nonce replay protections, and immediately executes
// any overdue timeout rollback or safe-abort.
func RecoverFromDisk(statePath string, clock Clock, verifier CommitVerifier, opts ...RecoveryOption) (*DeploymentStateMachine, error) {
	if statePath == "" {
		return nil, ErrMissingStatePath
	}
	if clock == nil {
		clock = RealClock{}
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return nil, fmt.Errorf("read recovery point %s: %w", statePath, err)
	}
	var rp RecoveryPoint
	if err := json.Unmarshal(raw, &rp); err != nil {
		return nil, fmt.Errorf("decode recovery point %s: %w", statePath, err)
	}
	if !rp.State.IsValid() {
		return nil, fmt.Errorf("%w: invalid persisted state %q", ErrInvalidConfig, rp.State)
	}
	rp.Spec = rp.Spec.Sanitized()

	sm := &DeploymentStateMachine{
		rp:                     rp,
		statePath:              statePath,
		clock:                  clock,
		verifier:               verifier,
		consumedApprovalNonces: make(map[string]struct{}, len(rp.ConsumedApprovalNonces)),
		consumedCommitNonces:   make(map[string]struct{}, len(rp.ConsumedCommitNonces)),
	}
	for _, n := range rp.ConsumedApprovalNonces {
		sm.consumedApprovalNonces[n] = struct{}{}
	}
	for _, n := range rp.ConsumedCommitNonces {
		sm.consumedCommitNonces[n] = struct{}{}
	}
	for _, opt := range opts {
		if opt != nil {
			opt(sm)
		}
	}

	if err := sm.Tick(context.Background()); err != nil {
		return sm, err
	}
	return sm, nil
}

// State returns the current JobState thread-safely.
func (m *DeploymentStateMachine) State() JobState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rp.State
}

// StatePath returns the file path where RecoveryPoint JSON is persisted atomically.
func (m *DeploymentStateMachine) StatePath() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statePath
}

// PlanDigest returns the current canonical plan digest.
func (m *DeploymentStateMachine) PlanDigest() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rp.PlanDigest
}

// RecoveryPoint returns a defensive copy of the current RecoveryPoint snapshot.
func (m *DeploymentStateMachine) RecoveryPoint() RecoveryPoint {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.rp
	cp.Spec = cp.Spec.Sanitized()
	cp.ConsumedApprovalNonces = append([]string(nil), m.rp.ConsumedApprovalNonces...)
	cp.ConsumedCommitNonces = append([]string(nil), m.rp.ConsumedCommitNonces...)
	cp.ManualCompensationSteps = append([]CompensationStep(nil), m.rp.ManualCompensationSteps...)
	cp.StateHistory = append([]JobState(nil), m.rp.StateHistory...)
	cp.AuditTrail = append([]AuditEntry(nil), m.rp.AuditTrail...)
	return cp
}

// RenderSanitizedSummary returns a T40-safe summary of the deployment job with zero secrets.
func (m *DeploymentStateMachine) RenderSanitizedSummary() string {
	rp := m.RecoveryPoint()
	var b strings.Builder
	b.WriteString(fmt.Sprintf("job_id=%s resource_id=%s state=%s is_upgrade=%t\n", rp.JobID, rp.ResourceID, rp.State, rp.IsUpgrade))
	b.WriteString(fmt.Sprintf("target_version=%s previous_version=%s plan_digest=%s\n", rp.TargetVersion, rp.PreviousVersion, rp.PlanDigest))
	b.WriteString(fmt.Sprintf("map_published=%t manual_publish_mode=%t local_healthy=%t local_service_intact=%t\n",
		rp.MapPublished, rp.ManualPublishMode, rp.LocalHealthy, rp.LocalServiceIntact))
	if !rp.ConfirmDeadline.IsZero() {
		b.WriteString(fmt.Sprintf("confirm_deadline=%s\n", rp.ConfirmDeadline.UTC().Format(time.RFC3339)))
	}
	b.WriteString(rp.Spec.RenderSanitizedSummary())
	return RedactSecrets(b.String())
}

// ValidatePlan validates deployment parameters against PRD 9.5.1 / AT18 and transitions Draft -> Validated.
func (m *DeploymentStateMachine) ValidatePlan() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateDraft {
		return fmt.Errorf("%w: ValidatePlan requires Draft, got %s", ErrInvalidTransition, m.rp.State)
	}
	if err := ValidateDERPDeploymentSpec(m.rp.Spec); err != nil {
		return err
	}
	if m.rp.IsUpgrade && (m.rp.PreviousVersion == "" || m.rp.PreviousConfigDigest == "") {
		return ErrMissingPreviousVersion
	}
	if !m.rp.IsUpgrade && (m.rp.PreviousVersion != "" || m.rp.PreviousConfigDigest != "") {
		return ErrFakePreviousVersionForbidden
	}
	m.rp.PlanDigest = m.rp.Spec.ComputePlanDigest()
	m.rp.TargetVersion = m.rp.Spec.TargetVersion
	m.transitionLocked(StateValidated, "manager", "preflight_spec_validated")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// SubmitForApproval transitions Validated -> AwaitingApproval.
func (m *DeploymentStateMachine) SubmitForApproval() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateValidated {
		return fmt.Errorf("%w: SubmitForApproval requires Validated, got %s", ErrInvalidTransition, m.rp.State)
	}
	m.transitionLocked(StateAwaitingApproval, "manager", "submitted_for_approval")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// Approve validates independent Manager authorization (AT16, D10, T52) and transitions AwaitingApproval -> Approved.
func (m *DeploymentStateMachine) Approve(token ApprovalToken) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateAwaitingApproval {
		return fmt.Errorf("%w: Approve requires AwaitingApproval, got %s", ErrInvalidTransition, m.rp.State)
	}

	if token.Approver == ApproverServer || (token.Approver != ApproverManagerHTTPS && token.Approver != ApproverManagerCLI) {
		return fmt.Errorf("%w: role %q cannot approve high-risk DERP operations", ErrUnauthorizedApprover, token.Approver)
	}

	if token.Channel == ChannelTailnetHTTP || token.Channel == ChannelPublicTunnel ||
		(token.Channel != ChannelTailnetHTTPS && token.Channel != ChannelLocalCLI) {
		return fmt.Errorf("%w: channel %q is forbidden", ErrInsecureApprovalChannel, token.Channel)
	}

	if (token.Approver == ApproverManagerHTTPS && token.Channel != ChannelTailnetHTTPS) ||
		(token.Approver == ApproverManagerCLI && token.Channel != ChannelLocalCLI) {
		return fmt.Errorf("%w: approver %q mismatched with channel %q", ErrInsecureApprovalChannel, token.Approver, token.Channel)
	}

	if token.Nonce == "" {
		return fmt.Errorf("%w: empty approval nonce", ErrInvalidConfig)
	}
	if _, used := m.consumedApprovalNonces[token.Nonce]; used {
		return fmt.Errorf("%w: approval nonce %q already consumed", ErrReplayDetected, token.Nonce)
	}

	now := m.clock.Now().UTC()
	if token.ExpiresAt.IsZero() || !now.Before(token.ExpiresAt) || token.IssuedAt.After(now) || token.ExpiresAt.Before(token.IssuedAt) {
		return ErrTokenExpired
	}

	currentDigest := m.rp.Spec.ComputePlanDigest()
	if token.PlanDigest != currentDigest || token.PlanDigest != m.rp.PlanDigest {
		return fmt.Errorf("%w: token digest %q != plan digest %q", ErrPlanDigestMismatch, token.PlanDigest, currentDigest)
	}

	if token.JobID != m.rp.JobID || token.ResourceID != m.rp.ResourceID || token.TargetVersion != m.rp.TargetVersion {
		return fmt.Errorf("%w: approval target fields do not match job", ErrConfirmationMismatch)
	}

	m.consumedApprovalNonces[token.Nonce] = struct{}{}
	m.rp.ConsumedApprovalNonces = append(m.rp.ConsumedApprovalNonces, token.Nonce)
	m.rp.Approved = true
	m.rp.ApprovedPlanDigest = currentDigest
	m.rp.ApprovedBy = token.Approver
	m.rp.ApprovalChannel = token.Channel
	m.rp.ApprovalInvalidated = false
	m.rp.RequiresReApproval = false

	actor := string(token.Approver)
	if token.ActorID != "" {
		actor = string(token.Approver) + ":" + RedactSecrets(token.ActorID)
	}
	m.transitionLocked(StateApproved, actor, "manager_approved")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// ModifyPlan updates plan parameters prior to deployment. If the job was already Approved,
// the prior approval is invalidated and subsequent deployment without re-approval fails with ErrPlanDigestMismatch.
func (m *DeploymentStateMachine) ModifyPlan(newSpec DERPDeploymentSpec) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	switch m.rp.State {
	case StateDraft, StateValidated, StateAwaitingApproval, StateApproved:
	default:
		return fmt.Errorf("%w: cannot modify plan in state %s", ErrInvalidTransition, m.rp.State)
	}

	sanitized := newSpec.Sanitized()
	newDigest := sanitized.ComputePlanDigest()
	wasApproved := m.rp.State == StateApproved || m.rp.Approved

	m.rp.Spec = sanitized
	m.rp.PlanDigest = newDigest
	m.rp.TargetVersion = sanitized.TargetVersion

	if wasApproved && newDigest != m.rp.ApprovedPlanDigest {
		m.rp.Approved = false
		m.rp.ApprovalInvalidated = true
		m.rp.RequiresReApproval = true
		m.transitionLocked(StateDraft, "manager", "plan_modified_approval_invalidated")
		if err := writeRecoveryPointAtomic(m.statePath, m.rp); err != nil {
			return err
		}
		return fmt.Errorf("%w: plan parameters modified after approval; re-approval required", ErrPlanDigestMismatch)
	}

	if m.rp.State != StateDraft {
		m.transitionLocked(StateDraft, "manager", "plan_modified")
	}
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// RejectOrCancel cancels a pre-deployment job (Draft, Validated, AwaitingApproval, or Approved).
func (m *DeploymentStateMachine) RejectOrCancel(reason string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	switch m.rp.State {
	case StateDraft, StateValidated, StateAwaitingApproval, StateApproved:
	default:
		return fmt.Errorf("%w: cannot cancel in state %s", ErrInvalidTransition, m.rp.State)
	}

	m.rp.Approved = false
	m.transitionLocked(StateCancelled, "manager", nonEmptyReason(reason, "cancelled"))
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// StartDeployment verifies approval integrity and transitions Approved -> Deploying,
// persisting the pre-switch RecoveryPoint before any destructive action.
func (m *DeploymentStateMachine) StartDeployment() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.ApprovalInvalidated {
		return fmt.Errorf("%w: prior approval invalidated by plan modification", ErrPlanDigestMismatch)
	}
	if m.rp.State != StateApproved {
		return fmt.Errorf("%w: StartDeployment requires Approved, got %s", ErrInvalidTransition, m.rp.State)
	}
	currentDigest := m.rp.Spec.ComputePlanDigest()
	if !m.rp.Approved || m.rp.ApprovedPlanDigest != currentDigest || m.rp.PlanDigest != currentDigest {
		m.rp.Approved = false
		m.rp.ApprovalInvalidated = true
		m.rp.RequiresReApproval = true
		m.transitionLocked(StateDraft, "runner", "plan_digest_mismatch_blocked_deploy")
		if err := writeRecoveryPointAtomic(m.statePath, m.rp); err != nil {
			return err
		}
		return ErrPlanDigestMismatch
	}
	if m.rp.IsUpgrade && (m.rp.PreviousVersion == "" || m.rp.PreviousConfigDigest == "") {
		return ErrMissingPreviousVersion
	}

	m.transitionLocked(StateDeploying, "runner", "deployment_dispatched")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// StartVerification transitions Deploying -> Verifying and starts the T80 ConfirmDeadline timer
// as the candidate version takes effect.
func (m *DeploymentStateMachine) StartVerification() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateDeploying {
		return fmt.Errorf("%w: StartVerification requires Deploying, got %s", ErrInvalidTransition, m.rp.State)
	}
	now := m.clock.Now().UTC()
	m.rp.ConfirmDeadline = now.Add(m.rp.ConfirmWindow)
	m.transitionLocked(StateVerifying, "runner", "candidate_active_confirm_timer_started")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// OnLocalHealthResult records local healthcheck results and immediately triggers rollback (for upgrades)
// or safe candidate abort (for first-time deployments) when critical health checks fail.
func (m *DeploymentStateMachine) OnLocalHealthResult(ctx context.Context, healthy bool, critical bool) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()

	switch m.rp.State {
	case StateDeploying, StateVerifying, StatePublishing, StateMonitoring, StateAwaitingCommit:
		m.rp.LocalHealthy = healthy
		if !healthy && critical {
			m.mu.Unlock()
			return m.executeRollbackOrAbortLocked(ctx, "critical_local_health_failure")
		}
		err := writeRecoveryPointAtomic(m.statePath, m.rp)
		m.mu.Unlock()
		return err
	case StateCommitted, StateCompleted:
		// PRD 9.8.1: Once Committed/Completed, post-commit health failures follow ongoing maintenance
		// policy and must never trigger rollback of the committed job.
		m.rp.LocalHealthy = healthy
		m.rp.AuditTrail = append(m.rp.AuditTrail, AuditEntry{
			Timestamp: m.clock.Now().UTC(),
			FromState: m.rp.State,
			ToState:   m.rp.State,
			Actor:     "runner",
			Reason:    fmt.Sprintf("post_commit_health_reported_healthy_%t_critical_%t", healthy, critical),
		})
		err := writeRecoveryPointAtomic(m.statePath, m.rp)
		m.mu.Unlock()
		return err
	default:
		state := m.rp.State
		m.mu.Unlock()
		return fmt.Errorf("%w: OnLocalHealthResult not valid in state %s", ErrInvalidTransition, state)
	}
}

// BeginPublish transitions Verifying -> Publishing (auto mode) or Verifying -> AwaitingManualPublish (Patch export mode).
func (m *DeploymentStateMachine) BeginPublish() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateVerifying {
		return fmt.Errorf("%w: BeginPublish requires Verifying, got %s", ErrInvalidTransition, m.rp.State)
	}
	if !m.rp.LocalHealthy {
		return ErrLocalUnhealthy
	}
	now := m.clock.Now().UTC()
	if m.rp.ManualPublishMode {
		// Manual GitOps patch export does not trigger premature old-service rollback countdown;
		// instead it sets an independent candidate expiration window (PRD 9.8.1).
		m.rp.ConfirmDeadline = time.Time{}
		m.rp.ManualPublishDeadline = now.Add(m.rp.ManualPublishWindow)
		m.transitionLocked(StateAwaitingManualPublish, "manager", "manual_patch_exported")
	} else {
		m.transitionLocked(StatePublishing, "manager", "conditional_map_publish_started")
	}
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// OnPublishResult handles conditional ETag/If-Match Map publish outcomes in Publishing.
func (m *DeploymentStateMachine) OnPublishResult(ctx context.Context, published bool, pubErr error) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()

	if m.rp.State != StatePublishing {
		state := m.rp.State
		m.mu.Unlock()
		return fmt.Errorf("%w: OnPublishResult requires Publishing, got %s", ErrInvalidTransition, state)
	}

	if pubErr != nil || !published {
		if errors.Is(pubErr, ErrMapConflict412) {
			m.rp.RequiresReApproval = true
		}
		m.mu.Unlock()
		reason := "map_publish_failed"
		if errors.Is(pubErr, ErrMapConflict412) {
			reason = "map_publish_412_conflict_reapproval_required"
		}
		if rbErr := m.executeRollbackOrAbortLocked(ctx, reason); rbErr != nil {
			return rbErr
		}
		return pubErr
	}

	m.rp.MapPublished = true
	m.transitionLocked(StateMonitoring, "manager", "map_conditionally_published")
	err := writeRecoveryPointAtomic(m.statePath, m.rp)
	m.mu.Unlock()
	return err
}

// ConfirmManualPublish records admin confirmation of external Patch merge after verifying
// propagation on at least 2 authorized nodes, transitioning AwaitingManualPublish -> Monitoring.
func (m *DeploymentStateMachine) ConfirmManualPublish(propagatedNodes int) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateAwaitingManualPublish {
		return fmt.Errorf("%w: ConfirmManualPublish requires AwaitingManualPublish, got %s", ErrInvalidTransition, m.rp.State)
	}
	if propagatedNodes < 2 {
		return fmt.Errorf("%w: observed=%d", ErrInsufficientMapPropagation, propagatedNodes)
	}

	now := m.clock.Now().UTC()
	m.rp.MapPublished = true
	m.rp.ManualPublishDeadline = time.Time{}
	m.rp.ConfirmDeadline = now.Add(m.rp.ConfirmWindow)
	m.transitionLocked(StateMonitoring, "manager", "manual_patch_merged_and_propagated")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// OnMonitoringResult processes multi-node propagation and E2E relay verification in Monitoring.
func (m *DeploymentStateMachine) OnMonitoringResult(ctx context.Context, verified bool, verifiedNodes int) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()

	if m.rp.State != StateMonitoring {
		state := m.rp.State
		m.mu.Unlock()
		return fmt.Errorf("%w: OnMonitoringResult requires Monitoring, got %s", ErrInvalidTransition, state)
	}

	if !verified {
		m.mu.Unlock()
		return m.executeRollbackOrAbortLocked(ctx, "remote_monitoring_failed")
	}
	if verifiedNodes < 2 {
		m.mu.Unlock()
		return fmt.Errorf("%w: verified=%d", ErrInsufficientMapPropagation, verifiedNodes)
	}
	if !m.rp.LocalHealthy {
		m.mu.Unlock()
		return ErrLocalUnhealthy
	}

	m.transitionLocked(StateAwaitingCommit, "manager", "monitoring_verified_awaiting_commit")
	err := writeRecoveryPointAtomic(m.statePath, m.rp)
	m.mu.Unlock()
	return err
}

// Commit validates a Manager-signed CommitConfirmation (T80) and transitions AwaitingCommit -> Committed.
func (m *DeploymentStateMachine) Commit(ctx context.Context, conf CommitConfirmation) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()

	if conf.Nonce != "" {
		if _, used := m.consumedCommitNonces[conf.Nonce]; used {
			m.mu.Unlock()
			return fmt.Errorf("%w: commit nonce %q already consumed", ErrReplayDetected, conf.Nonce)
		}
	}
	if m.rp.State != StateAwaitingCommit {
		state := m.rp.State
		m.mu.Unlock()
		return fmt.Errorf("%w: Commit requires AwaitingCommit, got %s", ErrInvalidTransition, state)
	}
	if conf.IsHeartbeat {
		m.mu.Unlock()
		return ErrHeartbeatNotAllowed
	}
	if conf.Issuer == ApproverServer || (conf.Issuer != ApproverManagerHTTPS && conf.Issuer != ApproverManagerCLI) {
		m.mu.Unlock()
		return fmt.Errorf("%w: issuer %q cannot commit", ErrUnauthorizedApprover, conf.Issuer)
	}
	if m.verifier == nil {
		m.mu.Unlock()
		return fmt.Errorf("%w: no CommitVerifier configured", ErrInvalidSignature)
	}

	now := m.clock.Now().UTC()
	if err := m.verifier.Verify(conf, now); err != nil {
		m.mu.Unlock()
		return err
	}
	if conf.JobID != m.rp.JobID || conf.ResourceID != m.rp.ResourceID || conf.TargetVersion != m.rp.TargetVersion {
		m.mu.Unlock()
		return ErrConfirmationMismatch
	}
	if conf.PlanDigest != m.rp.PlanDigest {
		m.mu.Unlock()
		return ErrPlanDigestMismatch
	}
	if conf.Nonce == "" {
		m.mu.Unlock()
		return fmt.Errorf("%w: empty commit nonce", ErrInvalidConfig)
	}

	// PRD 9.8.1: An overdue confirmation must never prevent T80 auto-rollback.
	if !m.rp.ConfirmDeadline.IsZero() && !now.Before(m.rp.ConfirmDeadline) {
		m.mu.Unlock()
		if rbErr := m.executeRollbackOrAbortLocked(ctx, "confirm_deadline_exceeded_on_late_commit"); rbErr != nil {
			return fmt.Errorf("%w: %v", ErrCommitDeadlineExceeded, rbErr)
		}
		return ErrCommitDeadlineExceeded
	}

	m.consumedCommitNonces[conf.Nonce] = struct{}{}
	m.rp.ConsumedCommitNonces = append(m.rp.ConsumedCommitNonces, conf.Nonce)
	m.rp.ConfirmDeadline = time.Time{}
	m.transitionLocked(StateCommitted, string(conf.Issuer), "manager_commit_confirmed")
	err := writeRecoveryPointAtomic(m.statePath, m.rp)
	m.mu.Unlock()
	return err
}

// Complete disarms recovery timers cleanly and transitions Committed -> Completed.
func (m *DeploymentStateMachine) Complete() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rp.State != StateCommitted {
		return fmt.Errorf("%w: Complete requires Committed, got %s", ErrInvalidTransition, m.rp.State)
	}
	m.transitionLocked(StateCompleted, "manager", "deployment_completed")
	return writeRecoveryPointAtomic(m.statePath, m.rp)
}

// Tick evaluates Dead Man's Switch deadlines using the injected Clock.
// When past ConfirmDeadline in Monitoring/AwaitingCommit (or active pre-commit verification),
// it automatically triggers rollback EVEN IF local healthcheck is green (T80, AT21).
func (m *DeploymentStateMachine) Tick(ctx context.Context) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()

	now := m.clock.Now().UTC()
	switch m.rp.State {
	case StateAwaitingManualPublish:
		if !m.rp.ManualPublishDeadline.IsZero() && !now.Before(m.rp.ManualPublishDeadline) {
			// PRD 9.8.1 / AT32: Manual patch expiration aborts candidate for re-approval without
			// rolling back untouched existing service or blindly deleting possibly merged resources.
			m.rp.CandidateAborted = true
			m.rp.CandidateCleaned = false
			m.rp.ExistingServiceUntouched = true
			m.rp.RollbackTriggered = false
			m.rp.RequiresReApproval = true
			m.rp.RollbackReason = "manual_publish_timeout"
			m.transitionLocked(StateCancelled, "runner", "manual_publish_timeout_candidate_aborted")
			err := writeRecoveryPointAtomic(m.statePath, m.rp)
			m.mu.Unlock()
			return err
		}
		m.mu.Unlock()
		return nil

	case StateDeploying, StateVerifying, StatePublishing, StateMonitoring, StateAwaitingCommit:
		if !m.rp.ConfirmDeadline.IsZero() && !now.Before(m.rp.ConfirmDeadline) {
			m.mu.Unlock()
			return m.executeRollbackOrAbortLocked(ctx, "confirm_deadline_exceeded")
		}
		m.mu.Unlock()
		return nil

	case StateRollingBack:
		// Resume interrupted rollback recovered from disk.
		reason := nonEmptyReason(m.rp.RollbackReason, "resumed_rollback_after_restart")
		m.mu.Unlock()
		return m.executeRollbackOrAbortLocked(ctx, reason)

	default:
		m.mu.Unlock()
		return nil
	}
}

// executeRollbackOrAbortLocked executes T80 compensation while holding m.opMu (and NOT holding m.mu across callbacks).
func (m *DeploymentStateMachine) executeRollbackOrAbortLocked(ctx context.Context, reason string) error {
	m.mu.Lock()
	state := m.rp.State
	if state.IsTerminal() {
		m.mu.Unlock()
		return nil
	}
	isUpgrade := m.rp.IsUpgrade
	mapPublished := m.rp.MapPublished
	m.rp.RollbackReason = reason
	m.rp.ConfirmDeadline = time.Time{}

	// First-time deployment prior to Map publication: safe abort without fabricating a previous version (AT32).
	if !mapPublished && !isUpgrade {
		rpSnapshot := m.copyRecoveryPointLocked()
		m.mu.Unlock()

		var abortErr error
		if m.candidateAbortFunc != nil {
			abortErr = m.candidateAbortFunc(ctx, rpSnapshot)
		}

		m.mu.Lock()
		m.rp.CandidateAborted = true
		m.rp.CandidateCleaned = abortErr == nil
		m.rp.RollbackTriggered = false
		m.rp.PreviousVersion = ""
		m.rp.PreviousConfigDigest = ""
		m.transitionLocked(StateFailed, "runner", reason+"_first_deploy_aborted")
		saveErr := writeRecoveryPointAtomic(m.statePath, m.rp)
		m.mu.Unlock()
		if saveErr != nil {
			return saveErr
		}
		return abortErr
	}

	if m.rp.State != StateRollingBack {
		m.transitionLocked(StateRollingBack, "runner", reason)
	}
	if err := writeRecoveryPointAtomic(m.statePath, m.rp); err != nil {
		m.mu.Unlock()
		return err
	}
	rpSnapshot := m.copyRecoveryPointLocked()
	m.mu.Unlock()

	// Step 1: If Map was published, attempt conditional control-plane Map rollback first.
	if mapPublished {
		var mapErr error
		if m.mapRollbackFunc != nil {
			mapErr = m.mapRollbackFunc(ctx, rpSnapshot)
		} else {
			mapErr = ErrControlPlaneUnreachable
		}
		if mapErr != nil {
			m.mu.Lock()
			m.rp.RollbackTriggered = true
			m.rp.LocalServiceIntact = true
			m.rp.CandidateCleaned = false
			m.rp.ManualCompensationSteps = buildManualCompensationSteps(m.rp, mapErr)
			m.transitionLocked(StateRollbackPending, "runner", reason+"_map_rollback_failed_service_kept_intact")
			saveErr := writeRecoveryPointAtomic(m.statePath, m.rp)
			m.mu.Unlock()
			return saveErr
		}
	}

	// Step 2: Revert local service (for upgrades) or clean candidate (for first-deploy after Map rollback).
	if isUpgrade {
		var localErr error
		if m.localRollbackFunc != nil {
			localErr = m.localRollbackFunc(ctx, rpSnapshot)
		}
		m.mu.Lock()
		m.rp.RollbackTriggered = true
		if localErr != nil {
			m.rp.LocalServiceIntact = false
			m.transitionLocked(StateFailed, "runner", reason+"_local_rollback_failed")
			saveErr := writeRecoveryPointAtomic(m.statePath, m.rp)
			m.mu.Unlock()
			if saveErr != nil {
				return saveErr
			}
			return localErr
		}
		m.rp.LocalServiceIntact = true
		m.transitionLocked(StateRolledBack, "runner", reason+"_restored_previous_version")
		saveErr := writeRecoveryPointAtomic(m.statePath, m.rp)
		m.mu.Unlock()
		return saveErr
	}

	// First-time deployment where Map WAS published and Map rollback succeeded: clean candidate without fake old version.
	var abortErr error
	if m.candidateAbortFunc != nil {
		abortErr = m.candidateAbortFunc(ctx, rpSnapshot)
	}
	m.mu.Lock()
	m.rp.RollbackTriggered = true
	m.rp.CandidateAborted = true
	m.rp.CandidateCleaned = abortErr == nil
	m.rp.PreviousVersion = ""
	m.rp.PreviousConfigDigest = ""
	m.transitionLocked(StateRolledBack, "runner", reason+"_map_rolled_back_candidate_cleaned")
	saveErr := writeRecoveryPointAtomic(m.statePath, m.rp)
	m.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	return abortErr
}

func (m *DeploymentStateMachine) copyRecoveryPointLocked() RecoveryPoint {
	cp := m.rp
	cp.Spec = cp.Spec.Sanitized()
	cp.ConsumedApprovalNonces = append([]string(nil), m.rp.ConsumedApprovalNonces...)
	cp.ConsumedCommitNonces = append([]string(nil), m.rp.ConsumedCommitNonces...)
	cp.ManualCompensationSteps = append([]CompensationStep(nil), m.rp.ManualCompensationSteps...)
	cp.StateHistory = append([]JobState(nil), m.rp.StateHistory...)
	cp.AuditTrail = append([]AuditEntry(nil), m.rp.AuditTrail...)
	return cp
}

func (m *DeploymentStateMachine) transitionLocked(next JobState, actor, reason string) {
	now := m.clock.Now().UTC()
	prev := m.rp.State
	m.rp.State = next
	m.rp.UpdatedAt = now
	m.rp.StateHistory = append(m.rp.StateHistory, next)
	m.rp.AuditTrail = append(m.rp.AuditTrail, AuditEntry{
		Timestamp: now,
		FromState: prev,
		ToState:   next,
		Actor:     actor,
		Reason:    RedactSecrets(reason),
	})
}

func buildManualCompensationSteps(rp RecoveryPoint, mapErr error) []CompensationStep {
	errKind := "control_plane_unreachable"
	if errors.Is(mapErr, ErrMapConflict412) {
		errKind = "http_412_etag_conflict"
	}
	regionID := rp.Spec.RegionID
	return []CompensationStep{
		{
			Order:       1,
			Action:      "fetch_latest_policy_etag",
			Target:      fmt.Sprintf("tailnet_policy/derpMap/regions/%d", regionID),
			Detail:      fmt.Sprintf("Map rollback blocked (%s); fetch latest HuJSON policy and ETag without overwriting concurrent admin changes.", errKind),
			CommandHint: "observer-derp-manager policy get --with-etag",
		},
		{
			Order:       2,
			Action:      "conditional_revert_managed_region",
			Target:      fmt.Sprintf("region:%d (%s)", regionID, rp.Spec.Hostname),
			Detail:      "Remove or revert only the managed region entry while preserving HuJSON comments and unmanaged regions, then submit with If-Match.",
			CommandHint: fmt.Sprintf("observer-derp-manager map rollback --job=%s --region=%d --if-match=<latest-etag>", rp.JobID, regionID),
		},
		{
			Order:       3,
			Action:      "verify_map_propagation",
			Target:      rp.ResourceID,
			Detail:      "Confirm at least 2 authorized tailnet nodes no longer route via the reverted candidate before stopping the local derper service.",
			CommandHint: fmt.Sprintf("observer-derp-manager map verify --region=%d --absent", regionID),
		},
		{
			Order:       4,
			Action:      "reconcile_local_derper",
			Target:      rp.ResourceID,
			Detail:      "Keep local running derper intact until Map compensation succeeds; then restore previous version or cleanly remove candidate.",
			CommandHint: fmt.Sprintf("observer-derp-manager runner reconcile --job=%s --resource=%s", rp.JobID, rp.ResourceID),
		},
	}
}

func writeRecoveryPointAtomic(statePath string, rp RecoveryPoint) error {
	rp.Spec = rp.Spec.Sanitized()
	data, err := json.MarshalIndent(rp, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal recovery point: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(statePath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("ensure state directory %s: %w", dir, err)
	}

	tmpFile, err := os.CreateTemp(dir, ".recovery-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp recovery file: %w", err)
	}
	tmpPath := tmpFile.Name()

	cleanup := func(cause error) error {
		if closeErr := tmpFile.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			cause = fmt.Errorf("%w (close temp: %v)", cause, closeErr)
		}
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			cause = fmt.Errorf("%w (remove temp: %v)", cause, rmErr)
		}
		return cause
	}

	if _, err := tmpFile.Write(data); err != nil {
		return cleanup(fmt.Errorf("write temp recovery file: %w", err))
	}
	if err := tmpFile.Sync(); err != nil {
		return cleanup(fmt.Errorf("sync temp recovery file: %w", err))
	}
	if err := tmpFile.Close(); err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("close temp recovery file: %w (remove temp: %v)", err, rmErr)
		}
		return fmt.Errorf("close temp recovery file: %w", err)
	}
	if err := os.Rename(tmpPath, statePath); err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("rename recovery file: %w (remove temp: %v)", err, rmErr)
		}
		return fmt.Errorf("rename recovery file: %w", err)
	}
	return nil
}

func nonEmptyReason(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return RedactSecrets(s)
}
