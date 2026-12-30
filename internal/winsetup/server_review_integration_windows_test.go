//go:build windows && amd64 && integration && observer_setup_serverlab && observer_setup_ui && observer_stock_revision

package winsetup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// A disposable Go integration test. It is excluded from setup, the guard
// and every customer payload. All pins come from the build operator.
var (
	labSetupKey, labMigrationKey, labImageDigest string
	labManifestDigest, labArchiveDigest          string
	labPrefix                                    = flag.String("host-lab", "", "basename of the adjacent test volumes")
	labArchive                                   = flag.String("archive-sha256", "", "reviewed test archive")
	labSource                                    = flag.String("offline-source", "", "local rehearsal using an archived, signed pair")
)

func labDigest(data []byte) string {
	v := sha256.Sum256(data)
	return hex.EncodeToString(v[:])
}

func unpackServerReview(t *testing.T, dir, base string) {
	t.Helper()
	if !regexp.MustCompile(`^observer-check-[a-z0-9]{1,8}-[a-f0-9]{10}$`).MatchString(*labPrefix) ||
		*labArchive != labArchiveDigest || !strings.HasSuffix(*labPrefix, labManifestDigest[:10]) {
		t.Fatal("unrecognized volumes")
	}
	var buf bytes.Buffer
	// Keep the same 160 MiB review limit while staying below the
	// transfer gateway's observed timeout for 16 MiB volumes.
	const size = 8 << 20
	for i := 0; i < (160<<20)/size; i++ {
		path := filepath.Join(dir, fmt.Sprintf("%s.part%02d", *labPrefix, i))
		if windowsfull.TrialLocation(t.Context(), path, false) != "present" {
			t.Fatal("bad volume", i)
		}
		part, err := os.Open(path)
		if err != nil {
			t.Fatal("cannot open volume")
		}
		n, err := io.Copy(&buf, io.LimitReader(part, size+1))
		if errors.Join(err, part.Close()) != nil || n == 0 || n > size {
			t.Fatal("invalid transfer size")
		}
		if n < size || labDigest(buf.Bytes()) == *labArchive {
			break
		}
	}
	if labDigest(buf.Bytes()) != *labArchive {
		t.Fatal("archive changed")
	}
	archive, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal("unreadable archive")
	}
	allow := map[string]bool{"Client/" + windowsfull.SetupName: true, "Sample/Service": true}
	for _, part := range []string{"Full", "PreviousFull", "PreviousRecovery", "Recovery"} {
		for _, file := range []string{release.Manifest, release.Signature} {
			allow[part+"/"+file] = true
		}
	}
	for _, member := range []string{"observer-migrate.exe", "BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt", "WinIO-LICENSE.txt", release.Sums} {
		allow["Recovery/"+member] = true
	}
	if len(archive.File) != len(allow) {
		t.Fatal("bad review inventory")
	}
	r, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal("review root")
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error("review root close")
		}
	}()
	var total int64
	for _, member := range archive.File {
		if !allow[member.Name] || !fs.ValidPath(member.Name) || !member.Mode().IsRegular() || member.UncompressedSize64 > 180<<20 {
			t.Fatal("unknown member")
		}
		delete(allow, member.Name)
		name := filepath.FromSlash(member.Name)
		if err := r.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal("unsafe destination")
		}
		dst, err := r.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal("member create")
		}
		src, err := member.Open()
		if err != nil {
			if e := dst.Close(); e != nil {
				t.Error("close")
			}
			t.Fatal("member open")
		}
		n, err := io.Copy(dst, io.LimitReader(src, int64(member.UncompressedSize64)+1))
		total += n
		if errors.Join(err, src.Close(), dst.Close()) != nil || n != int64(member.UncompressedSize64) || total > 240<<20 {
			t.Fatal("member validation")
		}
	}
	if len(allow) != 0 {
		t.Fatal("incomplete review")
	}
}

