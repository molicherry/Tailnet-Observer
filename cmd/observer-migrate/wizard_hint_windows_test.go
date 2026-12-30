package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestWizardRefusalDistinguishesPreserveStages(t *testing.T) {
	for _, tc := range []struct {
		current     transaction
		err         error
		want, avoid string
	}{
		{transaction{}, errors.Join(errStore, windowsfull.ErrStateStartup), "Run unattended", "已恢复原版"},
		{transaction{}, errors.Join(errStore, windowsfull.ErrStateMismatch), "保护策略", "Run unattended"},
		{transaction{}, errBackup, "未进入停服阶段", "已恢复原版"},
		{transaction{ID: demoRun, Phase: restored}, errBackup, "记录显示已恢复原版", "未进入停服阶段"},
		{transaction{ID: demoRun, Phase: recovering}, errBackup, "不要重复执行回退", "已恢复原版"},
		{transaction{ID: demoRun, Phase: rescue}, errStore, "独立控制台", "已恢复原版"},
		{transaction{ID: demoRun, Phase: committing}, errStore, "交接记录", "已恢复原版"},
	} {
		got := wizardResult(tc.current, errors.Join(tc.err, errors.New("private-marker")))
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.avoid) || strings.Contains(got, "private-marker") || strings.Contains(got, demoRun) {
			t.Fatal("wrong migration guidance", got)
		}
	}
}

func TestWizardPreservesFirstFailureDuringRecovery(t *testing.T) {
	for _, tc := range []struct {
		reason error
		code   string
	}{
		{errWinFullSilent, "MIG01"},
		{errWinFullStarting, "MIG02"},
		{errPending, "MIG03"},
		{nil, "MIG04"},
		{errWinStartupConflict, "MIG04"},
		{errNative, "MIG05"},
		{errVersion, "MIG06"},
		{errStore, "MIG07"},
		{errors.New("private-marker"), "MIG08"},
		{errExpired, "MIG09"},
	} {
		first := firstIdentityFailure{reason: tc.reason}
		if first.Error() != errIdentity.Error() || !errors.Is(first, errIdentity) || errors.Is(first, errPending) {
			t.Fatal("initial inspection leaked into generic migration handling")
		}
		for _, state := range []struct {
			phase, recovery string
			extra           error
		}{
			{restored, "CHECK", nil},
			{recovering, "TIMEOUT", errors.Join(errRestore, errWinOriginalTimeout)},
			{recovering, "WAIT", errors.Join(errRestore, errNative)},
			{rescue, "CONSOLE", errors.Join(errRestore, errStore)},
		} {
			tx := transaction{ID: demoRun, Phase: state.phase}
			failure := errors.Join(first, state.extra, errState)
			msg := wizardResult(tx, failure)
			out := wizardNotice(tx, failure).Line()
			notice, ok := windowsfull.ParseWizardNotice([]byte(out))
			if !ok || notice.Trial != tc.code || notice.Recovery != state.recovery || msg != notice.Error() || !strings.Contains(msg, tc.code) {
				t.Fatalf("lost cause or confused recovery with the candidate: %s %s", tc.code, state.phase)
			}
			if strings.Contains(msg+out, "private-marker") || strings.Contains(msg+out, demoRun) || strings.Contains(msg, "已恢复原版") {
				t.Fatal("unsafe or premature recovery message")
			}
			plain := notice.Instructions()
			if plain == "" || strings.Contains(plain, tc.code) || strings.Contains(plain, "REC03") ||
				strings.Contains(plain, "private-marker") || strings.Contains(plain, demoRun) || strings.Contains(plain, "已恢复原版") {
				t.Fatal("customer guidance must explain recovery without requiring support codes")
			}
		}
	}
	if wizardNotice(transaction{Phase: restored}, nil).Line() != "" || wizardNotice(transaction{}, errPrivate).Line() != "" {
		t.Fatal("unrelated action reported a trial failure")
	}
}
