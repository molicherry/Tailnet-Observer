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