func verifyLabCustomer(t *testing.T, base string, k Keys, pins *windowsfull.TrialLock) string {
	t.Helper()
	target := filepath.Join(base, "Client", windowsfull.SetupName)
	if err := pins.VerifySetupFile(t.Context(), target, public(k.Setup)); err != nil {
		t.Fatal("customer signature rejected")
	}
	f, err := os.Open(target)
	if err != nil {
		t.Fatal("customer image not open")
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if errors.Join(err, f.Close()) != nil || hex.EncodeToString(h.Sum(nil)) != labImageDigest {
		t.Fatal("customer digest mismatch")
	}
	// The authorized volume names are derived from the signed release
	// manifest, so their identities can be fixed before the final signing.
	// Check the whole archive, final image and signed manifest independently.
	z, e := zip.OpenReader(target)
	if e != nil {
		t.Fatal("signed manifest unavailable")
	}
	defer func() {
		if z.Close() != nil {
			t.Error("manifest reader close")
		}
	}()
	count := 0
	for _, item := range z.File {
		if item.Name != release.Manifest {
			continue
		}
		count++
		input, e := item.Open()
		if e != nil {
			t.Fatal("manifest read")
		}
		body, e := io.ReadAll(io.LimitReader(input, 513))
		if errors.Join(e, input.Close()) != nil || len(body) > 512 || labDigest(body) != labManifestDigest {
			t.Fatal("wrong release manifest")
		}
	}
	if count != 1 {
		t.Fatal("ambiguous release manifest")
	}
	*resourcePath = target
	*stockImage = filepath.Join(base, "Sample", "Service")
	for _, test := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"stock-image", TestOfficialStockImage}, {"wizard-resources", TestSetupDialogResource}, {"diagnostic-resources", TestDiagnosticResource},
		{"measured-revision", TestAuthenticatedStockRevision}, {"changed-evidence", TestDiagnosticDriftAndIncompleteEvidence},
		{"lock-sequence", TestRecoveryUpdateLockSequence}, {"protected-evidence", TestRecoveryUpdateProtectsEvidence},
		{"guard-interruptions", TestGuardInterrupted}, {"guard-failures", TestGuardFailure}, {"guard-resume", TestGuardResume},
	} {
		if !t.Run(test.name, test.run) {
			t.FailNow()
		}
	}
	return target
}

func replayPrepared(t *testing.T, k Keys, base string, from windowsfull.TrialPaths, live bool) {
	t.Helper()
	ctx := t.Context()
	payload := os.DirFS(base)
	p := windowsfull.TrialPaths{FullDir: filepath.Join(base, "FullSample"), Private: filepath.Join(base, "EmptyVault")}.RecoverySlot(false)
	var auth windowsfull.TrialLock
	defer func() {
		if err := auth.Close(); err != nil {
			t.Error("fixture handles")
		}
	}()
	kind, e := k.prior(ctx, &auth, filepath.Dir(from.Recovery), payload)
	if e != nil || kind != previousKit || !k.matchFull(ctx, &auth, from, payload, kind) {
		t.Fatal("source pair rejected")
	}
	for _, m := range []struct{ src, dst string }{
		{from.FullDir, p.FullDir}, {filepath.Dir(from.Recovery), filepath.Dir(p.Recovery)},
	} {
		if err := os.Mkdir(m.dst, 0700); err != nil {
			t.Fatal("isolated fixture create")
		}
		if err := CopyPart(ctx, os.DirFS(m.src), m.dst); err != nil {
			t.Fatal("signed fixture copy")
		}
	}
	if err := os.Mkdir(p.Private, 0700); err != nil {
		t.Fatal("fixture vault")
	}
	i := observed(preserve)
	i.stock.Workstation, i.stock.ServerX64 = true, false
	i.stock.FileVersion = "1.106.6"
	i.stock.Destination, i.private, i.recovery = "present", "present", "present"
	i.evidence, i.noGuard, i.supplement = recoveryFiles(ctx, p.Private), true, "missing"
	if i.evidence != preparedOnly || i.choice() != preserve {
		t.Fatal("wrong route for prepared stock")
	}
	a, b := localFixture(t, msi1066Stamp), localFixture(t, msi1066Stamp)
	var report diagnosticLog
	report.machine(i, 26300, true)
	report.measuredLive(a, b, "1.106.6", msi1066Service, time.Now())
	report.explainRevision("1.106.6", msi1066Service, a, b)
	report.recovery(ctx, k, p, i, payload)
	out := report.view(time.Now()).text
	assertSafe(t, out)
	for _, item := range []string{"[提示] PLAN  已有准备组件", "[通过] VER02", "[提示] VER03", "[通过] KIT01", "[通过] KIT02", "[提示] KIT04"} {
		if report.first != nil || !strings.Contains(out, item) {
			t.Fatal("prepared diagnostic failed", item)
		}
	}
	// Simulate the presence decision independently of the real SCM.
	// A synthetic fixture must never point at the production service.
	for _, absent := range []bool{true, false} {
		i.noGuard = absent
		if required, e := k.needsUpdate(ctx, p, i, payload, report.revised); e != nil || !required || i.choice() != preserve {
			t.Fatal("upgrade not offered for prepared stock")
		}
	}
	var reject diagnosticLog
	reject.measuredLive(a, b, "1.106.6", strings.Repeat("0", 64), time.Now())
	if !errors.Is(reject.first, errRuntimeStamp) {
		t.Fatal("unmeasured revision accepted")
	}
	next := p.RecoverySlot(true)
	if live {
		admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			t.Fatal("no admin SID")
		}
		if err := k.stageRecovery(ctx, p, admin, payload); err != nil {
			t.Fatalf("isolated staging rejected (%T)", err)
		}
		if err := k.stageRecovery(ctx, p, admin, payload); !errors.Is(err, errChanged) {
			t.Fatal("slot overwrite accepted")
		}
		if k.pinUpdate(ctx, &auth, p, admin, payload) != nil {
			t.Fatal("staged update failed signature or permissions")
		}
	} else {
		dest := filepath.Dir(next.Recovery)
		if os.Mkdir(dest, 0700) != nil || CopyPart(ctx, os.DirFS(filepath.Join(base, "Recovery")), dest) != nil {
			t.Fatal("local rehearsal copy")
		}
	}
	var after windowsfull.TrialLock
	defer func() {
		if err := after.Close(); err != nil {
			t.Error("new fixture handles")
		}
	}()
	gen, e := k.operator(ctx, &after, next, i, payload)
	if e != nil || gen != currentKit || !k.matchFull(ctx, &after, next, payload, gen) {
		t.Fatal("updated recovery cannot use prior signed pair")
	}
	i.supplement = windowsfull.TrialLocation(ctx, filepath.Dir(next.Recovery), true)
	if i.supplement != "present" {
		t.Fatal("updated slot missing")
	}
	if files, e := os.ReadDir(p.Private); e != nil || len(files) > 0 {
		t.Fatal("journal created")
	}
	if err := os.WriteFile(filepath.Join(p.Private, "trial.record"), []byte("synthetic"), 0600); err != nil {
		t.Fatal("fixture record")
	}
	i.evidence = recoveryFiles(ctx, p.Private)
	if i.choice() != resume || needsNewOperator(i, kind, true) {
		t.Fatal("existing record exposed for upgrade")
	}
	t.Log("VER02 VER03 KIT02 KIT04, wrong digest, previous pair and existing-record exclusion passed")
}

