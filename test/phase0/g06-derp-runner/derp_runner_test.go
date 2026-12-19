package g06derprunner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	testPinnedRevision = "495fc46e0376ace00c2c941cafd9d43a7be01e73"
	testTargetVersion  = "v1.106.4-495fc46e"
	testPrevVersion    = "v1.106.3-11223344"
	testPrevCfgDigest  = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testArtifactSHA256 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testPinnedImage    = "ghcr.io/molicherry/tailnet-observer-derper@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type fakeClock = protocol.FakeClock

func TestLinuxManagedPathsIndependentOfHost(t *testing.T) {
	root, err := validateManagedRoot("/srv/observer/")
	if err != nil || root != "/srv/observer" || !isWithinRoot(root, "/srv/observer/certs") {
		t.Fatalf("Linux target root was not preserved: %q, %v", root, err)
	}
	for _, target := range []string{"/srv/observer-other/key", "/srv/Observer/key", "/srv/observer/../private", "C:/srv/observer", "relative"} {
		if isWithinRoot(root, target) {
			t.Errorf("accepted path outside managed root: %q", target)
		}
	}
}

func newFakeClock(start time.Time) *fakeClock {
	return protocol.NewFakeClock(start.UTC())
}

func validTestSpec() DERPDeploymentSpec {
	return DERPDeploymentSpec{
		RegionID:                900,
		RegionCode:              "custom-tyo",
		RegionName:              "Custom Tokyo DERP",
		Hostname:                "derp-tyo.example.com",
		DERPPort:                8443,
		STUNPort:                3478,
		CertMode:                CertModeManual,
		CertDir:                 "/var/lib/tailnet-observer-derp/certs/region-900",
		ACMEProvider:            "cloudflare-dns-01",
		ManagedRoot:             DefaultManagedRoot,
		BehindCloudflareTunnel:  false,
		BehindHTTPProxy:         false,
		OmitDefaultRegions:      false,
		VerifyClients:           true,
		DerperRevision:          testPinnedRevision,
		LocalTailscaledRevision: testPinnedRevision,
		TailscaledSocketPath:    "/var/lib/tailnet-observer-derp/verifier/tailscaled.sock",
		TargetVersion:           testTargetVersion,
	}
}

func newTestVerifier(t *testing.T) *HMACCommitVerifier {
	t.Helper()
	v, err := NewHMACCommitVerifier([]byte("synthetic-manager-only-hmac-key-01"))
	if err != nil {
		t.Fatalf("NewHMACCommitVerifier failed: %v", err)
	}
	return v
}

func makeApprovalToken(sm *DeploymentStateMachine, clk Clock, approver ApproverRole, channel ApprovalChannel, nonce string) ApprovalToken {
	rp := sm.RecoveryPoint()
	now := clk.Now().UTC()
	return ApprovalToken{
		JobID:         rp.JobID,
		PlanDigest:    rp.PlanDigest,
		ResourceID:    rp.ResourceID,
		TargetVersion: rp.TargetVersion,
		Approver:      approver,
		Channel:       channel,
		ActorID:       "admin-example",
		Nonce:         nonce,
		IssuedAt:      now,
		ExpiresAt:     now.Add(10 * time.Minute),
	}
}

func makeSignedCommitConfirmation(t *testing.T, v *HMACCommitVerifier, sm *DeploymentStateMachine, clk Clock, issuer ApproverRole, nonce string, heartbeat bool) CommitConfirmation {
	t.Helper()
	rp := sm.RecoveryPoint()
	now := clk.Now().UTC()
	conf := CommitConfirmation{
		JobID:         rp.JobID,
		PlanDigest:    rp.PlanDigest,
		ResourceID:    rp.ResourceID,
		TargetVersion: rp.TargetVersion,
		Nonce:         nonce,
		IssuedAt:      now,
		ExpiresAt:     now.Add(2 * time.Minute),
		Issuer:        issuer,
		IsHeartbeat:   heartbeat,
	}
	signed, err := v.Sign(conf)
	if err != nil {
		t.Fatalf("sign confirmation: %v", err)
	}
	return signed
}

func advanceToAwaitingCommit(t *testing.T, sm *DeploymentStateMachine, clk *fakeClock, v *HMACCommitVerifier, manualPublish bool) {
	t.Helper()
	ctx := context.Background()
	if err := sm.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan: %v", err)
	}
	if err := sm.SubmitForApproval(); err != nil {
		t.Fatalf("SubmitForApproval: %v", err)
	}
	if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerHTTPS, ChannelTailnetHTTPS, "approve-"+sm.RecoveryPoint().JobID)); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := sm.StartDeployment(); err != nil {
		t.Fatalf("StartDeployment: %v", err)
	}
	if err := sm.StartVerification(); err != nil {
		t.Fatalf("StartVerification: %v", err)
	}
	if err := sm.OnLocalHealthResult(ctx, true, false); err != nil {
		t.Fatalf("OnLocalHealthResult: %v", err)
	}
	if err := sm.BeginPublish(); err != nil {
		t.Fatalf("BeginPublish: %v", err)
	}
	if manualPublish {
		if err := sm.ConfirmManualPublish(2); err != nil {
			t.Fatalf("ConfirmManualPublish: %v", err)
		}
	} else {
		if err := sm.OnPublishResult(ctx, true, nil); err != nil {
			t.Fatalf("OnPublishResult: %v", err)
		}
	}
	if err := sm.OnMonitoringResult(ctx, true, 2); err != nil {
		t.Fatalf("OnMonitoringResult: %v", err)
	}
}

func TestAll17StatesReachableAndValid(t *testing.T) {
	expected17 := []JobState{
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

	gotAll := AllJobStates()
	if len(gotAll) != 17 {
		t.Fatalf("expected 17 states from AllJobStates(), got %d", len(gotAll))
	}
	for _, st := range expected17 {
		if !st.IsValid() {
			t.Fatalf("state %q should be valid", st)
		}
	}
	if JobState("UnknownState").IsValid() {
		t.Fatalf("unexpected valid state for UnknownState")
	}

	visited := make(map[JobState]bool)
	recordHistory := func(sm *DeploymentStateMachine) {
		for _, st := range sm.RecoveryPoint().StateHistory {
			visited[st] = true
		}
	}

	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC))
	verifier := newTestVerifier(t)

	// 1. Auto-publish happy path -> Completed.
	sm1, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-happy-auto",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       verifier,
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine sm1: %v", err)
	}
	advanceToAwaitingCommit(t, sm1, clk, verifier, false)
	conf := makeSignedCommitConfirmation(t, verifier, sm1, clk, ApproverManagerHTTPS, "commit-1", false)
	if err := sm1.Commit(ctx, conf); err != nil {
		t.Fatalf("Commit sm1: %v", err)
	}
	if err := sm1.Complete(); err != nil {
		t.Fatalf("Complete sm1: %v", err)
	}
	recordHistory(sm1)

	// 2. Manual publish happy path -> visits AwaitingManualPublish.
	sm2, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-happy-manual",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		ManualPublishMode:    true,
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       verifier,
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine sm2: %v", err)
	}
	advanceToAwaitingCommit(t, sm2, clk, verifier, true)
	recordHistory(sm2)

	// 3. Cancelled path.
	sm3, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-cancel",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       verifier,
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine sm3: %v", err)
	}
	if err := sm3.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan sm3: %v", err)
	}
	if err := sm3.SubmitForApproval(); err != nil {
		t.Fatalf("SubmitForApproval sm3: %v", err)
	}
	if err := sm3.RejectOrCancel("rejected by operator"); err != nil {
		t.Fatalf("RejectOrCancel sm3: %v", err)
	}
	recordHistory(sm3)

	// 4. RollingBack -> RolledBack path.
	sm4, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-rollback",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       verifier,
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine sm4: %v", err)
	}
	if err := sm4.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan sm4: %v", err)
	}
	if err := sm4.SubmitForApproval(); err != nil {
		t.Fatalf("SubmitForApproval sm4: %v", err)
	}
	if err := sm4.Approve(makeApprovalToken(sm4, clk, ApproverManagerCLI, ChannelLocalCLI, "approve-sm4")); err != nil {
		t.Fatalf("Approve sm4: %v", err)
	}
	if err := sm4.StartDeployment(); err != nil {
		t.Fatalf("StartDeployment sm4: %v", err)
	}
	if err := sm4.StartVerification(); err != nil {
		t.Fatalf("StartVerification sm4: %v", err)
	}
	if err := sm4.OnLocalHealthResult(ctx, false, true); err != nil {
		t.Fatalf("OnLocalHealthResult sm4: %v", err)
	}
	recordHistory(sm4)

	// 5. RollbackPending path.
	sm5, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-rb-pending",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       verifier,
		MapRollbackFunc: func(context.Context, RecoveryPoint) error {
			return ErrControlPlaneUnreachable
		},
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine sm5: %v", err)
	}
	advanceToAwaitingCommit(t, sm5, clk, verifier, false)
	clk.Advance(DefaultConfirmWindow)
	if err := sm5.Tick(ctx); err != nil {
		t.Fatalf("Tick sm5: %v", err)
	}
	recordHistory(sm5)

	// 6. Failed path (first-time deploy safe abort).
	sm6, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:          "job-first-fail",
		ResourceID:     "derp-900",
		IsUpgrade:      false,
		Spec:           validTestSpec(),
		StateDir:       t.TempDir(),
		Clock:          clk,
		CommitVerifier: verifier,
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine sm6: %v", err)
	}
	if err := sm6.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan sm6: %v", err)
	}
	if err := sm6.SubmitForApproval(); err != nil {
		t.Fatalf("SubmitForApproval sm6: %v", err)
	}
	if err := sm6.Approve(makeApprovalToken(sm6, clk, ApproverManagerCLI, ChannelLocalCLI, "approve-sm6")); err != nil {
		t.Fatalf("Approve sm6: %v", err)
	}
	if err := sm6.StartDeployment(); err != nil {
		t.Fatalf("StartDeployment sm6: %v", err)
	}
	if err := sm6.StartVerification(); err != nil {
		t.Fatalf("StartVerification sm6: %v", err)
	}
	if err := sm6.OnLocalHealthResult(ctx, false, true); err != nil {
		t.Fatalf("OnLocalHealthResult sm6: %v", err)
	}
	recordHistory(sm6)

	for _, st := range expected17 {
		if !visited[st] {
			t.Errorf("state %q was not visited across lifecycle paths", st)
		}
	}
}

