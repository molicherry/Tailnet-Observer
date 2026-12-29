//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"golang.org/x/sys/windows"
)

type flow struct {
	inspect func(context.Context) (windowsfull.TrialPaths, inspection, error)
	choose  func(context.Context, Report) (route, error)
	check   func(context.Context, windowsfull.TrialPaths, inspection) error
	info    func(context.Context, windowsfull.TrialPaths, inspection) error
	install func(context.Context, windowsfull.TrialPaths, route) error
	wizard  func(context.Context, windowsfull.TrialPaths, inspection) error
}

type notAvailable struct{ report Report }

func (e notAvailable) Error() string { return "Windows setup requirements not met" }

func (e notAvailable) explain() string {
	switch e.report.Action {
	case clean:
		return "未发现原版客户端。此安装程序不含全新安装组件，请使用经独立验签的完整安装包。"
	case preserve, resume:
		return "检测到原版或恢复目录。此安装程序不含对应的迁移组件。请使用配套的已签名程序，保留原版和备份。"
	default:
		return e.report.explanation()
	}
}

// The dedicated migration child uses exit 4 only after showing its own
// redacted result. Preserve the failure without a second, generic dialog.
var ErrExplained = errors.New("Windows wizard displayed the problem")

var (
	errRecheck      = errors.New("repeat setup inspection")
	errNeedsRestart = errors.New("restart required before private configuration")
	errChanged      = errors.New("local installation changed during review")
	errPair         = errors.New("installed kit does not match setup")
	errPriorVersion = errors.New("installed recovery does not support this original")
)

type preflightProblem struct{ cause error }

func (e preflightProblem) Error() string { return "Windows setup preflight failed" }
func (e preflightProblem) Unwrap() error { return e.cause }

func (f flow) start(ctx context.Context, keys Keys) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, i, err := f.inspect(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return notAvailable{report(i, err)}
	}
	action := i.choice()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !keys.supports(action) {
		return notAvailable{report(i, nil)}
	}
	chosen, err := f.choose(ctx, report(i, nil))
	if err != nil || chosen == "" {
		return err
	}
	if chosen == recheck {
		return errRecheck
	}
	if chosen != action && !(chosen == details && (action == preserve || action == resume)) || ctx.Err() != nil {
		return errPackage
	}
	// Do not silently change operations if the installation changed while
	// the user was deciding. The MSI and trial also repeat their own checks.
	next, after, err := f.inspect(ctx)
	if err != nil || ctx.Err() != nil || p != next || i != after {
		return errChanged
	}
	if chosen == details {
		if err := f.info(ctx, p, i); err != nil {
			return err
		}
		return errRecheck
	}
	if action == resume {
		return f.wizard(ctx, p, i)
	}
	if action == preserve {
		if err := f.check(ctx, p, i); err != nil {
			return preflightProblem{err}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if i.evidence == preparedOnly {
			return f.wizard(ctx, p, i)
		}
	}
	if err := f.install(ctx, p, action); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if action == preserve {
		return f.wizard(ctx, p, i)
	}
	return nil
}

type generation string

const (
	currentKit  generation = ""
	previousKit generation = "Previous"
	stableKit   generation = "Stable"
	guard25d    generation = "25d"
	guard25e    generation = "25e"
)

func (k Keys) operator(ctx context.Context, lock *windowsfull.TrialLock, p windowsfull.TrialPaths, i inspection, payload fs.FS) (generation, error) {
	dir := filepath.Dir(p.Recovery)
	if samePart(ctx, payload, "Recovery", dir) {
		if lock.VerifyWizard(ctx, dir, public(k.Migration)) != nil || !samePart(ctx, payload, "Recovery", dir) {
			return currentKit, errPair
		}
		return currentKit, nil
	}
	if i.evidence == journalPresent && (p == p.RecoverySlot(false) || p.UsesRefreshRecovery()) &&
		windowsfull.ManifestDigest(ctx, dir) == windowsupdate.RestoredRecovery {
		return guard25d, k.pin25d(ctx, lock, dir)
	}
	// 25e and 25f installed the same signed operator. Keep those
	// transactions on their original operator, including the v2 slot
	// activated after an independently verified 25d rollback.
	if (i.evidence == journalPresent || i.evidence == preparedOnly) &&
		(p == p.RecoverySlot(p.UsesUpdatedRecovery()) || p.UsesRefreshRecovery()) &&
		windowsfull.ManifestDigest(ctx, dir) == prior25eRecovery {
		if lock.VerifyWizard(ctx, dir, public(k.Migration)) != nil || windowsfull.ManifestDigest(ctx, dir) != prior25eRecovery {
			return guard25e, errPair
		}
		return guard25e, nil
	}
	if p.UsesUpdatedRecovery() || (i.evidence != preparedOnly && i.evidence != journalPresent) {
		return currentKit, errPair
	}
	kind, err := k.prior(ctx, lock, dir, payload)
	if err == nil && kind == previousKit && i.evidence == preparedOnly && !release.PreviousWindowsOriginal(i.stock.FileVersion) {
		return kind, errPriorVersion
	}
	return kind, err
}

