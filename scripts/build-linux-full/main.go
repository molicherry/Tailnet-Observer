// Command build-linux-full replays the pinned Tailscale patch chain in a
// disposable tree. It neither installs services nor touches a running daemon.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

const (
	integration = pinned.Integration
	upstream    = pinned.LinuxModule
	revision    = pinned.LinuxRevision
	moduleSum   = pinned.LinuxSum
	toolchain   = pinned.OfficialGo
)

var patches = pinned.LinuxPatches()

func main() {
	race := flag.Bool("race", false, "also run the patched packages' Observer tests under the native race detector")
	transfer := flag.String("transfer-dir", "", "stage the kit and 2 MiB transport volumes in a new named directory under build")
	lab := flag.String("lab-dir", "", "only build offline Linux test binaries in a new directory under build")
	images := flag.String("docker-dir", "", "stage a new isolated amd64 and arm64 Docker build context under build")
	flag.Parse()
	if flag.NArg() != 0 || (*lab != "" && (*race || *transfer != "" || *images != "")) || (*images != "" && *transfer != "") {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	var err error
	if *lab != "" {
		err = buildLab(ctx, *lab)
	} else {
		err = build(ctx, *race, *transfer, *images)
	}
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build Linux Full:", err)
		os.Exit(1)
	}
}

func extract(ctx context.Context, archive, dest, want string) error {
	return pinned.Extract(ctx, archive, dest, upstream, want)
}

func build(parent context.Context, race bool, transfer, images string) (err error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Minute)
	defer cancel()
	if runtime.Version() != toolchain {
		return fmt.Errorf("use %s for the pinned upstream", toolchain)
	}
	if err := os.Mkdir("build", 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := os.Lstat("build")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("expected a local build directory")
	}
	output := filepath.Join("build", kitName)
	if transfer != "" || images != "" {
		output, err = transferTarget("build", transfer+images)
		if err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp("build", "full-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	src := filepath.Join(work, "core")
	fmt.Println("Verifying", upstream, "and applying", len(patches), "patches")
	if err := pinned.StageLinux(ctx, src); err != nil {
		return err
	}
	if err := pinned.PatchLinux(ctx, src); err != nil {
		return err
	}
	args := []string{"test", "-mod=readonly", "-count=1", "-tags=ts_omit_logtail,observer_full", "-run", "^TestObserver"}
	env := []string{"CGO_ENABLED=0"}
	if race {
		args = append(args, "-race")
		env = []string{"CGO_ENABLED=1"}
	}
	if err := pinned.Run(ctx, src, env, nil, os.Stdout, "go", append(args, "./net/observerpath", "./ipn/ipnlocal", "./wgengine/magicsock", "./derp/derphttp", "./ipn/localapi", "github.com/tailscale/wireguard-go/device")...); err != nil {
		return err
	}
	if images != "" {
		return stageDocker(ctx, work, src, output)
	}
	bin, err := filepath.Abs(filepath.Join(work, "bin"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(bin, 0755); err != nil {
		return err
	}
	if err := buildPrograms(ctx, src, bin, "amd64", false); err != nil {
		return err
	}
	return pack(ctx, work, src, bin, output, transfer != "")
}

type program struct{ name, dir, pkg, tags string }

func buildPrograms(ctx context.Context, src, bin, arch string, images bool) error {
	if arch != "amd64" && arch != "arm64" {
		return errors.New("unsupported Linux architecture")
	}
	linux := []string{"GOOS=linux", "GOARCH=" + arch, "GOAMD64=v1", "GOARM64=v8.0", "CGO_ENABLED=0"}
	mod, err := pinned.LinuxAgentModule(filepath.Dir(src))
	if err != nil {
		return err
	}
	programs := []program{
		{"tailscaled", src, "./cmd/tailscaled", "ts_omit_logtail,observer_full"},
		{"tailscale", src, "./cmd/tailscale", "ts_omit_logtail"},
		{"observer-agent-full", integration, ".", "ts_omit_logtail"},
	}
	if images {
		// Lite and Full use the same private runtime, with distinct commands and state.
		programs = append(programs,
			program{"observer-server", integration, ".", "ts_omit_logtail,observer_web"},
			program{"tailnet-observer", integration, "./cmd/tailnet-observer", "ts_omit_logtail,observer_container"},
			program{"observer-derp", integration, "./cmd/observer-derp", "ts_omit_logtail"},
			program{"observer-derp-manager", ".", "./cmd/observer-derp-manager", "ts_omit_logtail"},
			program{"observer-derp-runner", ".", "./cmd/observer-derp-runner", "ts_omit_logtail"})
	} else {
		programs = append(programs,
			program{"observer-migrate", ".", "./cmd/observer-migrate", "ts_omit_logtail"},
			program{"tailnet-observer", integration, "./cmd/tailnet-observer", "ts_omit_logtail"})
	}
	for _, b := range programs {
		ld := "-s -w"
		if b.dir == src {
			ld += " -X tailscale.com/version.shortStamp=1.106.6 -X tailscale.com/version.longStamp=1.106.6-observer-full -X tailscale.com/version.gitCommitStamp=" + revision
		}
		fmt.Println("Building Linux", arch, b.name)
		args := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=" + b.tags, "-ldflags=" + ld, "-o", filepath.Join(bin, b.name)}
		if b.name == "observer-agent-full" || b.name == "tailnet-observer" {
			args = append(args, "-modfile="+mod)
		}
		if err := pinned.Run(ctx, b.dir, linux, nil, os.Stdout, "go", append(args, b.pkg)...); err != nil {
			return err
		}
	}
	return nil
}