func TestApprovalActorChannelTamperAndReplay(t *testing.T) {
	baseTime := time.Date(2026, 12, 10, 5, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		setup   func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken)
		wantErr error
	}{
		{
			name: "reject server role over tailnet https",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-srv-https", clk)
				tok := makeApprovalToken(sm, clk, ApproverServer, ChannelTailnetHTTPS, "n-1")
				return sm, tok
			},
			wantErr: ErrUnauthorizedApprover,
		},
		{
			name: "reject server role over local cli",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-srv-cli", clk)
				tok := makeApprovalToken(sm, clk, ApproverServer, ChannelLocalCLI, "n-2")
				return sm, tok
			},
			wantErr: ErrUnauthorizedApprover,
		},
		{
			name: "reject plaintext tailnet http channel",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-http", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerHTTPS, ChannelTailnetHTTP, "n-3")
				return sm, tok
			},
			wantErr: ErrInsecureApprovalChannel,
		},
		{
			name: "reject public tunnel approval channel",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-tunnel", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerHTTPS, ChannelPublicTunnel, "n-4")
				return sm, tok
			},
			wantErr: ErrInsecureApprovalChannel,
		},
		{
			name: "reject mismatched role and channel",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-mismatch", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelTailnetHTTPS, "n-5")
				return sm, tok
			},
			wantErr: ErrInsecureApprovalChannel,
		},
		{
			name: "reject expired approval token",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-expired", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-6")
				tok.ExpiresAt = clk.Now().Add(-1 * time.Second)
				return sm, tok
			},
			wantErr: ErrTokenExpired,
		},
		{
			name: "reject tampered plan digest",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-tamper", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerHTTPS, ChannelTailnetHTTPS, "n-7")
				tok.PlanDigest = strings.Repeat("f", 64)
				return sm, tok
			},
			wantErr: ErrPlanDigestMismatch,
		},
		{
			name: "accept valid manager https approval",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-ok-https", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerHTTPS, ChannelTailnetHTTPS, "n-8")
				return sm, tok
			},
			wantErr: nil,
		},
		{
			name: "accept valid manager cli approval",
			setup: func(t *testing.T, clk *fakeClock) (*DeploymentStateMachine, ApprovalToken) {
				sm := newValidatedAwaitingApprovalSM(t, "job-ok-cli", clk)
				tok := makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-9")
				return sm, tok
			},
			wantErr: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clk := newFakeClock(baseTime)
			sm, tok := tc.setup(t, clk)
			err := sm.Approve(tok)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Approve() error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && sm.State() != StateApproved {
				t.Fatalf("expected StateApproved, got %s", sm.State())
			}
			if tc.wantErr != nil && sm.State() != StateAwaitingApproval {
				t.Fatalf("expected state to remain AwaitingApproval, got %s", sm.State())
			}
		})
	}

	t.Run("modifying plan after approval invalidates and rejects with ErrPlanDigestMismatch", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		sm := newValidatedAwaitingApprovalSM(t, "job-modify-after-approve", clk)
		origTok := makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "nonce-orig")
		if err := sm.Approve(origTok); err != nil {
			t.Fatalf("initial Approve failed: %v", err)
		}

		modified := validTestSpec()
		modified.DERPPort = 9443
		err := sm.ModifyPlan(modified)
		if !errors.Is(err, ErrPlanDigestMismatch) {
			t.Fatalf("ModifyPlan after approval error = %v, want ErrPlanDigestMismatch", err)
		}
		if sm.State() != StateDraft {
			t.Fatalf("expected state reset to Draft after plan tamper, got %s", sm.State())
		}

		// Attempting to start deployment directly without re-approval MUST fail with ErrPlanDigestMismatch.
		if err := sm.StartDeployment(); !errors.Is(err, ErrPlanDigestMismatch) {
			t.Fatalf("StartDeployment after plan modification error = %v, want ErrPlanDigestMismatch", err)
		}

		// Re-validate and re-submit: reusing old approval token MUST fail with ErrPlanDigestMismatch (and replay if same nonce).
		if err := sm.ValidatePlan(); err != nil {
			t.Fatalf("re-ValidatePlan: %v", err)
		}
		if err := sm.SubmitForApproval(); err != nil {
			t.Fatalf("re-SubmitForApproval: %v", err)
		}
		if err := sm.Approve(origTok); !errors.Is(err, ErrReplayDetected) {
			t.Fatalf("reusing consumed nonce error = %v, want ErrReplayDetected", err)
		}
		staleDigestNewNonce := origTok
		staleDigestNewNonce.Nonce = "nonce-fresh-stale-digest"
		if err := sm.Approve(staleDigestNewNonce); !errors.Is(err, ErrPlanDigestMismatch) {
			t.Fatalf("approving modified plan with old digest error = %v, want ErrPlanDigestMismatch", err)
		}

		// Re-approving with new digest and fresh nonce succeeds.
		freshTok := makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "nonce-new-digest")
		if err := sm.Approve(freshTok); err != nil {
			t.Fatalf("fresh Approve failed: %v", err)
		}
		if err := sm.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment after re-approval failed: %v", err)
		}
	})
}

func newValidatedAwaitingApprovalSM(t *testing.T, jobID string, clk Clock) *DeploymentStateMachine {
	t.Helper()
	sm, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                jobID,
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       newTestVerifier(t),
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine(%s): %v", jobID, err)
	}
	if err := sm.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan: %v", err)
	}
	if err := sm.SubmitForApproval(); err != nil {
		t.Fatalf("SubmitForApproval: %v", err)
	}
	return sm
}