func (k Keys) prior(ctx context.Context, lock *windowsfull.TrialLock, dir string, payload fs.FS) (generation, error) {
	for _, kind := range []generation{previousKit, stableKit} {
		part := string(kind) + "Recovery"
		if !samePart(ctx, payload, part, dir) {
			continue
		}
		verify := lock.VerifyPreviousWizard
		if kind == stableKit {
			verify = lock.VerifyStableWizard
		}
		if verify(ctx, dir, public(k.Migration)) != nil || !samePart(ctx, payload, part, dir) {
			return currentKit, errPair
		}
		return kind, nil
	}
	return currentKit, errPair
}

func (k Keys) wizard(ctx context.Context, p windowsfull.TrialPaths, i inspection, payload fs.FS, a *migrationOwnership) (err error) {
	if i.transferInProgress || i.ownership != productMissing || i.originalUnavailable ||
		registration(release.WindowsOwnerProduct) != productMissing || windowsfull.TrialLocation(ctx, ownershipStage(p), true) != "missing" {
		return errOwnership
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	dir := filepath.Dir(p.Recovery)
	previous, err := k.operator(ctx, &lock, p, i, payload)
	if err != nil {
		return err
	}
	// Never fall through to the previous wizard to start a new trial. An
	// old run is owned by its old operator until explicitly handed over.
	if previous == guard25d {
		return errPriorRun
	}
	args := []string{"windows", "wizard"}
	// Do not start or keep a different Full build. Missing or damaged
	// candidate files should not disable an authentic recovery operator.
	if !k.matchFull(ctx, &lock, p, payload, previous) {
		if i.evidence != journalPresent {
			return errPair
		}
		args = append(args, "--restore-only")
	}
	if a.requested() {
		if len(args) != 2 || previous != currentKit || !a.accepts(i) ||
			recoveryFiles(ctx, p.Private) != preparedOnly || windowsfull.TrialLocation(ctx, filepath.Join(p.Private, "trial.record"), false) != "missing" {
			return errOwnerReceipt
		}
		args = append(args, "--prepare-independent")
	}
	// No operator decisions, credentials or identifiers on the command line.
	child := exec.CommandContext(ctx, p.Recovery, args...)
	child.Dir = dir
	if !a.requested() {
		return runMigrationWizard(child)
	}
	var out statusBuffer
	defer clear(out.b[:])
	if err := migrationChild(child, &out); err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	run := readRecordedRun(check, p)
	if out.n == 0 && run.phase != "committed" {
		// A negative answer or a verified rollback produces no receipt.
		return ctx.Err()
	}
	if check.Err() != nil {
		return errOwnerReceipt
	}
	return a.receive(p, run, out.b[:out.n])
}

// The child is the pinned operator above. Only its documented failure exit
// can supply a diagnostic. Any other result keeps the normal exit semantics.
func runMigrationWizard(child *exec.Cmd) error {
	var out statusBuffer
	defer clear(out.b[:])
	return migrationChild(child, &out)
}

func migrationChild(child *exec.Cmd, out *statusBuffer) error {
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	child.Stdout = out
	err := child.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 4 {
		return explainedWizardError(out.b[:out.n])
	}
	return err
}

func explainedWizardError(output []byte) error {
	if notice, ok := windowsfull.ParseWizardNotice(output); ok {
		return errors.Join(ErrExplained, notice)
	}
	return ErrExplained
}

func (k Keys) matchFull(ctx context.Context, lock *windowsfull.TrialLock, p windowsfull.TrialPaths, payload fs.FS, kind generation) bool {
	if kind == guard25e {
		if windowsfull.ManifestDigest(ctx, filepath.Dir(p.Recovery)) != prior25eRecovery {
			return false
		}
		if p.UsesUpdatedRecovery() {
			base := filepath.Dir(p.RecoverySlot(false).Recovery)
			if windowsfull.ManifestDigest(ctx, base) == windowsupdate.RestoredRecovery {
				if k.pin25d(ctx, lock, base) != nil {
					return false
				}
			} else {
				old, e := k.prior(ctx, lock, base, payload)
				return e == nil && k.matchFull(ctx, lock, p.RecoverySlot(false), payload, old)
			}
		}
		_, _, err := lock.VerifyPreservedTrial(ctx, p, public(k.Migration))
		return err == nil && windowsfull.ManifestDigest(ctx, p.FullDir) == windowsupdate.RestoredFull &&
			samePart(ctx, payload, "Full", p.FullDir)
	}
	if p.UsesUpdatedRecovery() {
		if kind != currentKit {
			return false
		}
		dir := filepath.Dir(p.RecoverySlot(false).Recovery)
		if windowsfull.ManifestDigest(ctx, dir) == windowsupdate.RestoredRecovery {
			if k.pin25d(ctx, lock, dir) != nil || windowsfull.ManifestDigest(ctx, filepath.Dir(p.Recovery)) != targetRecovery {
				return false
			}
			kind = guard25d
		} else {
			old, err := k.prior(ctx, lock, dir, payload)
			if err != nil {
				return false
			}
			kind = old
		}
	}
	_, _, err := lock.VerifyPreservedTrial(ctx, p, public(k.Migration))
	if kind == guard25d {
		return err == nil && windowsfull.ManifestDigest(ctx, p.FullDir) == windowsupdate.RestoredFull &&
			samePart(ctx, payload, "Full", p.FullDir)
	}
	if err != nil || !samePart(ctx, payload, string(kind)+"Full", p.FullDir) {
		return false
	}
	if kind == currentKit {
		return true
	}
	if p.UsesUpdatedRecovery() {
		p = p.RecoverySlot(false)
	}
	return windowsfull.ApprovedPreparedPair(ctx, p.FullDir, filepath.Dir(p.Recovery))
}

func installerArgs(msi string, companion bool) []string {
	args := []string{"/i", msi, "/passive", "/norestart"}
	if companion {
		args = append(args, "OBSERVERDESKTOP=1")
	}
	return args
}

func (k Keys) clean(ctx context.Context, root string, companion bool) (restart bool, err error) {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return false, err
	}
	dir := filepath.Join(root, "Clean")
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := lock.VerifyInstaller(ctx, dir, public(k.Installer)); err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(sys, "msiexec.exe"), installerArgs(filepath.Join(dir, windowsfull.InstallerName), companion)...)
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return false, err
		}
		if exit.ExitCode() != 3010 {
			return false, installerExit(exit.ExitCode())
		}
		return true, nil
	}
	return false, nil
}

