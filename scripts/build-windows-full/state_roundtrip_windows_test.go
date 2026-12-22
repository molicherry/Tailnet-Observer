//go:build windows && amd64 && integration && observer_state_roundtrip

package main

import (
	"bytes"
	_ "embed"
	"flag"
	"go/format"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var (
	stockZip       = flag.String("stock-zip", "", "absolute path to the cached tailscale.com v1.104.7 module archive")
	previousZip    = flag.String("previous-zip", "", "absolute path to the cached tailscale.com v1.106.4 module archive")
	fullZip        = flag.String("full-zip", "", "absolute path to the cached tailscale.com v1.106.6 module archive")
	providerRace   = flag.Bool("provider-race", false, "also run patched state and atomic write tests with the native Windows race detector")
	referenceCache = flag.String("reference-cache", "", "absolute module cache containing the additional verified Windows originals")
	//go:embed testdata/roundtrip_test.go
	roundTripFixture []byte
)

// Content pins for the test-only reference modules. Neither the product's
// module selection nor the native candidate is rebuilt against these.
var additionalStock = []struct{ version, sum string }{
	{"1.104.0", "h1:7LgglawekeutAexqXUzSxP/Kqo3HHwF/SkcbX5HpiU4="},
	{"1.104.1", "h1:9GNOm9Izqll9RH5jA5NWcLiCzXi/WtqY4EHQY2Dy2zk="},
	{"1.104.2", "h1:zBbSW0tI4Xi2PhrZEl9yt6oWay3l8A+M8scsTnZpyAk="},
	{"1.104.4", "h1:3UXjZjDdD3o3FTYcdFARD1ZLyHOHdhQYqdYOjvbHSpk="},
	{"1.104.5", "h1:TLemRww20+bcQ0FEVTTZ7yMtVDZ4pOpSCL86Oo9g3mA="},
	{"1.104.6", "h1:VjIuSsyFQ2Bp+HOtgbZCCJ7ZFTL+fULop5gmUF2bBIA="},
	{"1.106.0", "h1:I84MMIsyAufdibuP8hLYU0ZuZI6Zu5ujg6ANR54hDP0="},
	{"1.106.1", "h1:MEOYydLTNoxRsrI3X7v6fdtFZO+ZZjBkZc23cYPjvhc="},
	{"1.106.2", "h1:oFUrDbwB+U+oWuX7j6MvNvG8KW+Q5ZeGBsYtFP8ALPA="},
	{"1.106.3", "h1:Ydzx8TPZvA/par1YoVDXDYYvmjb+zHCwDgYcX4Dt0M8="},
	{"1.106.5", "h1:gdgv24eEpaeoQ2ci/7XSUnz8lOBNN0Up/dxq5C3yo0s="},
}

func runFixture(t *testing.T, work string, env []string, exe, name string) {
	t.Helper()
	var out bytes.Buffer
	err := pinned.Run(t.Context(), work, env, nil, &out, exe, "-test.run=^Test"+name+"$", "-test.v")
	if err != nil || !bytes.Contains(out.Bytes(), []byte("--- PASS: Test"+name+" (")) {
		t.Fatalf("fixture %s did not pass: %v\n%s", name, err, out.String())
	}
	t.Log("verified", name)
}

// Compile the same synthetic file-store exercise against independent,
// hash-verified upstream trees. Nothing runs against the installed client.
func TestWindowsStateRoundTrip(t *testing.T) {
	if runtime.Version() != pinned.OfficialGo || !filepath.IsAbs(*stockZip) || !filepath.IsAbs(*previousZip) || !filepath.IsAbs(*fullZip) || !filepath.IsAbs(*referenceCache) {
		t.Fatal("use the pinned compiler, absolute archive paths and a reference module cache")
	}
	ctx, dir := t.Context(), t.TempDir()
	src, err := format.Source(roundTripFixture)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"CGO_ENABLED=0", "GOAMD64=v1"}
	type reference struct{ name, module, sum, zip string }
	archives := []reference{
		{"stock", "tailscale.com@v1.104.7", "h1:YqImcXyNIe25x7Qwei8PgbtkjFd3pKed9cFY0Flkitc=", *stockZip},
		{"previous", pinned.OfficialModule, pinned.OfficialSum, *previousZip},
		{"full", pinned.WindowsModule, pinned.WindowsSum, *fullZip},
	}
	for _, extra := range additionalStock {
		archives = append(archives, reference{"stock-" + extra.version, "tailscale.com@v" + extra.version, extra.sum,
			filepath.Join(*referenceCache, "cache", "download", "tailscale.com", "@v", "v"+extra.version+".zip")})
	}
	seen := make(map[string]bool)
	for _, version := range archives {
		v := strings.TrimPrefix(version.module, "tailscale.com@v")
		if !release.CanPreserveWindows(v) || seen[v] {
			t.Fatal("unexpected or duplicate original", v)
		}
		seen[v] = true
		t.Log("compiling stock file-store reference", v)
		tree := filepath.Join(dir, version.name)
		if err := pinned.Extract(ctx, version.zip, tree, version.module, version.sum); err != nil {
			t.Fatal(err)
		}
		fixture := filepath.Join(tree, "observerfixture")
		if err := os.Mkdir(fixture, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fixture, "roundtrip_test.go"), src, 0600); err != nil {
			t.Fatal(err)
		}
		if err := pinned.Run(ctx, fixture, env, nil, os.Stdout, "go", "test", "-mod=readonly", "-buildvcs=false", "-c", "-o", filepath.Join(dir, version.name+".test.exe"), "roundtrip_test.go"); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range release.WindowsOriginals() {
		if !seen[v] {
			t.Fatal("missing reference for supported original", v)
		}
	}
	for _, baseline := range archives {
		t.Run(strings.TrimPrefix(baseline.module, "tailscale.com@v"), func(t *testing.T) {
			shared := t.TempDir()
			for _, step := range []struct{ binary, test string }{
				{baseline.name, "Seed"}, {"full", "Candidate"}, {baseline.name, "Restore"}, {"full", "ReadBack"},
			} {
				runFixture(t, shared, env, filepath.Join(dir, step.binary+".test.exe"), step.test)
			}
		})
	}
	t.Run("patched", func(t *testing.T) {
		t.Chdir(filepath.Join("..", ".."))
		if err := os.MkdirAll("build", 0755); err != nil {
			t.Fatal(err)
		}
		parent, err := os.Lstat("build")
		if err != nil || !parent.IsDir() || parent.Mode()&os.ModeSymlink != 0 {
			t.Fatal("expected local build directory")
		}
		tree, err := os.MkdirTemp("build", "state-fixture-")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.RemoveAll(tree); err != nil {
				t.Error(err)
			}
		}()
		if err := pinned.Extract(ctx, *fullZip, tree, pinned.WindowsModule, pinned.WindowsSum); err != nil {
			t.Fatal(err)
		}
		if err := pinned.PatchWindowsPreserve(ctx, tree); err != nil {
			t.Fatal(err)
		}
		if *providerRace {
			if err := pinned.Run(t.Context(), tree, []string{"CGO_ENABLED=1", "GOAMD64=v1"}, nil, os.Stdout, "go", "test", "-count=1", "-race", "-mod=readonly", "-buildvcs=false", "-tags="+release.WindowsPreserveTags, "-run", "^TestObserverWindowsPreserve", "./atomicfile", "./ipn/store"); err != nil {
				t.Fatal(err)
			}
		}
		for _, build := range []struct{ name, cwd, pkg, tags string }{
			{"guard", ".", "./cmd/observer-migrate", "observer_migration,integration,observer_state_bridge"},
			{"provider", tree, "./ipn/store", release.WindowsPreserveTags + ",observer_state_bridge"},
		} {
			if err := pinned.Run(ctx, build.cwd, env, nil, os.Stdout, "go", "test", "-mod=readonly", "-buildvcs=false", "-tags="+build.tags, "-c", "-o", filepath.Join(dir, build.name+".test.exe"), build.pkg); err != nil {
				t.Fatal(err)
			}
		}
		for _, baseline := range archives {
			version := strings.TrimPrefix(baseline.module, "tailscale.com@v")
			t.Run(version, func(t *testing.T) {
				stage := filepath.Join(t.TempDir(), "observer-synthetic")
				if err := os.Mkdir(stage, 0700); err != nil {
					t.Fatal(err)
				}
				shared := filepath.Join(stage, "isolated")
				for _, step := range []struct{ cwd, binary, test, action string }{
					{stage, "guard", "WindowsStateBridge", "prepare"},
					{shared, baseline.name, "Seed", ""},
					{stage, "guard", "WindowsStateBridge", "begin"},
					{shared, "provider", "ObserverStateBridge", "update"},
					{stage, "guard", "WindowsStateBridge", "rollback"},
					{shared, baseline.name, "Restore", ""},
					{shared, "full", "ReadBack", ""},
				} {
					settings := append(env, "OBSERVER_STATE_FIXTURE="+step.action, "OBSERVER_SYNTHETIC_VERSION="+version)
					runFixture(t, step.cwd, settings, filepath.Join(dir, step.binary+".test.exe"), step.test)
				}
			})
		}
	})
}