func TestCommitConfirmationValidation(t *testing.T) {
	ctx := context.Background()
	baseTime := time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)
	verifier := newTestVerifier(t)
	wrongVerifier, err := NewHMACCommitVerifier([]byte("forged-unauthorized-secret-key-99"))
	if err != nil {
		t.Fatalf("NewHMACCommitVerifier: %v", err)
	}

	t.Run("reject invalid commit confirmations", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-commit-rejects",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			StateDir:             t.TempDir(),
			Clock:                clk,
			CommitVerifier:       verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		advanceToAwaitingCommit(t, sm, clk, verifier, false)

		cases := []struct {
			name    string
			build   func() CommitConfirmation
			wantErr error
		}{
			{
				name: "reject heartbeat",
				build: func() CommitConfirmation {
					return makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-hb", true)
				},
				wantErr: ErrHeartbeatNotAllowed,
			},
			{
				name: "reject server issuer",
				build: func() CommitConfirmation {
					return makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverServer, "c-srv", false)
				},
				wantErr: ErrUnauthorizedApprover,
			},
			{
				name: "reject forged signature",
				build: func() CommitConfirmation {
					return makeSignedCommitConfirmation(t, wrongVerifier, sm, clk, ApproverManagerHTTPS, "c-forge", false)
				},
				wantErr: ErrInvalidSignature,
			},
			{
				name: "reject mismatched job_id",
				build: func() CommitConfirmation {
					c := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-job", false)
					c.JobID = "other-job"
					signed, sErr := verifier.Sign(c)
					if sErr != nil {
						t.Fatalf("sign: %v", sErr)
					}
					return signed
				},
				wantErr: ErrConfirmationMismatch,
			},
			{
				name: "reject mismatched resource_id",
				build: func() CommitConfirmation {
					c := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-res", false)
					c.ResourceID = "derp-999"
					signed, sErr := verifier.Sign(c)
					if sErr != nil {
						t.Fatalf("sign: %v", sErr)
					}
					return signed
				},
				wantErr: ErrConfirmationMismatch,
			},
			{
				name: "reject mismatched target_version",
				build: func() CommitConfirmation {
					c := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-ver", false)
					c.TargetVersion = "v9.9.9"
					signed, sErr := verifier.Sign(c)
					if sErr != nil {
						t.Fatalf("sign: %v", sErr)
					}
					return signed
				},
				wantErr: ErrConfirmationMismatch,
			},
			{
				name: "reject mismatched plan_digest",
				build: func() CommitConfirmation {
					c := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-dig", false)
					c.PlanDigest = strings.Repeat("e", 64)
					signed, sErr := verifier.Sign(c)
					if sErr != nil {
						t.Fatalf("sign: %v", sErr)
					}
					return signed
				},
				wantErr: ErrPlanDigestMismatch,
			},
			{
				name: "reject expired confirmation",
				build: func() CommitConfirmation {
					c := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-exp", false)
					c.ExpiresAt = clk.Now().Add(-1 * time.Second)
					signed, sErr := verifier.Sign(c)
					if sErr != nil {
						t.Fatalf("sign: %v", sErr)
					}
					return signed
				},
				wantErr: ErrTokenExpired,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := sm.Commit(ctx, tc.build())
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Commit error = %v, want %v", err, tc.wantErr)
				}
				if sm.State() != StateAwaitingCommit {
					t.Fatalf("state changed unexpectedly to %s", sm.State())
				}
			})
		}

		// Valid confirmation commits cleanly, and replay is rejected even after disk reload.
		validConf := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerCLI, "c-valid", false)
		if err := sm.Commit(ctx, validConf); err != nil {
			t.Fatalf("valid Commit failed: %v", err)
		}
		if sm.State() != StateCommitted {
			t.Fatalf("expected Committed, got %s", sm.State())
		}
		if err := sm.Commit(ctx, validConf); !errors.Is(err, ErrReplayDetected) {
			t.Fatalf("replay Commit error = %v, want ErrReplayDetected", err)
		}

		// Post-commit health failure must NOT roll back committed job (PRD 9.8.1).
		if err := sm.OnLocalHealthResult(ctx, false, true); err != nil {
			t.Fatalf("post-commit OnLocalHealthResult failed: %v", err)
		}
		if sm.State() != StateCommitted {
			t.Fatalf("post-commit health failure wrongly triggered state change to %s", sm.State())
		}

		// Crash recovery after commit must remain Committed and still reject replayed nonce.
		clk.Advance(2 * time.Hour)
		recovered, err := RecoverFromDisk(sm.StatePath(), clk, verifier)
		if err != nil {
			t.Fatalf("RecoverFromDisk after commit: %v", err)
		}
		if recovered.State() != StateCommitted {
			t.Fatalf("expected Committed after restart, got %s", recovered.State())
		}
		if err := recovered.Commit(ctx, validConf); !errors.Is(err, ErrReplayDetected) {
			t.Fatalf("replay after restart error = %v, want ErrReplayDetected", err)
		}
	})

	t.Run("late confirmation past ConfirmDeadline triggers rollback", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		localRestored := false
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-late-commit",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			StateDir:             t.TempDir(),
			Clock:                clk,
			CommitVerifier:       verifier,
			MapRollbackFunc:      func(context.Context, RecoveryPoint) error { return nil },
			LocalRollbackFunc: func(_ context.Context, rp RecoveryPoint) error {
				localRestored = rp.PreviousVersion == testPrevVersion
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		advanceToAwaitingCommit(t, sm, clk, verifier, false)

		lateConf := makeSignedCommitConfirmation(t, verifier, sm, clk, ApproverManagerHTTPS, "c-late", false)
		lateConf.ExpiresAt = clk.Now().Add(10 * time.Minute)
		signedLate, err := verifier.Sign(lateConf)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}

		clk.Advance(DefaultConfirmWindow)
		err = sm.Commit(ctx, signedLate)
		if !errors.Is(err, ErrCommitDeadlineExceeded) {
			t.Fatalf("late Commit error = %v, want ErrCommitDeadlineExceeded", err)
		}
		if sm.State() != StateRolledBack || !localRestored {
			t.Fatalf("expected RolledBack with previous version restored, got state=%s restored=%t", sm.State(), localRestored)
		}
	})
}

func TestCriticalLocalHealthFailureImmediateRollback(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC))
	var restoredVersion, restoredDigest string

	sm, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-critical-health",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       newTestVerifier(t),
		LocalRollbackFunc: func(_ context.Context, rp RecoveryPoint) error {
			restoredVersion = rp.PreviousVersion
			restoredDigest = rp.PreviousConfigDigest
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine: %v", err)
	}

	if err := sm.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan: %v", err)
	}
	if err := sm.SubmitForApproval(); err != nil {
		t.Fatalf("SubmitForApproval: %v", err)
	}
	if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-crit")); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := sm.StartDeployment(); err != nil {
		t.Fatalf("StartDeployment: %v", err)
	}
	if err := sm.StartVerification(); err != nil {
		t.Fatalf("StartVerification: %v", err)
	}

	// Only 10s elapsed (well before 5m ConfirmDeadline); critical failure must roll back immediately.
	clk.Advance(10 * time.Second)
	if err := sm.OnLocalHealthResult(ctx, false, true); err != nil {
		t.Fatalf("OnLocalHealthResult: %v", err)
	}

	if sm.State() != StateRolledBack {
		t.Fatalf("expected immediate StateRolledBack, got %s", sm.State())
	}
	if restoredVersion != testPrevVersion || restoredDigest != testPrevCfgDigest {
		t.Fatalf("restored version/digest mismatch: got %q/%q", restoredVersion, restoredDigest)
	}
	rp := sm.RecoveryPoint()
	if !containsSequence(rp.StateHistory, StateVerifying, StateRollingBack, StateRolledBack) {
		t.Fatalf("expected Verifying -> RollingBack -> RolledBack in history, got %v", rp.StateHistory)
	}
}

func TestT80DeadMansSwitchTimeoutDespiteGreenHealth(t *testing.T) {
	ctx := context.Background()
	for _, stopStage := range []JobState{StateMonitoring, StateAwaitingCommit} {
		t.Run("timeout_in_"+string(stopStage), func(t *testing.T) {
			clk := newFakeClock(time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC))
			verifier := newTestVerifier(t)
			mapRolledBack := false
			localRestored := false

			sm, err := NewDeploymentStateMachine(StateMachineConfig{
				JobID:                "job-dms-" + string(stopStage),
				ResourceID:           "derp-900",
				IsUpgrade:            true,
				PreviousVersion:      testPrevVersion,
				PreviousConfigDigest: testPrevCfgDigest,
				Spec:                 validTestSpec(),
				StateDir:             t.TempDir(),
				Clock:                clk,
				CommitVerifier:       verifier,
				MapRollbackFunc: func(context.Context, RecoveryPoint) error {
					mapRolledBack = true
					return nil
				},
				LocalRollbackFunc: func(_ context.Context, rp RecoveryPoint) error {
					localRestored = rp.PreviousVersion == testPrevVersion
					return nil
				},
			})
			if err != nil {
				t.Fatalf("NewDeploymentStateMachine: %v", err)
			}

			if err := sm.ValidatePlan(); err != nil {
				t.Fatalf("ValidatePlan: %v", err)
			}
			if err := sm.SubmitForApproval(); err != nil {
				t.Fatalf("SubmitForApproval: %v", err)
			}
			if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerHTTPS, ChannelTailnetHTTPS, "n-dms")); err != nil {
				t.Fatalf("Approve: %v", err)
			}
			if err := sm.StartDeployment(); err != nil {
				t.Fatalf("StartDeployment: %v", err)
			}
			if err := sm.StartVerification(); err != nil {
				t.Fatalf("StartVerification: %v", err)
			}
			if err := sm.OnLocalHealthResult(ctx, true, false); err != nil {
				t.Fatalf("OnLocalHealthResult: %v", err)
			}
			if err := sm.BeginPublish(); err != nil {
				t.Fatalf("BeginPublish: %v", err)
			}
			if err := sm.OnPublishResult(ctx, true, nil); err != nil {
				t.Fatalf("OnPublishResult: %v", err)
			}
			if stopStage == StateAwaitingCommit {
				if err := sm.OnMonitoringResult(ctx, true, 2); err != nil {
					t.Fatalf("OnMonitoringResult: %v", err)
				}
			}

			// 4m59s: green local health, still waiting before deadline.
			clk.Advance(4*time.Minute + 59*time.Second)
			if err := sm.Tick(ctx); err != nil {
				t.Fatalf("Tick before deadline: %v", err)
			}
			if sm.State() != stopStage {
				t.Fatalf("expected state %s before deadline, got %s", stopStage, sm.State())
			}

			// Cross ConfirmDeadline while LocalHealthy is STILL true.
			clk.Advance(1 * time.Second)
			if err := sm.Tick(ctx); err != nil {
				t.Fatalf("Tick at deadline: %v", err)
			}
			if sm.State() != StateRolledBack {
				t.Fatalf("expected RolledBack despite green healthcheck, got %s", sm.State())
			}
			if !mapRolledBack || !localRestored {
				t.Fatalf("expected both map and local rollback, got map=%t local=%t", mapRolledBack, localRestored)
			}
		})
	}
}