type hostEvidence struct {
	paths      windowsfull.TrialPaths
	inspection inspection
	full       string
	guard      guardState
}

// Request query rights only. Never open either real service for change.
func inspectHostLab(t *testing.T) hostEvidence {
	t.Helper()
	ctx := t.Context()
	p, i, err := inspect(ctx)
	if err != nil || !windows.GetCurrentProcessToken().IsElevated() || !i.stock.ServerX64 || i.choice() != resume || i.evidence != journalPresent || p.UsesUpdatedRecovery() || i.supplement != "missing" {
		t.Fatal("expected a server with a pre-existing journal and one recovery slot")
	}
	if !p.RunningFull(ctx) || p.RecoveryActivity(ctx) != "running" {
		t.Fatal("running processes not verified")
	}
	mgrHandle, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		t.Fatal("SCM read")
	}
	defer func() {
		if windows.CloseServiceHandle(mgrHandle) != nil {
			t.Error("SCM close")
		}
	}()
	serviceName, err := windows.UTF16PtrFromString("Tailscale")
	if err != nil {
		t.Fatal("invalid stock service name")
	}
	h, err := windows.OpenService(mgrHandle, serviceName, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		t.Fatal("VPN query")
	}
	s := mgr.Service{Name: "Tailscale", Handle: h}
	state, read := s.Query()
	if errors.Join(read, s.Close()) != nil || state.ProcessId == 0 {
		t.Fatal("unconfirmed VPN instance")
	}
	_, full, err := p.Processes(ctx, state.ProcessId, true)
	if err != nil || full == "" {
		t.Fatal("cannot attest Full process pair")
	}
	var guard guardState
	err = withGuard(ctx, false, func(s *mgr.Service) error {
		var e error
		guard, e = (nativeGuard{p: p, service: s}).snapshot(ctx)
		return e
	})
	if err != nil || !guard.ready(false) {
		t.Fatal("guard configuration did not match its process")
	}
	return hostEvidence{p, i, full, guard}
}

