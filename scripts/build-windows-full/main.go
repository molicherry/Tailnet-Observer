// Command build-windows-full builds a Windows development kit. It never
// registers a service, starts a VPN, installs a driver or opens client state.
package main

import (
	"context"
	"debug/buildinfo"
	"debug/pe"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/winmsi"
)

func main() {
	name := flag.String("out", "", "new development directory below build")
	arch := flag.String("arch", "amd64", "windows arch: amd64 or arm64")
	gui := flag.Bool("desktop", false, "also compile the prepared local desktop frontend")
	driver := flag.String("msi-wintun", "", "build a clean-host test MSI using the pinned original Wintun 0.14.1 zip")
	trial := flag.String("migration-wintun", "", "build separate x64 trial and recovery directories with the pinned Wintun zip (no MSI)")
	preserve := flag.Bool("preserve-identity", false, "build a dedicated same-device trial (requires -migration-wintun)")
	public := flag.String("migration-pub", "", "optional Ed25519 PUBLIC KEY PEM file for recovery, omission disables live trials")
	flag.Parse()
	if flag.NArg() != 0 || *name == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := buildWindowsMode(ctx, *name, *arch, *gui, *driver, *trial, *public, *preserve)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build Windows Full:", err)
		os.Exit(1)
	}
}

type component struct{ file, dir, pkg, tags, main string }

func components(src string, desktop bool) []component {
	list := []component{
		{"tailscaled.exe", src, "./cmd/tailscaled", "ts_omit_logtail,observer_full", "tailscale.com/cmd/tailscaled"},
		{"tailscale.exe", src, "./cmd/tailscale", "ts_omit_logtail", "tailscale.com/cmd/tailscale"},
		{"observer-agent-full.exe", pinned.Integration, ".", "ts_omit_logtail,observer_windows_full", "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver"},
		{"observer-doctor.exe", ".", "./cmd/observer-agent-full", "ts_omit_logtail", "github.com/molicherry/Tailnet-Observer/cmd/observer-agent-full"},
	}
	if desktop {
		list = append(list, component{"Observer-Desktop.exe", "desktop", ".", "desktop,production,ts_omit_logtail", "github.com/molicherry/Tailnet-Observer/desktop"})
	}
	return list
}

// Keep the development marker even for pinned upstream code. With
// -buildvcs=false upstream would otherwise report ERR-BuildInfo.
func linkerFlags(c component) string {
	flags := "-s -w"
	switch c.main {
	case "tailscale.com/cmd/tailscaled", "tailscale.com/cmd/tailscale":
		flags += " -X tailscale.com/version.shortStamp=" + release.WindowsCoreShort +
			" -X tailscale.com/version.longStamp=" + release.WindowsCoreLong +
			" -X tailscale.com/version.gitCommitStamp=" + pinned.WindowsRevision
	case "github.com/molicherry/Tailnet-Observer/desktop":
		flags += " -H=windowsgui"
	}
	return flags
}

func machine(arch string) uint16 {
	switch arch {
	case "amd64":
		return pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		return pe.IMAGE_FILE_MACHINE_ARM64
	}
	return 0
}

func checkImage(path, arch string, cmp component) (err error) {
	exe, err := pe.Open(path)
	if err != nil {
		return fmt.Errorf("open PE: %w", err)
	}
	defer func() { err = errors.Join(err, exe.Close()) }()
	h, ok := exe.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || exe.Machine != machine(arch) || exe.Characteristics&pe.IMAGE_FILE_DLL != 0 || h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI && cmp.dir != "desktop" || h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI && cmp.dir == "desktop" {
		return errors.New("unexpected Windows image")
	}
	meta, err := buildinfo.ReadFile(path)
	if err != nil || meta.Path != cmp.main || meta.GoVersion != pinned.OfficialGo {
		return errors.New("unexpected main or compiler")
	}
	settings := map[string]string{}
	for _, v := range meta.Settings {
		settings[v.Key] = v.Value
	}
	for key, value := range map[string]string{"GOARCH": arch, "GOOS": "windows", "CGO_ENABLED": "0", "-tags": cmp.tags, "-trimpath": "true"} {
		if settings[key] != value {
			return fmt.Errorf("unexpected build setting %s", key)
		}
	}
	if cmp.dir == pinned.Integration || cmp.dir == "desktop" {
		for _, dep := range meta.Deps {
			if dep.Path == "tailscale.com" && dep.Replace == nil && dep.Path+"@"+dep.Version == pinned.WindowsModule && dep.Sum == pinned.WindowsSum {
				return nil
			}
		}
		return errors.New("unexpected Windows LocalAPI client version")
	}
	return nil
}

// The shared integration still builds Linux, Lite and Server with their own
// pinned module. Derive an isolated, read-only build list for the Windows agent.
func agentModule(work string) (string, error) {
	mod, err := os.ReadFile(filepath.Join(pinned.Integration, "go.mod"))
	if err != nil {
		return "", err
	}
	sum, err := os.ReadFile(filepath.Join(pinned.Integration, "go.sum"))
	if err != nil {
		return "", err
	}
	src := strings.ReplaceAll(string(mod), "\r\n", "\n")
	old := strings.Replace(pinned.OfficialModule, "@", " ", 1)
	next := strings.Replace(pinned.WindowsModule, "@", " ", 1)
	if strings.Count(src, "\t"+old+"\n") != 1 {
		return "", errors.New("unexpected shared LocalAPI dependency")
	}
	path, err := filepath.Abs(filepath.Join(work, "windows-agent"))
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path+".mod", []byte(strings.Replace(src, "\t"+old+"\n", "\t"+next+"\n", 1)), 0600); err != nil {
		return "", err
	}
	sums := fmt.Appendf(sum, "\n%s %s\n%s/go.mod %s\n", next, pinned.WindowsSum, next, pinned.WindowsModSum)
	if err := os.WriteFile(path+".sum", sums, 0600); err != nil {
		return "", err
	}
	return path + ".mod", nil
}