func TestCrashRestartDiskRecovery(t *testing.T) {
	ctx := context.Background()
	baseTime := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	verifier := newTestVerifier(t)

	t.Run("deadline expired during runner downtime triggers immediate rollback on RecoverFromDisk", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		stateDir := t.TempDir()
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-crash-overdue",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			StateDir:             stateDir,
			Clock:                clk,
			CommitVerifier:       verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		advanceToAwaitingCommit(t, sm, clk, verifier, false)
		statePath := sm.StatePath()
		expectedDeadline := sm.RecoveryPoint().ConfirmDeadline

		// Simulate Runner crash and 6-minute downtime.
		clk.Advance(6 * time.Minute)

		mapCompensated := false
		localRestored := false
		recovered, err := RecoverFromDisk(
			statePath,
			clk,
			verifier,
			WithMapRollbackFunc(func(context.Context, RecoveryPoint) error {
				mapCompensated = true
				return nil
			}),
			WithLocalRollbackFunc(func(_ context.Context, rp RecoveryPoint) error {
				localRestored = rp.PreviousVersion == testPrevVersion
				return nil
			}),
		)
		if err != nil {
			t.Fatalf("RecoverFromDisk: %v", err)
		}
		if recovered.State() != StateRolledBack {
			t.Fatalf("expected immediate StateRolledBack on overdue recovery, got %s", recovered.State())
		}
		if !mapCompensated || !localRestored {
			t.Fatalf("expected mapCompensated=%t localRestored=%t", mapCompensated, localRestored)
		}
		if expectedDeadline.IsZero() {
			t.Fatalf("expected non-zero persisted ConfirmDeadline")
		}
	})

	t.Run("restart before deadline preserves original ConfirmDeadline without extending", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		stateDir := t.TempDir()
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-crash-midwindow",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			StateDir:             stateDir,
			Clock:                clk,
			CommitVerifier:       verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		advanceToAwaitingCommit(t, sm, clk, verifier, false)
		origDeadline := sm.RecoveryPoint().ConfirmDeadline
		statePath := sm.StatePath()

		// Restart after 2 minutes (3 minutes left).
		clk.Advance(2 * time.Minute)
		recovered, err := RecoverFromDisk(
			statePath,
			clk,
			verifier,
			WithMapRollbackFunc(func(context.Context, RecoveryPoint) error { return nil }),
			WithLocalRollbackFunc(func(context.Context, RecoveryPoint) error { return nil }),
		)
		if err != nil {
			t.Fatalf("RecoverFromDisk: %v", err)
		}
		if recovered.State() != StateAwaitingCommit {
			t.Fatalf("expected StateAwaitingCommit before deadline, got %s", recovered.State())
		}
		if !recovered.RecoveryPoint().ConfirmDeadline.Equal(origDeadline) {
			t.Fatalf("ConfirmDeadline shifted across restart: got %v, want %v", recovered.RecoveryPoint().ConfirmDeadline, origDeadline)
		}

		// Advancing the remaining 3 minutes rolls back (no timer reset on restart).
		clk.Advance(3 * time.Minute)
		if err := recovered.Tick(ctx); err != nil {
			t.Fatalf("Tick after remaining 3m: %v", err)
		}
		if recovered.State() != StateRolledBack {
			t.Fatalf("expected StateRolledBack when original deadline reached, got %s", recovered.State())
		}
	})
}

func TestFirstDeployAbortNoFakePreviousVersion(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	verifier := newTestVerifier(t)

	// Reject fabricating a previous version on first-time deploy construction.
	_, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:           "job-fake-prev",
		ResourceID:      "derp-900",
		IsUpgrade:       false,
		PreviousVersion: "v0.0.1-fake",
		Spec:            validTestSpec(),
		StateDir:        t.TempDir(),
		Clock:           clk,
		CommitVerifier:  verifier,
	})
	if !errors.Is(err, ErrFakePreviousVersionForbidden) {
		t.Fatalf("expected ErrFakePreviousVersionForbidden, got %v", err)
	}

	t.Run("first deploy critical health failure aborts cleanly without fake previous version", func(t *testing.T) {
		candidateCleaned := false
		localRollbackCalled := false
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:          "job-first-health-abort",
			ResourceID:     "derp-900",
			IsUpgrade:      false,
			Spec:           validTestSpec(),
			StateDir:       t.TempDir(),
			Clock:          clk,
			CommitVerifier: verifier,
			LocalRollbackFunc: func(context.Context, RecoveryPoint) error {
				localRollbackCalled = true
				return nil
			},
			CandidateAbortFunc: func(context.Context, RecoveryPoint) error {
				candidateCleaned = true
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		if err := sm.ValidatePlan(); err != nil {
			t.Fatalf("ValidatePlan: %v", err)
		}
		if err := sm.SubmitForApproval(); err != nil {
			t.Fatalf("SubmitForApproval: %v", err)
		}
		if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-f1")); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if err := sm.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment: %v", err)
		}
		if err := sm.StartVerification(); err != nil {
			t.Fatalf("StartVerification: %v", err)
		}
		if err := sm.OnLocalHealthResult(ctx, false, true); err != nil {
			t.Fatalf("OnLocalHealthResult: %v", err)
		}

		rp := sm.RecoveryPoint()
		if rp.State != StateFailed {
			t.Fatalf("expected StateFailed for pre-Map first deploy abort, got %s", rp.State)
		}
		if !rp.CandidateAborted || !rp.CandidateCleaned || !candidateCleaned {
			t.Fatalf("expected candidate cleaned cleanly")
		}
		if localRollbackCalled || rp.RollbackTriggered || rp.PreviousVersion != "" || rp.PreviousConfigDigest != "" {
			t.Fatalf("first deploy abort fabricated rollback/previous version: %+v", rp)
		}
		for _, st := range rp.StateHistory {
			if st == StateRollingBack || st == StateRolledBack {
				t.Fatalf("first deploy pre-Map abort must not visit %s", st)
			}
		}
	})

	t.Run("first deploy deadline timeout before Map publish aborts cleanly", func(t *testing.T) {
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:          "job-first-timeout",
			ResourceID:     "derp-900",
			IsUpgrade:      false,
			Spec:           validTestSpec(),
			StateDir:       t.TempDir(),
			Clock:          clk,
			CommitVerifier: verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		if err := sm.ValidatePlan(); err != nil {
			t.Fatalf("ValidatePlan: %v", err)
		}
		if err := sm.SubmitForApproval(); err != nil {
			t.Fatalf("SubmitForApproval: %v", err)
		}
		if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-f2")); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if err := sm.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment: %v", err)
		}
		if err := sm.StartVerification(); err != nil {
			t.Fatalf("StartVerification: %v", err)
		}
		if err := sm.OnLocalHealthResult(ctx, true, false); err != nil {
			t.Fatalf("OnLocalHealthResult: %v", err)
		}

		clk.Advance(DefaultConfirmWindow)
		if err := sm.Tick(ctx); err != nil {
			t.Fatalf("Tick: %v", err)
		}
		rp := sm.RecoveryPoint()
		if rp.State != StateFailed || rp.PreviousVersion != "" || !rp.CandidateAborted {
			t.Fatalf("unexpected recovery point for first deploy timeout: %+v", rp)
		}
	})
}