func assertCommittedLog(t *testing.T, out string) {
	t.Helper()
	assertSafe(t, out)
	for _, s := range []string{"[通过] SYS02", "[提示] PLAN  发现原事务", "[提示] API00", "[提示] FULL", "[提示] GUARD  恢复服务正在运行", "[提示] REC03  " + phases["committed"], "[通过] KIT01", "[通过] KIT02"} {
		if !strings.Contains(out, s) {
			t.Fatal("missing committed marker", s)
		}
	}
	for _, s := range []string{"[检查]", "KIT04", "[未完成]", "[通过] VER02"} {
		if strings.Contains(out, s) {
			t.Fatal("unexpected marker in existing-trial report", s)
		}
	}
}

// Exercise the actual signed client. Only our own child receives messages,
// and only diagnostics, back to the unselected methods and cancel are
// reachable. No clipboard interaction. Never click Next or Configure.
func readLabDialog(t *testing.T, target string) {
	t.Helper()
	// Reserve time for the child to exit, close the pinned files and
	// check cleanup before the outer Go test watchdog could intervene.
	until := time.Now().Add(45 * time.Second)
	if limit, ok := t.Deadline(); ok && limit.Add(-10*time.Second).Before(until) {
		until = limit.Add(-10 * time.Second)
	}
	if time.Until(until) < 5*time.Second {
		t.Fatal("insufficient time to launch and close diagnostics")
	}
	ctx, cancel := context.WithDeadline(t.Context(), until)
	defer cancel()
	cmd := exec.CommandContext(ctx, target)
	cmd.Dir = filepath.Dir(target)
	out := driveLabDialog(t, ctx, cancel, cmd)
	assertCommittedLog(t, out)
	t.Log("signed customer setup opened diagnostics and closed without installation")
}

func driveLabDialog(t *testing.T, ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd) string {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal("client did not start")
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait(); close(finished) }()
	defer func() { cancel(); <-finished }()
	owner := func(h uintptr) bool {
		var pid uint32
		tid, err := windows.GetWindowThreadProcessId(windows.HWND(h), &pid)
		return tid != 0 && err == nil && pid == uint32(cmd.Process.Pid)
	}
	enabled := func(h uintptr) bool {
		if h == 0 || !owner(h) {
			return false
		}
		on, _, _ := ui.NewProc("IsWindowEnabled").Call(h)
		return on != 0
	}
	var body, check, found uintptr
	callback := windows.NewCallback(func(h, _ uintptr) uintptr {
		if owner(h) && enabled(control(h, body)) && enabled(control(h, check)) {
			found = h
		}
		return 1
	})
	find := func(id, button uintptr) uintptr {
		body, check, found = id, button, 0
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-finished:
				t.Fatal("client ended early", id)
			case <-ctx.Done():
				t.Fatal("client dialog timeout", id)
			case <-ticker.C:
				if err := windows.EnumWindows(callback, nil); err != nil {
					t.Fatal("client window enumeration")
				}
				if found != 0 {
					return found
				}
			}
		}
	}
	click := func(h, id uintptr) {
		if !owner(h) || (id != detailsID && id != cancelID && id != backID && id != moreID) || !enabled(control(h, id)) {
			t.Fatal("unrecognized action")
		}
		ok, _, _ := ui.NewProc("PostMessageW").Call(h, 0x111, id, control(h, id))
		if ok == 0 {
			t.Fatal("dialog action failed")
		}
	}
	openMore := func() uintptr {
		page := find(headingID, moreID)
		for _, id := range []uintptr{detailsID, backID, recheckID, independentID, trayID} {
			if enabled(control(page, id)) {
				t.Fatal("maintenance option already enabled", id)
			}
		}
		click(page, moreID)
		return find(headingID, detailsID)
	}
	click(openMore(), detailsID)
	window := find(logBodyID, logRefreshID)
	read := func(h, id uintptr) string {
		edit := control(h, id)
		if !owner(h) || !owner(edit) {
			t.Fatal("unexpected control owner")
		}
		buf := make([]uint16, (64<<10)+1)
		defer clear(buf)
		var n uintptr
		ok, _, _ := ui.NewProc("SendMessageTimeoutW").Call(edit, 0x0d, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), 2, 2500, uintptr(unsafe.Pointer(&n)))
		if ok == 0 || n == 0 || n >= uintptr(len(buf)-1) {
			t.Fatal("client control unavailable", id)
		}
		return windows.UTF16ToString(buf[:n])
	}
	out := read(window, logBodyID)
	click(window, cancelID)
	if !strings.Contains(out, "[提示] MON01") || !strings.Contains(out, "[提示] MON02") {
		t.Fatal("missing verified installation or expected absent companion")
	}
	desktop := openMore()
	if read(desktop, headingID) != "Windows Full 已在运行" || read(desktop, nextID) != "安装并打开客户端(&O)" ||
		read(desktop, backID) != "迁移与恢复(&R)" || read(desktop, cancelID) != "关闭" ||
		!enabled(control(desktop, recheckID)) || read(desktop, recheckID) != "监控同步(&M)" {
		t.Fatal("missing separate desktop action")
	}
	var defaultButton uintptr
	if ok, _, _ := ui.NewProc("SendMessageTimeoutW").Call(desktop, 0x400, 0, 0, 2, 2500, uintptr(unsafe.Pointer(&defaultButton))); ok == 0 || defaultButton&0xffff != cancelID {
		t.Fatal("desktop handoff was not optional")
	}
	click(desktop, backID)
	method := find(headingID, recheckID)
	// No automatic selection after viewing the journal. A single click
	// on the default control must not be able to switch or restore.
	for _, m := range methods {
		if read(method, m.id) != m.caption(setupSteps{eligible: resume}) {
			t.Fatal("wrong route shown after diagnostics", m.id)
		}
		h := control(method, m.id)
		var checked uintptr
		if !owner(h) {
			t.Fatal("unexpected method control owner")
		}
		ok, _, _ := ui.NewProc("SendMessageTimeoutW").Call(h, 0xf0, 0, 0, 2, 2500, uintptr(unsafe.Pointer(&checked)))
		if ok == 0 || checked != 0 {
			t.Fatal("method unexpectedly checked or unconfirmed", m.id)
		}
	}
	if enabled(control(method, nextID)) {
		t.Fatal("unexpected implicit selection")
	}
	click(method, cancelID)
	if err := <-finished; err != nil || ctx.Err() != nil {
		t.Fatal("client did not exit cleanly")
	}
	return out
}