func target(name, arch string) (string, error) {
	if !regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$").MatchString(name) || !filepath.IsLocal(name) || machine(arch) == 0 {
		return "", errors.New("invalid output name or architecture")
	}
	dir := filepath.Join("build", name)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("choose a new output directory")
	}
	return dir, nil
}

func build(parent context.Context, name, arch string, desktop bool, driver string) (err error) {
	return buildWindows(parent, name, arch, desktop, driver, "", "")
}

func buildWindows(parent context.Context, name, arch string, desktop bool, driver, trial, public string) (err error) {
	return buildWindowsMode(parent, name, arch, desktop, driver, trial, public, false)
}

func buildWindowsMode(parent context.Context, name, arch string, desktop bool, driver, trial, public string, preserve bool) (err error) {
	if (public != "" || preserve) && trial == "" || trial != "" && (driver != "" || arch != "amd64" || !desktop || runtime.GOOS != "windows" || runtime.GOARCH != "amd64") {
		return errors.New("migration requires a separate Windows x64 desktop build, without MSI")
	}
	key, err := pinned.ReadReleasePublicKey(public)
	if err != nil {
		return err
	}
	if driver != "" && (arch != "amd64" || !desktop || runtime.GOOS != "windows" || runtime.GOARCH != "amd64") {
		return errors.New("MSI requires -desktop, an x64 target and a native Windows x64 build host")
	}
	if pinned.WindowsModule != "tailscale.com@v"+release.WindowsCoreBase || pinned.WindowsRevision != release.WindowsRevision || pinned.WindowsSum != release.WindowsModuleSum {
		return errors.New("unexpected upstream version for the Windows kit")
	}
	if runtime.Version() != pinned.OfficialGo {
		return errors.New("use Go 1.27.4")
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Minute)
	defer cancel()
	if err := os.MkdirAll("build", 0755); err != nil {
		return err
	}
	if info, err := os.Lstat("build"); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("expected local build directory")
	}
	dest, err := target(name, arch)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("build", "winfull-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	src := filepath.Join(work, "core")
	if err := pinned.StageWindows(ctx, src); err != nil {
		return err
	}
	patch := pinned.PatchWindows
	if preserve {
		patch = pinned.PatchWindowsPreserve
	}
	if err := patch(ctx, src); err != nil {
		return err
	}
	out, err := filepath.Abs(filepath.Join(work, "out"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0755); err != nil {
		return err
	}
	env := []string{"GOOS=windows", "GOARCH=" + arch, "GOAMD64=v1", "GOARM64=v8.0", "CGO_ENABLED=0"}
	root := out
	programs := components(src, desktop)
	agentMod, err := agentModule(work)
	if err != nil {
		return err
	}
	if trial != "" {
		out = filepath.Join(root, "Full")
		if err := os.Mkdir(out, 0755); err != nil {
			return err
		}
		programs[0].tags = release.WindowsTrialTags
		tests := []string{"^TestObserverWindowsTrial$", "./cmd/tailscaled"}
		if preserve {
			programs[0].tags = release.WindowsPreserveTags
			tests = []string{"^TestObserverWindowsPreserve", "./atomicfile", "./ipn/store", "./cmd/tailscaled"}
		}
		args := []string{"test", "-mod=readonly", "-tags=" + programs[0].tags, "-count=1", "-run"}
		if err := pinned.Run(ctx, src, env, nil, os.Stdout, "go", append(args, tests...)...); err != nil {
			return err
		}
	}
	for _, c := range programs {
		fmt.Println("Building Windows", arch, c.file)
		file := filepath.Join(out, c.file)
		ld := linkerFlags(c)
		args := []string{"build", "-p=6", "-mod=readonly", "-buildvcs=false", "-trimpath", "-tags=" + c.tags, "-ldflags=" + ld, "-o", file}
		if c.dir == pinned.Integration {
			args = append(args, "-modfile="+agentMod)
		}
		if err := pinned.Run(ctx, c.dir, env, nil, os.Stdout, "go", append(args, c.pkg)...); err != nil {
			return err
		}
		if err := checkImage(file, arch, c); err != nil {
			return fmt.Errorf("%s: %w", c.file, err)
		}
	}
	if trial != "" {
		if err := winmsi.StageDriver(ctx, trial, out); err != nil {
			return err
		}
		if err := buildRecovery(ctx, root, key, env); err != nil {
			return err
		}
	}
	if err := recordBuild(ctx, src, out, arch, desktop, programs, trial != ""); err != nil {
		return err
	}
	if trial != "" {
		out = root
	}
	if driver != "" {
		msi := filepath.Join(filepath.Dir(out), "installer")
		if err := winmsi.Build(ctx, out, msi, driver); err != nil {
			return err
		}
		out = msi
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := target(name, arch); err != nil {
		return err
	}
	return os.Rename(out, dest)
}
