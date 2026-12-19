package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

// Compile the controller, outbound and reference receivers separately.
// The official control fixture is never linked into Mihomo or FlClash.
func buildInboundLab(ctx context.Context, work, proxy, dest string) error {
	out, err := filepath.Abs(filepath.Join(work, "tests"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	core := filepath.Join(work, "official")
	if err := pinned.StageOfficial(ctx, core); err != nil {
		return err
	}
	env := []string{"GOOS=linux", "GOARCH=amd64", "GOAMD64=v1", "CGO_ENABLED=0"}
	compile := func(dir, output string, args ...string) error {
		fmt.Println("Building", output)
		flags := []string{"test", "-c", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", filepath.Join(out, output)}
		return pinned.Run(ctx, dir, env, nil, os.Stdout, "go", append(flags, args...)...)
	}
	lab, err := filepath.Abs("test/phase3b/testdata")
	if err != nil {
		return err
	}
	receiver := filepath.Join(lab, "receiver_test.go")
	workload := filepath.Join(lab, "workload_test.go")
	if err := compile(core, "caller.test", "-tags=integration,ts_omit_logtail", filepath.Join(lab, "caller_test.go"), receiver, workload); err != nil {
		return err
	}
	target, err := filepath.Abs(filepath.Join(proxy, "adapter", "outbound", "observer_offline_inbound_test.go"))
	if err != nil {
		return err
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("unexpected upstream inbound lab")
	}
	overlay, err := filepath.Abs(filepath.Join(work, "lab-overlay.json"))
	if err != nil {
		return err
	}
	// The test plan is compiled as an additional file in the outbound
	// package. Check the package declaration and keep all upstream files intact.
	plan, err := os.ReadFile(workload)
	if err != nil {
		return err
	}
	decl := []byte("package peer_test")
	if bytes.Count(plan, decl) != 1 {
		return errors.New("unexpected lab workload package")
	}
	planFile := filepath.Join(filepath.Dir(out), "outbound_workload_test.go")
	if err := os.WriteFile(planFile, bytes.Replace(plan, decl, []byte("package outbound"), 1), 0600); err != nil {
		return err
	}
	planTarget := filepath.Join(filepath.Dir(target), "observer_offline_workload_test.go")
	if _, err := os.Lstat(planTarget); !errors.Is(err, os.ErrNotExist) {
		return errors.New("unexpected upstream lab workload")
	}
	profileTarget := filepath.Join(filepath.Dir(target), "observer_profile_inbound_test.go")
	applyTarget := filepath.Join(filepath.Dir(target), "observer_profile_apply_test.go")
	for _, f := range []string{profileTarget, applyTarget} {
		if _, err := os.Lstat(f); !errors.Is(err, os.ErrNotExist) {
			return errors.New("unexpected upstream profile lab")
		}
	}
	data, err := json.Marshal(map[string]map[string]string{"Replace": {
		target:        filepath.Join(lab, "inbound_test.go"),
		planTarget:    planFile,
		profileTarget: filepath.Join(lab, "profile_inbound_test.go"),
		applyTarget:   filepath.Join(lab, "profile_apply_test.go"),
	}})
	if err != nil {
		return err
	}
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return err
	}
	// Compare plain listeners under the same dependency graph as Mihomo,
	// first with its patched dependency, then with the untouched fork. No
	// commands run in this temporary module after the last comparison.
	fixture, err := os.ReadFile(receiver)
	if err != nil {
		return err
	}
	prefix := []byte(`"tailscale.com/`)
	if bytes.Count(fixture, prefix) != 3 {
		return errors.New("unexpected reference receiver imports")
	}
	file, err := filepath.Abs(filepath.Join(work, "reference_test.go"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(file, bytes.ReplaceAll(fixture, prefix, []byte(`"github.com/metacubex/tailscale/`)), 0600); err != nil {
		return err
	}
	referencePlan := filepath.Join(filepath.Dir(file), "reference_workload_test.go")
	if err := os.WriteFile(referencePlan, plan, 0600); err != nil {
		return err
	}
	const tags = "-tags=integration,with_gvisor,ts_omit_logtail"
	if err := compile(proxy, "hook.test", tags, file, referencePlan); err != nil {
		return err
	}
	// Only the disposable inbound test uses this metric binding correction.
	// Both reference receivers and every normal build retain the pinned code.
	if err := applyPatch(ctx, filepath.Join(work, tracks[0].dir), tracks[0].dir, "lab/0003-tcp-counter-bindings.patch"); err != nil {
		return err
	}
	const check = "TestObserverLabTCPCounterBindings"
	var result bytes.Buffer
	if err := pinned.Run(ctx, proxy, nil, nil, &result, "go", "test", "-mod=readonly", "-count=1", "-timeout=45s",
		"-v", tags, "-run", "^"+check+"$", "github.com/metacubex/tailscale/wgengine/netstack"); err != nil {
		return fmt.Errorf("check inbound lab TCP counters: %w", err)
	}
	if !bytes.Contains(result.Bytes(), []byte("--- PASS: "+check+" (")) {
		return errors.New("missing inbound lab TCP counter check")
	}
	if err := compile(proxy, "inbound.test", tags, "-overlay="+overlay, "./adapter/outbound"); err != nil {
		return err
	}
	raw := tracks[0]
	raw.dir, raw.patches = "meta-unmodified", nil
	if err := stage(ctx, work, raw); err != nil {
		return err
	}
	if err := command(ctx, proxy, "go", "mod", "edit", "-replace=github.com/metacubex/tailscale=../"+raw.dir).Run(); err != nil {
		return err
	}
	if err := compile(proxy, "meta.test", tags, file, referencePlan); err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return errors.New("lab destination changed")
	}
	return os.Rename(out, dest)
}