func TestServerSetupReview(t *testing.T) {
	k := Keys{Setup: labSetupKey, Migration: labMigrationKey}
	self, err := os.Executable()
	hash := regexp.MustCompile(`^[a-f0-9]{64}$`)
	if err != nil || !k.Valid() || !hash.MatchString(labImageDigest) || !hash.MatchString(labManifestDigest) || !hash.MatchString(labArchiveDigest) {
		t.Fatal("review pins required")
	}
	dir := filepath.Dir(self)
	run := func(t *testing.T, base string, source windowsfull.TrialPaths, host bool) {
		unpackServerReview(t, dir, base)
		var pins windowsfull.TrialLock
		var copyToRelease *reviewedSetup
		defer func() {
			if pins.Close() != nil {
				t.Error("customer lock close")
				return
			}
			if copyToRelease != nil {
				if err := copyToRelease.release(t.Context()); err != nil {
					t.Error("could not release the verified test copy")
				}
			}
		}()
		target := verifyLabCustomer(t, base, k, &pins)
		t.Run("prepared-without-journal", func(t *testing.T) { replayPrepared(t, k, base, source, host) })
		if host {
			t.Run("committed-read-only", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				assertCommittedLog(t, k.collect(ctx, os.DirFS(base), attemptTrace{}).text)
			})
			image, err := rememberReviewCopy(base, labImageDigest)
			if err != nil {
				t.Fatal("test copy identity")
			}
			copyToRelease = &image
			t.Run("signed-setup-diagnostics", func(t *testing.T) { readLabDialog(t, target) })
		}
	}
	if *labSource != "" {
		if !filepath.IsAbs(*labSource) {
			t.Fatal("absolute signed fixture directory required")
		}
		p := windowsfull.TrialPaths{FullDir: filepath.Join(*labSource, "Full"), Recovery: filepath.Join(*labSource, "Recovery", "observer-migrate.exe")}
		run(t, t.TempDir(), p, false)
		return
	}
	if !strings.EqualFold(filepath.Clean(os.TempDir()), dir) || filepath.Base(self) != *labPrefix+".test.exe" {
		t.Fatal("unexpected host review path")
	}
	before := inspectHostLab(t)
	var stage string
	err = withStage(t.Context(), dir, func(root string) error {
		stage = root
		// Use a subtest to let withStage always return its cleanup result.
		t.Run("protected-review", func(t *testing.T) { run(t, root, before.paths, true) })
		return nil
	})
	if err != nil || stage == "" || windowsfull.TrialLocation(t.Context(), stage, true) != "missing" {
		t.Error("private stage or cleanup failure")
	}
	if inspectHostLab(t) != before {
		t.Fatal("existing service processes or installation changed")
	}
	if !t.Failed() {
		t.Log("Full service and child, guard process, existing journal route and recovery slot unchanged")
	}
}
