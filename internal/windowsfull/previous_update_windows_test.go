//go:build windows && amd64

package windowsfull

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestQualityHistoryIsUnambiguous(t *testing.T) {
	for _, tc := range []struct {
		source, archive, record string
		want                    historyKind
		block                   bool
	}{
		{release.RevisionFullManifest, "missing", "missing", noHistory, false},
		{ManagedQualityFull, "missing", "missing", noHistory, false},
		{ManagedQualityFull, "present", "missing", retainedHistory, false},
		{ManagedQualityFull, "present", "present", managedHistory, false},
		{CleanQuality, "present", "present", managedHistory, false},
		{CleanQuality, "present", "missing", 0, true},
		{CleanQuality, "missing", "present", 0, true},
		{release.RevisionFullManifest, "present", "missing", 0, true},
		{CleanDesktop, "present", "present", 0, true},
		{ManagedQualityFull, "unknown", "missing", 0, true},
		{ManagedQualityFull, "present", "access_denied", 0, true},
		{ManagedQualityFull, "missing", "present", 0, true},
	} {
		got, err := (previousSlot{full: ManagedQualityFull, clean: CleanQuality}).classify(tc.source, tc.archive, tc.record)
		if (err != nil) != tc.block || got != tc.want {
			t.Fatalf("archive %s receipt %s classification %d, error %v", tc.archive, tc.record, got, err)
		}
	}
}

func TestPreviousUpdateCannotReuseNewPaths(t *testing.T) {
	root := t.TempDir()
	p := TrialPaths{FullDir: filepath.Join(root, "programs", "Tailnet Observer Full"), Private: filepath.Join(root, "data", "Tailnet Observer Recovery")}
	seen := map[string]bool{}
	for _, slot := range []string{p.FullDir, p.QualityNext(), p.QualityBackup(), p.RefreshNext(), p.RefreshBackup(), p.Private, p.QualityMaintenanceVault(), p.MaintenanceVault(),
		filepath.Dir(p.RecoverySlot(false).Recovery), filepath.Dir(p.RecoverySlot(true).Recovery), filepath.Dir(p.QualitySlot().Recovery), filepath.Dir(p.RefreshSlot().Recovery),
		filepath.Dir(p.QualityMaintenance().Recovery), filepath.Dir(p.Maintenance().Recovery)} {
		key := strings.ToLower(filepath.Clean(slot))
		if seen[key] || !strings.HasPrefix(key, strings.ToLower(root)+string(os.PathSeparator)) {
			t.Fatal("aliased update locations")
		}
		seen[key] = true
	}
	if QualityCommitted == MaintenanceCommitted || p.QualityMaintenance().UsesMaintenance() ||
		!p.Maintenance().UsesMaintenance() || !p.QualitySlot().UsesQualityRecovery() || p.QualitySlot().UsesRefreshRecovery() {
		t.Fatal("mixed service or record generations")
	}
	ctx := t.Context()
	if _, err := p.previousSlots()[1].history(ctx, CleanQuality); err != nil {
		t.Fatal(err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := p.previousSlots()[1].history(cancelled, CleanQuality); err == nil {
		t.Fatal("ignored cancellation")
	}
	if err := os.MkdirAll(p.QualityMaintenanceVault(), 0700); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(p.QualityMaintenanceVault(), MaintenancePending)
	if err := os.WriteFile(pending, []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.previousSlots()[1].history(ctx, CleanQuality); err == nil {
		t.Fatal("previous transaction still active")
	}
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.QualityNext(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.previousSlots()[1].history(ctx, CleanQuality); err == nil {
		t.Fatal("overlooked previous staging")
	}
}
