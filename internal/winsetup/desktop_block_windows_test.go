//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDesktopHoldNoticeAndRetry(t *testing.T) {
	reasons := []error{desktopStarting, desktopInteractive, desktopChanged, desktopTray,
		desktopWindow, desktopExiting, desktopImage, desktopAgent, errDesktopSession, errDesktopBusy, desktopUnresponsive,
		duplicateClients(3), checkProcessList, checkProcessImage, checkSession, otherSession, checkOwner, otherOwner,
		elevatedClient, clientDisappeared, checkOldDesktop, checkFullHost}
	codes := make(map[string]bool)
	for _, reason := range reasons {
		const secret = "private-window-title"
		err := errors.Join(reason, errors.New(secret))
		n, ok := desktopAdvice(err)
		if !ok || n.title == "" || n.help == "" || !strings.HasPrefix(n.code, "MON") || codes[n.code] {
			t.Fatal("missing or ambiguous reason", reason)
		}
		codes[n.code] = true
		if code, detail := managedAdvice(errors.Join(errUpdateStopped, err)); code != "UPD13" || detail != n.detail() {
			t.Fatal("core update lost desktop diagnostic", reason)
		}
		t.Run(n.code, func(t *testing.T) {
			var trace attemptTrace
			runs, questions, logs := 0, 0, 0
			err := withDesktopRetry(t.Context(), &trace, func() error {
				runs++
				if runs == 1 {
					return err
				}
				return nil
			}, func(_ context.Context, s setupSteps) (route, error) {
				questions++
				if s.notice != n || !s.canCheck() || !s.warning() || s.canReviewConversion() || s.updatePage() ||
					s.page != desktopRetryStep || !strings.Contains(s.text().next, "重试更新") ||
					strings.Contains(s.text().footer, "MON14") || strings.Contains(s.text().footer, "开始菜单") ||
					!strings.Contains(n.detail(), n.code) || s.panels()[0].title != n.title ||
					strings.Contains(s.panels()[0].title, n.code) || s.panels()[0].note != n.help || runs != 1 {
					t.Fatal("incorrect retry page", n.code)
				}
				if n.code == "MON15" && (!strings.Contains(n.title, "3 个桌面进程") ||
					!strings.Contains(n.help, "保存工作") || !strings.Contains(n.help, "断开远程桌面") ||
					!strings.Contains(s.panels()[1].note, "无需先打开旧客户端") ||
					!strings.Contains(s.text().footer, "无需退出 Tailscale 账号")) {
					t.Fatal("missing multi-process recovery guidance")
				}
				if questions == 1 {
					return details, nil
				}
				action, close := s.next()
				if !close || action != recheck {
					t.Fatal("incorrect action")
				}
				s.preview = true
				if action, _ := s.next(); action != "" || s.canCheck() {
					t.Fatal("preview granted a write")
				}
				return recheck, nil
			}, func(context.Context) error {
				logs++
				var log diagnosticLog
				log.history(trace)
				out := strings.Join(log.lines, " ")
				if !log.priorFailure || !strings.Contains(out, n.detail()) || strings.Contains(out, secret) {
					t.Fatal("missing or unsafe failure detail")
				}
				return nil
			})
			if err != nil || questions != 2 || logs != 1 || runs != 2 || len(trace) != 1 {
				t.Fatal("diagnostics retried or changed action", err)
			}
		})
	}
}

func TestDesktopRetryRequiresExplicitChoice(t *testing.T) {
	for _, tc := range []struct {
		reason error
		choice route
		want   error
		asked  bool
	}{
		{desktopWindow, "", ErrExplained, true},
		{desktopWindow, switchUpdate, errDialog, true},
		{desktopImage, configure, errDialog, true},
		{errDesktop, recheck, errDesktop, false},
		{errors.Join(desktopAgent, errPackage), recheck, errPackage, false},
		{errors.Join(desktopAgent, errDialog), recheck, errDialog, false},
		{errors.Join(desktopImage, errChanged), recheck, errChanged, false},
	} {
		var trace attemptTrace
		runs, asked := 0, false
		err := withDesktopRetry(t.Context(), &trace, func() error {
			runs++
			if runs > 1 {
				t.Fatal("unapproved retry")
			}
			return tc.reason
		}, func(context.Context, setupSteps) (route, error) {
			asked = true
			return tc.choice, nil
		}, nil)
		if !errors.Is(err, tc.want) || runs != 1 || asked != tc.asked {
			t.Fatal("unsafe retry", tc.choice, err)
		}
	}
}

