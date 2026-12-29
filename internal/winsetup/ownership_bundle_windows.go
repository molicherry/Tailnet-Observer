//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	errBundleCheck   = errors.New("unverified original bundle or cache")
	errBundlePending = errors.New("independent service verified but vendor bundle removal unconfirmed")
)

func bundleAbsent() bool {
	for _, v := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
		if !absentReg(uninstallRoot+release.WindowsStock1047Bundle, v) || !absentReg(stockUpdates, v) {
			return false
		}
	}
	return true
}

func noExternalDependents() bool {
	for _, view := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
		for _, id := range []string{release.WindowsStock1047Product, release.WindowsStock1047Bundle} {
			key := `SOFTWARE\Classes\Installer\Dependencies\` + id + `\Dependents`
			k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.ENUMERATE_SUB_KEYS|view)
			if errors.Is(err, registry.ErrNotExist) {
				continue
			}
			if err != nil {
				return false
			}
			subs, err := k.ReadSubKeyNames(-1)
			if k.Close() != nil || err != nil {
				return false
			}
			for _, name := range subs {
				if !strings.EqualFold(name, release.WindowsStock1047Bundle) && !strings.EqualFold(name, release.WindowsStock1047Product) {
					return false
				}
			}
		}
	}
	return true
}

// These are comparisons only. Never execute an ARP string, resolve an
// environment variable, or use an application path from the registry.
func vendorRegistration(path string) (ok bool) {
	const key = uninstallRoot + release.WindowsStock1047Bundle
	if path == "" || !absentReg(key, registry.WOW64_64KEY) || !noExternalDependents() {
		return false
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, key, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if err != nil {
		return false
	}
	defer func() {
		if k.Close() != nil {
			ok = false
		}
	}()
	for _, field := range [][2]string{
		{"DisplayName", "Tailscale"}, {"Publisher", "Tailscale Inc."},
		{"DisplayVersion", release.WindowsStock1047Version}, {"BundleCachePath", path},
		{"BundleProviderKey", release.WindowsStock1047Bundle},
		{"QuietUninstallString", `"` + path + `" /uninstall /quiet`},
	} {
		v, kind, err := k.GetStringValue(field[0])
		if err != nil || kind != registry.SZ || !strings.EqualFold(v, field[1]) {
			return false
		}
	}
	return optionalZero(k, "NoRemove") && optionalZero(k, "SystemComponent")
}

func checkBundle(ctx context.Context) (err error) {
	var pin windowsfull.TrialLock
	defer func() { err = errors.Join(err, pin.Close()) }()
	path, e := pin.PinStockBundle(ctx, true)
	if e != nil || !vendorRegistration(path) {
		return errBundleCheck
	}
	return ctx.Err()
}

// Burn does not participate in an existing MSI transaction. Invoke only
// its verified empty shell, never the original program during rollback.
// Release the EXE handle as soon as Windows has created the process, so
// the vendor can remove its own cache. Never try to erase ARP directly.
func removeBundle(ctx context.Context, proof ownershipEvidence) (err error) {
	if proof.run.version != release.WindowsStock1047Version || ctx.Err() != nil {
		return errBundleCheck
	}
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	path, e := pins.PinStockBundle(ctx, false)
	if e != nil || !vendorRegistration(path) || proof.checkIndependent(ctx) != nil {
		return errBundleCheck
	}
	sys, e := windows.GetSystemDirectory()
	if e != nil || ctx.Err() != nil {
		return errBundleCheck
	}
	cmd := exec.CommandContext(ctx, path, "/uninstall", "/quiet", "/norestart")
	cmd.Dir = sys
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if cmd.Start() != nil {
		return errBundleCheck
	}
	released := pins.Close()
	if cmd.Wait() != nil || released != nil {
		return errBundlePending
	}
	return ctx.Err()
}

func (proof ownershipEvidence) checkIndependent(ctx context.Context) error {
	p := proof.host.paths
	code, _ := release.WindowsStockProduct(proof.run.version)
	if code == "" || !ownerRegistered(ctx, p) || !absentReg(uninstallRoot+code, registry.WOW64_64KEY) ||
		!p.StockFilesAbsent(ctx, proof.run.version) || proof.unchangedStore(ctx) != nil {
		return errProduct
	}
	if err := stockClientIdle(ctx, p); err != nil {
		return err
	}
	_, sample, err := fullSample(ctx, p)
	if err != nil || !networkPreserved(proof.sample, sample, time.Now()) {
		return errIdentity
	}
	return ctx.Err()
}

// Never cross the transaction boundary in reverse. An uncertain result
// needs inspection. A residual shell is reported separately, even though
// the installed service is already independently owned.
type finishOwnership struct {
	independent func(context.Context) error
	absent      func() bool
	remove      func(context.Context) error
}

func (f finishOwnership) finish(ctx context.Context, version string, state ownershipResult) (ownershipResult, error) {
	if state != ownershipCommitted || ctx.Err() != nil {
		return state, errOwnership
	}
	code, _ := release.WindowsStockProduct(version)
	if code == "" || f.independent(ctx) != nil || ctx.Err() != nil {
		return ownershipUncertain, errOwnership
	}
	if f.absent() {
		return ownershipCommitted, nil
	}
	if version != release.WindowsStock1047Version {
		return ownershipUncertain, errBundleCheck
	}
	err := f.remove(ctx)
	verify, done := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer done()
	if e := f.independent(verify); e != nil {
		return ownershipUncertain, errors.Join(errOwnership, e)
	}
	if err != nil || !f.absent() {
		return ownershipBundlePending, errBundlePending
	}
	return ownershipCommitted, nil
}

func verifyResidualBundle(ctx context.Context) (err error) {
	var l windowsfull.TrialLock
	defer func() { err = errors.Join(err, l.Close()) }()
	path, e := l.PinStockBundle(ctx, false)
	if e != nil || !vendorRegistration(path) {
		return errBundleCheck
	}
	return ctx.Err()
}

func (k Keys) handleResidualBundle(parent context.Context, payload fs.FS, h desktopHost, expected *ownershipEvidence) (proof ownershipEvidence, err error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if !h.independent || !h.migrated || !windows.GetCurrentProcessToken().IsElevated() ||
		windowsfull.TrialLocation(ctx, ownershipStage(h.paths), true) != "missing" {
		return proof, errOwnerStage
	}
	if expected != nil {
		admin, e := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if e != nil {
			return proof, errHandoff
		}
		wizard, e := lockRecoveryFor(ctx, h.paths, admin, "wizard.lock", journalPresent)
		if e != nil {
			return proof, errGuardBusy
		}
		defer func() { err = errors.Join(err, wizard.Close()) }()
	}
	var l windowsfull.TrialLock
	defer func() { err = errors.Join(err, l.Close()) }()
	proof, err = k.proveInstallation(ctx, payload, h, &l, true)
	if err != nil || expected == nil {
		return proof, err
	}
	if !expected.unchanged(proof) {
		return proof, errChanged
	}
	state, err := proof.finish(ctx, ownershipCommitted)
	if state != ownershipCommitted || err != nil {
		return proof, errors.Join(err, errBundlePending)
	}
	return proof, nil
}

func (k Keys) offerBundleReview(ctx context.Context, payload fs.FS, h desktopHost) error {
	var proof ownershipEvidence
	err := showProgress(ctx, "正在核对原版登记", "检查独立安装、节点和官方安装包。检查期间不会卸载程序。", func() error {
		var e error
		proof, e = k.handleResidualBundle(ctx, payload, h, nil)
		return e
	})
	if err == nil {
		choice, e := Dialog("网络服务已由 Full 独立管理。是否让已验签的原版安装包完成剩余的卸载？\r\n\r\n不会再次迁移。请先保存工作并确认可用独立控制台。", windows.MB_YESNO|windows.MB_ICONQUESTION|windows.MB_DEFBUTTON2)
		if e != nil || choice != 6 {
			return e
		}
		err = showProgress(ctx, "正在完成原版卸载", "仅处理已核实的官方安装包。完成后会复查服务和网络。", func() error {
			_, e := k.handleResidualBundle(ctx, payload, h, &proof)
			return e
		})
	}
	if err != nil {
		_, warn := Dialog(ownershipAdvice(err), windows.MB_ICONWARNING)
		return errors.Join(ErrExplained, warn)
	}
	_, e := Dialog("已确认原版卸载完成，Full 服务、节点和网络正常。", windows.MB_ICONINFORMATION)
	return e
}

func (proof ownershipEvidence) finish(ctx context.Context, state ownershipResult) (ownershipResult, error) {
	return (finishOwnership{
		independent: proof.checkIndependent,
		absent:      bundleAbsent,
		remove:      func(c context.Context) error { return removeBundle(c, proof) },
	}).finish(ctx, proof.run.version, state)
}