func (k Keys) install(parent context.Context, p windowsfull.TrialPaths, action route, payload fs.FS) error {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	var restart bool
	err := withStage(ctx, filepath.Dir(p.FullDir), func(stage string) error {
		if err := stageFiles(ctx, payload, stage, action, k, newDir); err != nil {
			return err
		}
		next, i, err := inspect(ctx)
		if err != nil || next != p || i.choice() != action || i.evidence != undetermined {
			return errChanged
		}
		if action == clean {
			// Let the Windows Installer service finish its own transaction.
			_, companion := desktopPayload(payload)
			restart, err = k.clean(parent, stage, companion)
			return err
		}
		return publish(ctx, stage, p, newDir)
	})
	if err != nil || action != clean {
		return err
	}
	if _, ok := desktopPayload(payload); ok && !restart {
		return nil
	}
	// Release installer handles and remove the staging directory before
	// waiting for the user to dismiss the final page.
	_, err = showSteps(parent, completedInstall(restart))
	if err == nil && restart {
		return errNeedsRestart
	}
	return err
}

// Run executes only in the elevated setup process. All signers are
// pinned at build time. Verify the outer release as well as the inner kits.
func Run(ctx context.Context, payload fs.FS, keys Keys) (err error) {
	if !keys.Valid() {
		return errPackage
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errLaunchAdmin
	}
	exe, err := os.Executable()
	if err != nil {
		return errLaunchFile
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := pinLauncher(ctx, &lock, exe, keys); err != nil {
		return err
	}
	var trace attemptTrace
	var checks diagnosticLog
	logNow := func(c context.Context) error {
		return showLog(c, func(child context.Context) diagnosticView {
			return keys.collect(child, payload, trace)
		})
	}
	_, includesDesktop := desktopPayload(payload)
	var initial desktopHost
	for includesDesktop {
		if host, checkErr := keys.verifiedHost(ctx, payload); checkErr == nil {
			initial = host
			again, e := keys.offerDesktop(ctx, payload, host, false, migrationOwnership{}, logNow, &trace)
			if !again || e != nil {
				return e
			}
			break
		} else if kind, managed := managedRoute(payload); managed {
			err = keys.offerUpdate(ctx, payload, originFor(kind), kind, logNow, &trace)
		} else if keys.refreshAvailable(ctx, payload) {
			err = keys.offerUpdate(ctx, payload, retainedUpdate, "", logNow, &trace)
		} else {
			break
		}
		if !errors.Is(err, errRecheck) || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
	}
	var completed route
	var adoption migrationOwnership
	// Returning from the installed desktop page goes straight to the
	// unselected list. It must never invoke the recovery operator.
	repeat := initial.migrated
	show := func(c context.Context, r Report, unavailable string) (route, error) {
		s := newSetupSteps(r, false, unavailable)
		s.canAdopt = combineAvailable(c, r, payload, includesDesktop && !initial.migrated && unavailable == "")
		if repeat {
			s.page = methodStep
		}
		choice, e := showSteps(c, s)
		if e == nil && choice == preserveAndAdopt {
			if !s.canAdopt || s.eligible != preserve {
				return "", errChanged
			}
			adoption = migrationOwnership{version: r.Original}
			choice = preserve
		}
		if e == nil && choice == details && (s.eligible == clean || s.eligible == blocked) {
			// Read-only inspection is available even when no migration
			// operator can run. Never pass it to the MSI action.
			return recheck, logNow(c)
		}
		return choice, e
	}
	f := flow{
		inspect: inspect,
		choose: func(ctx context.Context, r Report) (route, error) {
			return show(ctx, r, "")
		},
		check: func(c context.Context, p windowsfull.TrialPaths, i inspection) error {
			trace.add(stepChecked)
			if err := checks.checkPreserve(c, p, i); err != nil {
				return err
			}
			if adoption.requested() {
				return adoption.check(c, p, i)
			}
			return nil
		},
		info: func(c context.Context, _ windowsfull.TrialPaths, _ inspection) error {
			return logNow(c)
		},
		install: func(c context.Context, p windowsfull.TrialPaths, r route) error {
			if r == clean {
				trace.add(stepClean)
			} else {
				trace.add(stepStage)
			}
			e := keys.install(c, p, r, payload)
			if e == nil && r == clean {
				completed = clean
			}
			return e
		},
		wizard: func(c context.Context, p windowsfull.TrialPaths, i inspection) error {
			if i.evidence == journalPresent {
				var e error
				p, e = keys.prepareRestored(c, p, i, payload, &trace)
				if e != nil {
					return e
				}
			}
			if i.evidence == preparedOnly {
				var e error
				p, e = keys.prepareRecovery(c, p, i, payload, checks.revised, &trace)
				if e != nil {
					return e
				}
			}
			trace.add(stepWizard)
			e := keys.wizard(c, p, i, payload, &adoption)
			if e == nil && !initial.migrated {
				completed = preserve
			}
			return e
		},
	}
	for ; ; repeat = true {
		checks = diagnosticLog{}
		adoption = migrationOwnership{}
		completed = ""
		err = f.start(ctx, keys)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && includesDesktop && completed != "" {
			host, e := keys.verifiedHost(ctx, payload)
			if e == nil && host.migrated == (completed == preserve) {
				_, e = keys.offerDesktop(ctx, payload, host, true, adoption, logNow, &trace)
				return e
			}
			if adoption.run.phase == "committed" {
				_, warn := Dialog("已收到本次迁移确认，但无法再次核实 Full。未执行卸载。请保留原版与备份并核对连接。", windows.MB_ICONWARNING)
				return errors.Join(ErrExplained, warn)
			}
			// A canceled migration may leave the original running. It is
			// never an implicit request to install or to register anything.
			if completed == clean {
				return desktopProblem(e)
			}
		}
		var unavailable notAvailable
		switch {
		case errors.Is(err, errNeedsRestart):
			return nil
		case errors.Is(err, errRecheck):
			continue
		case errors.As(err, &unavailable):
			choice, e := show(ctx, unavailable.report, unavailable.explain())
			if e != nil {
				return errors.Join(err, e)
			}
			if choice == recheck {
				continue
			}
			return ErrExplained
		default:
			if err == nil || errors.Is(err, errDialog) {
				return err
			}
			// Never retry a failed command from the log. Return to a
			// fresh inspection even if a previous operator only provided
			// a redacted failure category.
			trace.failure(err, checks)
			if e := logNow(ctx); e != nil {
				return errors.Join(err, e)
			}
			// Require an entirely new selection after inspection.
			continue
		}
	}
}