func TestDesktopPresenceKeepsWindowAndTraySeparate(t *testing.T) {
	for _, tc := range []struct {
		pair    clientWindows
		visible bool
		want    string
	}{
		{clientWindows{main: 1, tray: 2}, true, "均在"},
		{clientWindows{main: 1, tray: 2}, false, "主窗口已隐藏，检测到托盘窗口"},
		{clientWindows{main: 1}, false, "主窗口已隐藏，未检测到托盘窗口"},
		{clientWindows{main: 1}, true, "主窗口仍在，未检测到托盘窗口"},
		{clientWindows{tray: 2}, false, "未检测到主窗口"},
		{clientWindows{}, false, "未检测到主窗口和托盘窗口"},
		{clientWindows{main: 1, interactive: true}, true, "主窗口正忙"},
	} {
		if got := describeDesktop(tc.pair, tc.visible); !strings.Contains(got, tc.want) {
			t.Fatalf("want %q in %q", tc.want, got)
		}
	}
}

func TestRecheckOldReleaseAfterLateReader(t *testing.T) {
	for _, mode := range []string{"release", "changed", "permanent"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{desktopExe, "observer-agent-full.exe"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := idleDesktop(dir); err != nil {
				t.Fatal(err)
			}
			reader, err := os.Open(filepath.Join(dir, desktopExe))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			closed := make(chan error, 1)
			if mode == "permanent" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 180*time.Millisecond)
				defer stop()
				defer func() {
					if e := reader.Close(); e != nil {
						t.Error(e)
					}
				}()
			}
			verified := 0
			check := func(c context.Context, path string) (string, error) {
				verified++
				if path != dir || c.Err() != nil {
					t.Fatal("invalid verification")
				}
				if verified == 1 && mode != "permanent" {
					time.AfterFunc(170*time.Millisecond, func() { closed <- reader.Close() })
				} else if verified > 1 && mode == "changed" {
					return "24a", nil
				}
				return "24b", nil
			}
			err = verifyIdleRelease(ctx, dir, "24b", check)
			if mode == "permanent" {
				if !errors.Is(err, desktopImage) || verified != 1 {
					t.Fatal("persistent conflict", err, verified)
				}
				return
			}
			if e := <-closed; e != nil {
				t.Fatal(e)
			}
			if verified < 2 || mode == "changed" && !errors.Is(err, errDesktop) || mode == "release" && err != nil {
				t.Fatal("must re-authenticate after the lock clears", err, verified)
			}
		})
	}
}

func TestDesktopFileReleaseIsSeparateFromProcessExit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason desktopBlock
	}{{desktopExe, desktopImage}, {"observer-agent-full.exe", desktopAgent}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range []string{desktopExe, "observer-agent-full.exe"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte("unchanged"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			held, err := os.Open(filepath.Join(dir, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if held != nil {
					if err := held.Close(); err != nil {
						t.Error(err)
					}
				}
			}()
			if err := idleDesktop(dir); !errors.Is(err, tc.reason) {
				t.Fatal("incorrect file", err)
			}
			wait, done := context.WithTimeout(t.Context(), 170*time.Millisecond)
			defer done()
			if err := waitDesktopIdle(wait, dir); !errors.Is(err, tc.reason) || wait.Err() == nil {
				t.Fatal("did not hold until timeout", err)
			}
			released := make(chan error, 1)
			go func(f *os.File) {
				time.Sleep(150 * time.Millisecond)
				released <- f.Close()
			}(held)
			held = nil
			retry, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := waitDesktopIdle(retry, dir); err != nil {
				t.Fatal("failed to recover", err)
			}
			if err := <-released; err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{desktopExe, "observer-agent-full.exe"} {
				if b, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(b) != "unchanged" {
					t.Fatal("release check changed file")
				}
			}
		})
	}
	if err := waitDesktopIdle(t.Context(), t.TempDir()); !errors.Is(err, errDesktop) {
		t.Fatal("missing file treated as transient")
	}
}