func TestAwaitingManualPublishTimeoutAndFlow(t *testing.T) {
	ctx := context.Background()
	baseTime := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)
	verifier := newTestVerifier(t)

	t.Run("AwaitingManualPublish timeout aborts candidate without rolling back untouched service", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		localRollbackCalled := false
		candidateAbortCalled := false

		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-manual-timeout",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			ManualPublishMode:    true,
			ManualPublishWindow:  30 * time.Minute,
			StateDir:             t.TempDir(),
			Clock:                clk,
			CommitVerifier:       verifier,
			LocalRollbackFunc: func(context.Context, RecoveryPoint) error {
				localRollbackCalled = true
				return nil
			},
			CandidateAbortFunc: func(context.Context, RecoveryPoint) error {
				candidateAbortCalled = true
				return nil
			},
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		if err := sm.ValidatePlan(); err != nil {
			t.Fatalf("ValidatePlan: %v", err)
		}
		if err := sm.SubmitForApproval(); err != nil {
			t.Fatalf("SubmitForApproval: %v", err)
		}
		if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-man1")); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if err := sm.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment: %v", err)
		}
		if err := sm.StartVerification(); err != nil {
			t.Fatalf("StartVerification: %v", err)
		}
		if err := sm.OnLocalHealthResult(ctx, true, false); err != nil {
			t.Fatalf("OnLocalHealthResult: %v", err)
		}
		if err := sm.BeginPublish(); err != nil {
			t.Fatalf("BeginPublish: %v", err)
		}
		if sm.State() != StateAwaitingManualPublish {
			t.Fatalf("expected AwaitingManualPublish, got %s", sm.State())
		}

		// Advancing 10m (> 5m ConfirmWindow, < 30m ManualPublishWindow) must NOT roll back.
		clk.Advance(10 * time.Minute)
		if err := sm.Tick(ctx); err != nil {
			t.Fatalf("Tick at 10m: %v", err)
		}
		if sm.State() != StateAwaitingManualPublish {
			t.Fatalf("expected state to remain AwaitingManualPublish at 10m, got %s", sm.State())
		}

		// Advancing past 30m ManualPublishWindow aborts candidate cleanly without touching existing service.
		clk.Advance(20 * time.Minute)
		if err := sm.Tick(ctx); err != nil {
			t.Fatalf("Tick at 30m: %v", err)
		}
		rp := sm.RecoveryPoint()
		if rp.State != StateCancelled {
			t.Fatalf("expected StateCancelled on manual publish timeout, got %s", rp.State)
		}
		if localRollbackCalled || candidateAbortCalled || rp.RollbackTriggered || !rp.ExistingServiceUntouched || !rp.CandidateAborted || rp.CandidateCleaned || !rp.RequiresReApproval {
			t.Fatalf("unexpected manual timeout side effects: localRollback=%t candidateAbort=%t rp=%+v", localRollbackCalled, candidateAbortCalled, rp)
		}
		for _, st := range rp.StateHistory {
			if st == StateRollingBack || st == StateRolledBack {
				t.Fatalf("manual publish timeout must not trigger %s", st)
			}
		}
	})

	t.Run("manual confirm requires >=2 nodes and HTTP 412 conflict forces reapproval", func(t *testing.T) {
		clk := newFakeClock(baseTime)
		smManual, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-manual-confirm",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			ManualPublishMode:    true,
			StateDir:             t.TempDir(),
			Clock:                clk,
			CommitVerifier:       verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		if err := smManual.ValidatePlan(); err != nil {
			t.Fatalf("ValidatePlan: %v", err)
		}
		if err := smManual.SubmitForApproval(); err != nil {
			t.Fatalf("SubmitForApproval: %v", err)
		}
		if err := smManual.Approve(makeApprovalToken(smManual, clk, ApproverManagerHTTPS, ChannelTailnetHTTPS, "n-man2")); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if err := smManual.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment: %v", err)
		}
		if err := smManual.StartVerification(); err != nil {
			t.Fatalf("StartVerification: %v", err)
		}
		if err := smManual.OnLocalHealthResult(ctx, true, false); err != nil {
			t.Fatalf("OnLocalHealthResult: %v", err)
		}
		if err := smManual.BeginPublish(); err != nil {
			t.Fatalf("BeginPublish: %v", err)
		}
		if err := smManual.ConfirmManualPublish(1); !errors.Is(err, ErrInsufficientMapPropagation) {
			t.Fatalf("expected ErrInsufficientMapPropagation for 1 node, got %v", err)
		}
		if err := smManual.ConfirmManualPublish(2); err != nil {
			t.Fatalf("ConfirmManualPublish(2) failed: %v", err)
		}
		if smManual.State() != StateMonitoring {
			t.Fatalf("expected StateMonitoring, got %s", smManual.State())
		}

		// Auto-publish HTTP 412 conflict aborts publish and marks RequiresReApproval.
		smAuto412, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:                "job-auto-412",
			ResourceID:           "derp-900",
			IsUpgrade:            true,
			PreviousVersion:      testPrevVersion,
			PreviousConfigDigest: testPrevCfgDigest,
			Spec:                 validTestSpec(),
			StateDir:             t.TempDir(),
			Clock:                clk,
			CommitVerifier:       verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine 412: %v", err)
		}
		if err := smAuto412.ValidatePlan(); err != nil {
			t.Fatalf("ValidatePlan: %v", err)
		}
		if err := smAuto412.SubmitForApproval(); err != nil {
			t.Fatalf("SubmitForApproval: %v", err)
		}
		if err := smAuto412.Approve(makeApprovalToken(smAuto412, clk, ApproverManagerHTTPS, ChannelTailnetHTTPS, "n-412")); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if err := smAuto412.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment: %v", err)
		}
		if err := smAuto412.StartVerification(); err != nil {
			t.Fatalf("StartVerification: %v", err)
		}
		if err := smAuto412.OnLocalHealthResult(ctx, true, false); err != nil {
			t.Fatalf("OnLocalHealthResult: %v", err)
		}
		if err := smAuto412.BeginPublish(); err != nil {
			t.Fatalf("BeginPublish: %v", err)
		}
		if err := smAuto412.OnPublishResult(ctx, false, ErrMapConflict412); !errors.Is(err, ErrMapConflict412) {
			t.Fatalf("expected ErrMapConflict412, got %v", err)
		}
		rp412 := smAuto412.RecoveryPoint()
		if rp412.State != StateRolledBack || !rp412.RequiresReApproval || rp412.MapPublished {
			t.Fatalf("unexpected 412 outcome: %+v", rp412)
		}
	})
}

func TestMapPublishedRollbackPendingOnFailure(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	verifier := newTestVerifier(t)

	for _, tc := range []struct {
		name           string
		isUpgrade      bool
		prevVer        string
		prevDigest     string
		mapErr         error
		wantDetailPart string
	}{
		{
			name:           "control plane unreachable transitions to RollbackPending keeping local intact",
			isUpgrade:      true,
			prevVer:        testPrevVersion,
			prevDigest:     testPrevCfgDigest,
			mapErr:         ErrControlPlaneUnreachable,
			wantDetailPart: "control_plane_unreachable",
		},
		{
			name:           "http 412 conflict on map rollback transitions to RollbackPending keeping first deploy intact",
			isUpgrade:      false,
			mapErr:         ErrMapConflict412,
			wantDetailPart: "http_412_etag_conflict",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			localRollbackCalled := false
			candidateAbortCalled := false
			sm, err := NewDeploymentStateMachine(StateMachineConfig{
				JobID:                "job-rbp-" + tc.wantDetailPart,
				ResourceID:           "derp-900",
				IsUpgrade:            tc.isUpgrade,
				PreviousVersion:      tc.prevVer,
				PreviousConfigDigest: tc.prevDigest,
				Spec:                 validTestSpec(),
				StateDir:             t.TempDir(),
				Clock:                clk,
				CommitVerifier:       verifier,
				MapRollbackFunc: func(context.Context, RecoveryPoint) error {
					return tc.mapErr
				},
				LocalRollbackFunc: func(context.Context, RecoveryPoint) error {
					localRollbackCalled = true
					return nil
				},
				CandidateAbortFunc: func(context.Context, RecoveryPoint) error {
					candidateAbortCalled = true
					return nil
				},
			})
			if err != nil {
				t.Fatalf("NewDeploymentStateMachine: %v", err)
			}

			if err := sm.ValidatePlan(); err != nil {
				t.Fatalf("ValidatePlan: %v", err)
			}
			if err := sm.SubmitForApproval(); err != nil {
				t.Fatalf("SubmitForApproval: %v", err)
			}
			if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-rbp")); err != nil {
				t.Fatalf("Approve: %v", err)
			}
			if err := sm.StartDeployment(); err != nil {
				t.Fatalf("StartDeployment: %v", err)
			}
			if err := sm.StartVerification(); err != nil {
				t.Fatalf("StartVerification: %v", err)
			}
			if err := sm.OnLocalHealthResult(ctx, true, false); err != nil {
				t.Fatalf("OnLocalHealthResult: %v", err)
			}
			if err := sm.BeginPublish(); err != nil {
				t.Fatalf("BeginPublish: %v", err)
			}
			if err := sm.OnPublishResult(ctx, true, nil); err != nil {
				t.Fatalf("OnPublishResult: %v", err)
			}

			// Remote E2E monitoring fails after Map was published.
			if err := sm.OnMonitoringResult(ctx, false, 0); err != nil {
				t.Fatalf("OnMonitoringResult: %v", err)
			}

			rp := sm.RecoveryPoint()
			if rp.State != StateRollbackPending {
				t.Fatalf("expected StateRollbackPending, got %s", rp.State)
			}
			if !rp.LocalServiceIntact || localRollbackCalled || candidateAbortCalled || rp.CandidateCleaned {
				t.Fatalf("local service must remain intact while Map still references it (localRollback=%t candidateAbort=%t rp=%+v)",
					localRollbackCalled, candidateAbortCalled, rp)
			}
			if len(rp.ManualCompensationSteps) < 3 {
				t.Fatalf("expected structured ManualCompensationSteps, got %d", len(rp.ManualCompensationSteps))
			}
			if !strings.Contains(rp.ManualCompensationSteps[0].Detail, tc.wantDetailPart) {
				t.Fatalf("expected compensation detail to contain %q, got %q", tc.wantDetailPart, rp.ManualCompensationSteps[0].Detail)
			}
		})
	}
}

