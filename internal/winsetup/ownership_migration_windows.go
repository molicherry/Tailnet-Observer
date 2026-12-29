//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// A single selection, a single child invocation and a single committed
// record. This value is reset for every inspection, including diagnostics.
type migrationOwnership struct {
	version string
	paths   windowsfull.TrialPaths
	run     recordedRun
}

func (a migrationOwnership) requested() bool { return a.version != "" }

func (a migrationOwnership) accepts(i inspection) bool {
	code, _ := release.WindowsStockProduct(a.version)
	return code != "" && i.stock.FileVersion == a.version && i.choice() == preserve &&
		(i.evidence == undetermined || i.evidence == preparedOnly) && a.run == (recordedRun{})
}

func combineAvailable(ctx context.Context, r Report, payload fs.FS, fresh bool) bool {
	product, _ := release.WindowsStockProduct(r.Original)
	if !fresh || product == "" || r.Action != preserve || !hasOwnershipMSI(payload) {
		return false
	}
	if !r.Prepared {
		return true
	}
	// A pre-existing guard without the explicit receipt protocol must
	// keep its original wizard. Do not attempt the new command on it.
	p, i, e := inspect(ctx)
	return e == nil && i.evidence == preparedOnly && i.choice() == preserve &&
		samePart(ctx, payload, "Recovery", filepath.Dir(p.Recovery))
}

func (a *migrationOwnership) receive(p windowsfull.TrialPaths, run recordedRun, output []byte) error {
	want := windowsfull.OwnershipReceipt(run.id, run.version)
	if a == nil || a.version != run.version || run.phase != "committed" || want == "" ||
		p.Private == "" || a.run != (recordedRun{}) || a.paths != (windowsfull.TrialPaths{}) || string(output) != want {
		return errOwnerReceipt
	}
	a.paths, a.run = p, run
	return nil
}

func (a migrationOwnership) matches(proof ownershipEvidence) bool {
	return a.requested() && a.paths == proof.host.paths && a.paths.Private != "" &&
		proof.host.migrated && !proof.host.independent && a.run == proof.run &&
		a.run.phase == "committed" && a.run.version == a.version && windowsfull.OwnershipReceipt(a.run.id, a.version) != ""
}

var errOwnerReceipt = errors.New("fresh migration approval not verified")

type removalPreflight struct{ cause error }

func (e removalPreflight) Error() string { return "independent installation preflight failed" }
func (e removalPreflight) Unwrap() error { return e.cause }

func (a migrationOwnership) check(parent context.Context, p windowsfull.TrialPaths, i inspection) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if !a.accepts(i) {
		return removalPreflight{errChanged}
	}
	if err := checkOwnershipReboot(ctx); err != nil {
		return removalPreflight{err}
	}
	if err := stockRegistered(ctx, p, a.version); err != nil {
		return removalPreflight{err}
	}
	if err := stockClientIdle(ctx, p); err != nil {
		return removalPreflight{err}
	}
	return ctx.Err()
}

func (k Keys) afterMigration(ctx context.Context, payload fs.FS, h desktopHost, a migrationOwnership) (desktopHost, error) {
	var proof ownershipEvidence
	err := showProgress(ctx, "迁移已确认，正在核对独立安装条件", "正在复核本次确认、备份、原版安装和网络身份。检查通过后会自动接管服务并卸载原版。", func() error {
		if e := checkOwnershipReboot(ctx); e != nil {
			return e
		}
		var e error
		proof, e = k.reviewOwnership(ctx, payload, h)
		if e != nil {
			return e
		}
		if !a.matches(proof) {
			return errOwnerReceipt
		}
		return ctx.Err()
	})
	if err != nil {
		_, warn := Dialog("已保留 Full。本次未执行卸载，请勿自行移除原版。可在维护页重新检查独立安装条件。\n\n"+ownershipAdvice(err), windows.MB_ICONWARNING)
		return h, errors.Join(ErrExplained, warn)
	}
	return k.completeConversion(ctx, payload, proof)
}