func TestRunnerActionWhitelistAndInjectionBlocks(t *testing.T) {
	baseValid := func(action RunnerAction) RunnerActionRequest {
		req := RunnerActionRequest{
			Action:          action,
			JobID:           "job-001",
			ResourceID:      "derp-900",
			AuthorizationID: "auth-001",
			TargetPath:      "/var/lib/tailnet-observer-derp/region-900",
			ConfigPath:      "/var/lib/tailnet-observer-derp/region-900/derp.conf",
			CertPath:        "/var/lib/tailnet-observer-derp/certs/region-900/derp-tyo.example.com.crt",
			TargetUnit:      "tailnet-observer-derp-900.service",
		}
		if action == ActionInstall || action == ActionUpgrade {
			req.Version = testTargetVersion
			req.ArtifactSHA256 = testArtifactSHA256
			req.ContainerImage = testPinnedImage
		}
		return req
	}

	// All exact 9 allowlisted actions succeed.
	actions := AllRunnerActions()
	if len(actions) != 9 {
		t.Fatalf("expected 9 allowlisted actions, got %d", len(actions))
	}
	for _, act := range actions {
		t.Run("allow_"+string(act), func(t *testing.T) {
			if err := ValidateRunnerCommand(baseValid(act)); err != nil {
				t.Fatalf("expected action %q to succeed, got %v", act, err)
			}
		})
	}

	rejectCases := []struct {
		name    string
		mutate  func(r *RunnerActionRequest)
		wantErr error
	}{
		{
			name:    "reject empty action",
			mutate:  func(r *RunnerActionRequest) { r.Action = "" },
			wantErr: ErrActionNotAllowed,
		},
		{
			name:    "reject unlisted exec action",
			mutate:  func(r *RunnerActionRequest) { r.Action = "exec" },
			wantErr: ErrActionNotAllowed,
		},
		{
			name:    "reject unlisted shell action",
			mutate:  func(r *RunnerActionRequest) { r.Action = "shell" },
			wantErr: ErrActionNotAllowed,
		},
		{
			name:    "reject free shell command",
			mutate:  func(r *RunnerActionRequest) { r.ShellCommand = "id" },
			wantErr: ErrShellExecutionForbidden,
		},
		{
			name:    "reject semicolon metacharacter in args",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"--check;cat /etc/shadow"} },
			wantErr: ErrShellMetacharacter,
		},
		{
			name:    "reject pipe metacharacter in args",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"status|nc 192.0.2.1 4444"} },
			wantErr: ErrShellMetacharacter,
		},
		{
			name:    "reject ampersand metacharacter in args",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"status&&whoami"} },
			wantErr: ErrShellMetacharacter,
		},
		{
			name:    "reject backtick metacharacter in args",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"`whoami`"} },
			wantErr: ErrShellMetacharacter,
		},
		{
			name:    "reject subshell dollar-paren metacharacter in target path",
			mutate:  func(r *RunnerActionRequest) { r.TargetPath = "/var/lib/tailnet-observer-derp/$(id)" },
			wantErr: ErrShellMetacharacter,
		},
		{
			name:    "reject path traversal in target path",
			mutate:  func(r *RunnerActionRequest) { r.TargetPath = "/var/lib/tailnet-observer-derp/../../etc/passwd" },
			wantErr: ErrPathTraversal,
		},
		{
			name:    "reject path traversal in args flag",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"-certdir=/var/lib/tailnet-observer-derp/../etc/ssl"} },
			wantErr: ErrPathTraversal,
		},
		{
			name:    "reject path outside managed root",
			mutate:  func(r *RunnerActionRequest) { r.ConfigPath = "/etc/nginx/conf.d/derp.conf" },
			wantErr: ErrPathOutsideManagedRoot,
		},
		{
			name:    "reject sibling prefix bypass outside managed root",
			mutate:  func(r *RunnerActionRequest) { r.TargetPath = "/var/lib/tailnet-observer-derp-evil/node" },
			wantErr: ErrPathOutsideManagedRoot,
		},
		{
			name:    "reject system root as managed root",
			mutate:  func(r *RunnerActionRequest) { r.ManagedRoot = "/etc" },
			wantErr: ErrPathOutsideManagedRoot,
		},
		{
			name:    "reject arbitrary container image",
			mutate:  func(r *RunnerActionRequest) { r.ContainerImage = "alpine:latest" },
			wantErr: ErrArbitraryContainerForbidden,
		},
		{
			name:    "reject unpinned derper image tag",
			mutate:  func(r *RunnerActionRequest) { r.ContainerImage = "ghcr.io/tailscale/derper:latest" },
			wantErr: ErrArbitraryContainerForbidden,
		},
		{
			name:    "reject host docker socket mount",
			mutate:  func(r *RunnerActionRequest) { r.MountPaths = []string{"/var/run/docker.sock:/var/run/docker.sock"} },
			wantErr: ErrArbitraryContainerForbidden,
		},
		{
			name:    "reject controlling unmanaged host service",
			mutate:  func(r *RunnerActionRequest) { r.TargetUnit = "tailscaled.service" },
			wantErr: ErrArbitraryContainerForbidden,
		},
		{
			name:    "reject shell executable in args",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"/bin/sh"} },
			wantErr: ErrShellExecutionForbidden,
		},
		{
			name:    "reject privileged container flag",
			mutate:  func(r *RunnerActionRequest) { r.Args = []string{"--privileged"} },
			wantErr: ErrArbitraryContainerForbidden,
		},
		{
			name: "reject upgrade with latest version",
			mutate: func(r *RunnerActionRequest) {
				r.Action = ActionUpgrade
				r.Version = "latest"
				r.ArtifactSHA256 = testArtifactSHA256
			},
			wantErr: ErrMissingPinnedArtifact,
		},
		{
			name: "reject install without sha256",
			mutate: func(r *RunnerActionRequest) {
				r.Action = ActionInstall
				r.Version = testTargetVersion
				r.ArtifactSHA256 = "not-a-sha"
			},
			wantErr: ErrMissingPinnedArtifact,
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseValid(ActionHealthcheck)
			tc.mutate(&req)
			err := ValidateRunnerCommand(req)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateRunnerCommand() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestDERPDeploymentSpecMatrixAndSameRevision(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(s *DERPDeploymentSpec)
		wantErr error
	}{
		{
			name: "valid standard 443 letsencrypt",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 443
				s.STUNPort = 3478
				s.CertMode = CertModeLetsEncrypt
				s.CertDir = ""
				s.ACMEProvider = "http-01"
			},
			wantErr: nil,
		},
		{
			name: "valid standard 443 letsencrypt managed cert dir",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 443
				s.STUNPort = 3478
				s.CertMode = CertModeLetsEncrypt
				s.CertDir = "/var/lib/tailnet-observer-derp/certs/region-900"
			},
			wantErr: nil,
		},
		{
			name: "reject letsencrypt cert dir traversal",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 443
				s.STUNPort = 3478
				s.CertMode = CertModeLetsEncrypt
				s.CertDir = "/var/lib/tailnet-observer-derp/../../etc"
			},
			wantErr: ErrPathTraversal,
		},
		{
			name: "reject letsencrypt cert dir outside managed root",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 443
				s.STUNPort = 3478
				s.CertMode = CertModeLetsEncrypt
				s.CertDir = "/etc/letsencrypt/live/derp.example.com"
			},
			wantErr: ErrPathOutsideManagedRoot,
		},
		{
			name: "valid standard 443 manual dns-01",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 443
				s.STUNPort = 3478
				s.CertMode = CertModeManual
			},
			wantErr: nil,
		},
		{
			name:    "valid custom 8443 manual",
			mutate:  func(s *DERPDeploymentSpec) {},
			wantErr: nil,
		},
		{
			name: "reject non-443 with letsencrypt",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 8443
				s.CertMode = CertModeLetsEncrypt
			},
			wantErr: ErrNonStandardPortRequiresManualCert,
		},
		{
			name: "reject non-443 with http fallback",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 8443
				s.CertMode = "http"
			},
			wantErr: ErrNonStandardPortRequiresManualCert,
		},
		{
			name: "reject 443 with disabled tls",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 443
				s.CertMode = "none"
			},
			wantErr: ErrInsecureCertMode,
		},
		{
			name: "reject manual mode without cert dir",
			mutate: func(s *DERPDeploymentSpec) {
				s.CertDir = ""
			},
			wantErr: ErrCertDirRequired,
		},
		{
			name: "reject bare IPv4 hostname",
			mutate: func(s *DERPDeploymentSpec) {
				s.Hostname = "192.0.2.10"
			},
			wantErr: ErrBareIPNotAllowed,
		},
		{
			name: "reject bare IPv6 hostname",
			mutate: func(s *DERPDeploymentSpec) {
				s.Hostname = "2001:db8::10"
			},
			wantErr: ErrBareIPNotAllowed,
		},
		{
			name: "reject bracketed IPv6 hostname",
			mutate: func(s *DERPDeploymentSpec) {
				s.Hostname = "[2001:db8::10]"
			},
			wantErr: ErrBareIPNotAllowed,
		},
		{
			name: "reject single-label hostname",
			mutate: func(s *DERPDeploymentSpec) {
				s.Hostname = "localhost"
			},
			wantErr: ErrInvalidHostname,
		},
		{
			name: "reject Cloudflare Tunnel fronting derper",
			mutate: func(s *DERPDeploymentSpec) {
				s.BehindCloudflareTunnel = true
			},
			wantErr: ErrProxyTopologyForbidden,
		},
		{
			name: "reject HTTP reverse proxy fronting derper",
			mutate: func(s *DERPDeploymentSpec) {
				s.BehindHTTPProxy = true
			},
			wantErr: ErrProxyTopologyForbidden,
		},
		{
			name: "reject omitDefaultRegions override",
			mutate: func(s *DERPDeploymentSpec) {
				s.OmitDefaultRegions = true
			},
			wantErr: ErrOmitDefaultRegionsForbidden,
		},
		{
			name: "reject region ID below 900",
			mutate: func(s *DERPDeploymentSpec) {
				s.RegionID = 899
			},
			wantErr: ErrInvalidRegionID,
		},
		{
			name: "reject region ID above 999",
			mutate: func(s *DERPDeploymentSpec) {
				s.RegionID = 1000
			},
			wantErr: ErrInvalidRegionID,
		},
		{
			name: "reject invalid DERP port 0",
			mutate: func(s *DERPDeploymentSpec) {
				s.DERPPort = 0
			},
			wantErr: ErrInvalidPort,
		},
		{
			name: "reject invalid STUN port 65536",
			mutate: func(s *DERPDeploymentSpec) {
				s.STUNPort = 65536
			},
			wantErr: ErrInvalidPort,
		},
		{
			name: "reject mismatched tailscaled git revision",
			mutate: func(s *DERPDeploymentSpec) {
				s.LocalTailscaledRevision = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
			},
			wantErr: ErrRevisionMismatch,
		},
		{
			name: "reject remote TCP tailscaled endpoint",
			mutate: func(s *DERPDeploymentSpec) {
				s.TailscaledSocketPath = "100.64.0.10:41112"
			},
			wantErr: ErrInvalidTailscaledSocket,
		},
		{
			name: "reject tcp URI tailscaled endpoint",
			mutate: func(s *DERPDeploymentSpec) {
				s.TailscaledSocketPath = "tcp://server.example.com:41112"
			},
			wantErr: ErrInvalidTailscaledSocket,
		},
		{
			name: "reject path traversal in tailscaled socket",
			mutate: func(s *DERPDeploymentSpec) {
				s.TailscaledSocketPath = "/var/run/../etc/tailscaled.sock"
			},
			wantErr: ErrPathTraversal,
		},
		{
			name: "reject disabled verify-clients open relay",
			mutate: func(s *DERPDeploymentSpec) {
				s.VerifyClients = false
			},
			wantErr: ErrVerifyClientsRequired,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := validTestSpec()
			tc.mutate(&spec)
			err := ValidateDERPDeploymentSpec(spec)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateDERPDeploymentSpec() error = %v, want %v", err, tc.wantErr)
			}
		})
	}

	t.Run("allow shared TCP DERP and UDP STUN port number and render flags", func(t *testing.T) {
		spec := validTestSpec()
		spec.DERPPort = 28454
		spec.STUNPort = 28454
		spec.CertMode = CertModeManual

		if err := ValidateDERPDeploymentSpec(spec); err != nil {
			t.Fatalf("ValidateDERPDeploymentSpec() rejected shared TCP/UDP port 28454: %v", err)
		}
		args, err := spec.RenderDerperArgs()
		if err != nil {
			t.Fatalf("RenderDerperArgs() failed: %v", err)
		}
		joined := strings.Join(args, " ")
		for _, wantFlag := range []string{
			"-a=:28454",
			"-http-port=-1",
			"-stun ",
			"-stun-port=28454",
			"-certmode=manual",
			"-verify-clients",
		} {
			if !strings.Contains(joined+" ", wantFlag) {
				t.Fatalf("RenderDerperArgs() = %q missing %q", joined, wantFlag)
			}
		}

		// Standard port 443 must include -stun without -http-port=-1.
		stdSpec := validTestSpec()
		stdSpec.DERPPort = DefaultDERPPort
		stdSpec.STUNPort = 3478
		stdArgs, err := stdSpec.RenderDerperArgs()
		if err != nil {
			t.Fatalf("RenderDerperArgs(443) failed: %v", err)
		}
		stdJoined := strings.Join(stdArgs, " ")
		if !strings.Contains(stdJoined, "-stun") || strings.Contains(stdJoined, "-http-port=-1") {
			t.Fatalf("unexpected 443 RenderDerperArgs() = %q", stdJoined)
		}
	})
}

func TestZeroSecretLeakageInSummaryErrorsAndDisk(t *testing.T) {
	dnsToken := "cf_synthetic_dns01_token_redacted_0001"
	tagAuthKey := "tskey-auth-synthetic-verifier-0001"
	privKey := "-----BEGIN PRIVATE KEY-----\nSYNTHETIC_KEY_MATERIAL_DO_NOT_LEAK\n-----END PRIVATE KEY-----"

	spec := validTestSpec()
	spec.DNS01APIToken = dnsToken
	spec.VerifierTagAuthKey = tagAuthKey
	spec.PrivateKeyPEM = privKey

	args, err := spec.RenderDerperArgs()
	if err != nil {
		t.Fatalf("RenderDerperArgs: %v", err)
	}
	joinedArgs := strings.Join(args, " ")
	specSummary := spec.RenderSanitizedSummary()

	clk := newFakeClock(time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC))
	sm, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-redaction",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 spec,
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       newTestVerifier(t),
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine: %v", err)
	}
	if err := sm.ValidatePlan(); err != nil {
		t.Fatalf("ValidatePlan: %v", err)
	}
	smSummary := sm.RenderSanitizedSummary()

	rawDiskBytes, err := os.ReadFile(filepath.Clean(sm.StatePath()))
	if err != nil {
		t.Fatalf("read persisted state file: %v", err)
	}
	diskText := string(rawDiskBytes)

	for _, secret := range []string{dnsToken, tagAuthKey, privKey, "SYNTHETIC_KEY_MATERIAL_DO_NOT_LEAK"} {
		for label, corpus := range map[string]string{
			"derper_args":      joinedArgs,
			"spec_summary":     specSummary,
			"sm_summary":       smSummary,
			"disk_state_json":  diskText,
			"plan_digest_only": spec.ComputePlanDigest(),
		} {
			if strings.Contains(corpus, secret) {
				t.Fatalf("secret %q leaked into %s", secret, label)
			}
		}
	}

	if !strings.Contains(specSummary, RedactedPlaceholder) {
		t.Fatalf("expected %s marker in spec summary, got:\n%s", RedactedPlaceholder, specSummary)
	}

	// Changing only rotatable secret credentials MUST NOT alter PlanDigest.
	specNoSecrets := validTestSpec()
	if spec.ComputePlanDigest() != specNoSecrets.ComputePlanDigest() {
		t.Fatalf("PlanDigest must remain independent of secret credentials")
	}
}

func TestConcurrentStateMachineRaceSafety(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC))
	verifier := newTestVerifier(t)

	sm, err := NewDeploymentStateMachine(StateMachineConfig{
		JobID:                "job-race",
		ResourceID:           "derp-900",
		IsUpgrade:            true,
		PreviousVersion:      testPrevVersion,
		PreviousConfigDigest: testPrevCfgDigest,
		Spec:                 validTestSpec(),
		StateDir:             t.TempDir(),
		Clock:                clk,
		CommitVerifier:       verifier,
		MapRollbackFunc:      func(context.Context, RecoveryPoint) error { return nil },
		LocalRollbackFunc:    func(context.Context, RecoveryPoint) error { return nil },
	})
	if err != nil {
		t.Fatalf("NewDeploymentStateMachine: %v", err)
	}
	advanceToAwaitingCommit(t, sm, clk, verifier, false)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = sm.State()
				_ = sm.RecoveryPoint()
				_ = sm.RenderSanitizedSummary()
				if idx%2 == 0 && j == 10 {
					clk.Advance(DefaultConfirmWindow)
				}
				if tickErr := sm.Tick(ctx); tickErr != nil {
					t.Errorf("concurrent Tick error: %v", tickErr)
				}
			}
		}(i)
	}
	wg.Wait()

	if sm.State() != StateRolledBack {
		t.Fatalf("expected StateRolledBack after deadline advance, got %s", sm.State())
	}
}

func TestEdgeCasesAndRecoveryPaths(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC))
	verifier := newTestVerifier(t)

	// Verify RealClock and short HMAC secret rejection.
	if (RealClock{}).Now().IsZero() {
		t.Fatalf("RealClock.Now() should not be zero")
	}
	if _, err := NewHMACCommitVerifier([]byte("too-short")); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for short secret, got %v", err)
	}

	// First-time deployment where Map WAS published, then runner crashes past deadline:
	// Map rollback succeeds -> cleans candidate cleanly without fabricating a previous version.
	t.Run("first deploy map published overdue recovery cleans candidate without fake previous version", func(t *testing.T) {
		stateDir := t.TempDir()
		sm, err := NewDeploymentStateMachine(StateMachineConfig{
			JobID:          "job-first-map-rb",
			ResourceID:     "derp-901",
			IsUpgrade:      false,
			Spec:           validTestSpec(),
			StateDir:       stateDir,
			Clock:          clk,
			CommitVerifier: verifier,
		})
		if err != nil {
			t.Fatalf("NewDeploymentStateMachine: %v", err)
		}
		if sm.PlanDigest() == "" {
			t.Fatalf("expected non-empty PlanDigest")
		}
		advanceToAwaitingCommit(t, sm, clk, verifier, false)

		clk.Advance(DefaultConfirmWindow + time.Minute)
		mapRolledBack := false
		candidateCleaned := false
		recovered, err := RecoverFromDisk(
			sm.StatePath(),
			clk,
			verifier,
			WithMapRollbackFunc(func(context.Context, RecoveryPoint) error {
				mapRolledBack = true
				return nil
			}),
			WithCandidateAbortFunc(func(context.Context, RecoveryPoint) error {
				candidateCleaned = true
				return nil
			}),
		)
		if err != nil {
			t.Fatalf("RecoverFromDisk: %v", err)
		}
		rp := recovered.RecoveryPoint()
		if rp.State != StateRolledBack || !mapRolledBack || !candidateCleaned || rp.PreviousVersion != "" {
			t.Fatalf("unexpected recovery point: map=%t cleaned=%t rp=%+v", mapRolledBack, candidateCleaned, rp)
		}
	})

	// ModifyPlan in Validated/AwaitingApproval, invalid transitions, and monitoring validation errors.
	t.Run("pre-approval modification and monitoring guard errors", func(t *testing.T) {
		sm := newValidatedAwaitingApprovalSM(t, "job-mod-pre", clk)
		spec2 := validTestSpec()
		spec2.RegionID = 902
		if err := sm.ModifyPlan(spec2); err != nil {
			t.Fatalf("ModifyPlan in AwaitingApproval: %v", err)
		}
		if sm.State() != StateDraft {
			t.Fatalf("expected Draft after ModifyPlan, got %s", sm.State())
		}
		if err := sm.SubmitForApproval(); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition submitting Draft, got %v", err)
		}
		if err := sm.ValidatePlan(); err != nil {
			t.Fatalf("ValidatePlan: %v", err)
		}
		if err := sm.SubmitForApproval(); err != nil {
			t.Fatalf("SubmitForApproval: %v", err)
		}
		if err := sm.Approve(makeApprovalToken(sm, clk, ApproverManagerCLI, ChannelLocalCLI, "n-pre")); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if err := sm.StartDeployment(); err != nil {
			t.Fatalf("StartDeployment: %v", err)
		}
		if err := sm.StartVerification(); err != nil {
			t.Fatalf("StartVerification: %v", err)
		}
		if err := sm.BeginPublish(); !errors.Is(err, ErrLocalUnhealthy) {
			t.Fatalf("BeginPublish before healthy check error = %v, want ErrLocalUnhealthy", err)
		}
		if err := sm.OnLocalHealthResult(ctx, true, false); err != nil {
			t.Fatalf("OnLocalHealthResult: %v", err)
		}
		if err := sm.BeginPublish(); err != nil {
			t.Fatalf("BeginPublish: %v", err)
		}
		if err := sm.OnPublishResult(ctx, true, nil); err != nil {
			t.Fatalf("OnPublishResult: %v", err)
		}
		if err := sm.OnMonitoringResult(ctx, true, 1); !errors.Is(err, ErrInsufficientMapPropagation) {
			t.Fatalf("OnMonitoringResult(1) error = %v, want ErrInsufficientMapPropagation", err)
		}
	})

	// Additional runner policy & deployment spec boundary checks.
	t.Run("additional runner policy and spec boundary checks", func(t *testing.T) {
		validCustom := RunnerActionRequest{
			Action:          ActionConfigure,
			JobID:           "job-custom-root",
			ResourceID:      "derp-902",
			AuthorizationID: "auth-902",
			ManagedRoot:     "/opt/tailnet-observer-derp",
			ConfigPath:      "/opt/tailnet-observer-derp/region-902/derp.conf",
			Args:            []string{"-certdir=/opt/tailnet-observer-derp/certs"},
		}
		if err := ValidateRunnerCommand(validCustom); err != nil {
			t.Fatalf("expected custom managed root configure to succeed, got %v", err)
		}

		badArgPath := validCustom
		badArgPath.Args = []string{"-certdir=/etc/ssl/private"}
		if err := ValidateRunnerCommand(badArgPath); !errors.Is(err, ErrPathOutsideManagedRoot) {
			t.Fatalf("expected ErrPathOutsideManagedRoot for arg path, got %v", err)
		}

		badConfigure := validCustom
		badConfigure.ConfigPath = ""
		badConfigure.TargetPath = ""
		if err := ValidateRunnerCommand(badConfigure); !errors.Is(err, ErrPathOutsideManagedRoot) {
			t.Fatalf("expected error for configure without target/config path, got %v", err)
		}

		badIdent := validCustom
		badIdent.JobID = ""
		if err := ValidateRunnerCommand(badIdent); !errors.Is(err, ErrInvalidIdentifier) {
			t.Fatalf("expected ErrInvalidIdentifier, got %v", err)
		}

		badSpec := validTestSpec()
		badSpec.CertDir = "/etc/letsencrypt/live/derp.example.com"
		if err := ValidateDERPDeploymentSpec(badSpec); !errors.Is(err, ErrPathOutsideManagedRoot) {
			t.Fatalf("expected ErrPathOutsideManagedRoot for cert_dir outside managed root, got %v", err)
		}

		badSock := validTestSpec()
		badSock.TailscaledSocketPath = "/var/run/tailscale/not-a-socket"
		if err := ValidateDERPDeploymentSpec(badSock); !errors.Is(err, ErrInvalidTailscaledSocket) {
			t.Fatalf("expected ErrInvalidTailscaledSocket, got %v", err)
		}

		badHost := validTestSpec()
		badHost.Hostname = ""
		if err := ValidateDERPDeploymentSpec(badHost); !errors.Is(err, ErrInvalidHostname) {
			t.Fatalf("expected ErrInvalidHostname for empty host, got %v", err)
		}
	})
}

func containsSequence(history []JobState, want ...JobState) bool {
	if len(want) == 0 {
		return true
	}
	idx := 0
	for _, st := range history {
		if st == want[idx] {
			idx++
			if idx == len(want) {
				return true
			}
		}
	}
	return false
}
