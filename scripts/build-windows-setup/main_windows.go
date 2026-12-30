//go:build windows && amd64

// Command build-windows-setup assembles the x64 offline setup. It never
// installs software, opens a VPN store or holds any signing key.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/pe"
	_ "embed"
	"encoding/hex"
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

	"github.com/molicherry/Tailnet-Observer/internal/branding"
	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/winmsi"
	"golang.org/x/sys/windows"
)

var (
	//go:embed testdata/launcher.go
	launcher string
	//go:embed testdata/preview.go
	preview string
	//go:embed testdata/setup.rc
	dialogResource []byte
)

type options struct {
	name, installer, migration string
	maintenance                string
	previous, stable           string
	signed                     string
	keys                       winsetup.Keys
	updates                    clientupdate.Trust
	readOnly                   bool
}

func main() {
	var o options
	var outer, clean, trial, feed string
	flag.StringVar(&o.updates.Root, "updates-root", "", "optional HTTPS directory for signed updates")
	flag.StringVar(&o.updates.Channel, "updates-channel", "", "stable, beta or preview (must match the build version)")
	flag.StringVar(&feed, "updates-pub", "", "independent Ed25519 channel public PEM")
	flag.StringVar(&o.name, "out", "", "new output directory under build")
	flag.StringVar(&o.signed, "pack-signed", "", "produce a single installer from an independently signed setup directory")
	flag.BoolVar(&o.readOnly, "preview", false, "build only the non-elevated read-only compatibility viewer")
	flag.StringVar(&o.installer, "msi", "", "verified clean MSI directory")
	flag.StringVar(&o.migration, "migration", "", "independently signed preserve and recovery pair")
	flag.StringVar(&o.maintenance, "maintenance", "", "signed side-by-side update guard for existing independent and clean installations")
	flag.StringVar(&o.previous, "previous-migration", "", "optional prior signed pair with the identical daemon, for on-device reuse only")
	flag.StringVar(&o.stable, "stable-migration", "", "optional signed 14-release pair predating measured revisions, for on-device reuse only")
	flag.StringVar(&outer, "setup-pub", "", "separate setup signing public PEM")
	flag.StringVar(&clean, "msi-pub", "", "clean MSI public PEM")
	flag.StringVar(&trial, "migration-pub", "", "same-device migration public PEM")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	for path, dest := range map[*string]*string{&outer: &o.keys.Setup, &clean: &o.keys.Installer, &trial: &o.keys.Migration, &feed: &o.updates.FeedKey} {
		var err error
		*dest, err = pinned.ReadReleasePublicKey(*path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	if o.updates != (clientupdate.Trust{}) {
		o.updates.SetupKey = o.keys.Setup
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := build(ctx, o)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build Windows setup:", err)
		os.Exit(1)
	}
	switch {
	case o.signed != "":
		fmt.Println("Packed and verified the single-file customer installer. Complete the independent release checks before distribution.")
	case !o.readOnly:
		fmt.Println("Signing input only. Do not run or distribute this EXE. Sign the manifest independently, then use -pack-signed to build the single-file installer.")
	}
}

func (o options) valid() bool {
	if o.updates != (clientupdate.Trust{}) && (o.signed != "" || o.readOnly || o.migration == "" || o.installer == "" ||
		!o.updates.Valid(buildversion.Current) || o.updates.SetupKey != o.keys.Setup || o.updates.FeedKey == o.keys.Installer || o.updates.FeedKey == o.keys.Migration) {
		return false
	}
	if o.maintenance != "" && (o.signed != "" || o.readOnly || o.installer == "" || o.migration == "") {
		return false
	}
	if !regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$").MatchString(o.name) || !filepath.IsLocal(o.name) {
		return false
	}
	if o.signed != "" {
		key, err := hex.DecodeString(o.keys.Setup)
		return !o.readOnly && o.installer == "" && o.migration == "" && o.previous == "" && o.stable == "" &&
			o.keys.Installer == "" && o.keys.Migration == "" && err == nil && len(key) == 32 &&
			hex.EncodeToString(key) == o.keys.Setup && strings.Trim(o.keys.Setup, "0") != ""
	}
	if (o.previous != "" || o.stable != "") && o.migration == "" {
		return false
	}
	if o.readOnly {
		return o.keys == (winsetup.Keys{}) && o.migration == "" && o.installer == ""
	}
	return o.keys.Valid() && (o.keys.Installer == "") == (o.installer == "") && (o.keys.Migration == "") == (o.migration == "")
}

func (o options) materialize(ctx context.Context, work string) (string, error) {
	if o.signed != "" {
		return "", release.ErrInvalid
	}
	if o.readOnly {
		return preview, nil
	}
	base := filepath.Join(work, "payload")
	if err := os.Mkdir(base, 0700); err != nil {
		return "", err
	}
	paths := map[string]string{}
	if o.maintenance != "" {
		paths["Maintenance"] = o.maintenance
	}
	if o.installer != "" {
		paths["Clean"] = o.installer
	}
	if o.migration != "" {
		paths["Full"] = filepath.Join(o.migration, "Full")
		paths["Recovery"] = filepath.Join(o.migration, "Recovery")
	}
	for part, src := range paths {
		dir := filepath.Join(base, part)
		abs, err := filepath.Abs(src)
		if err != nil || windowsfull.TrialLocation(ctx, abs, true) != "present" || os.Mkdir(dir, 0700) != nil {
			return "", release.ErrInvalid
		}
		if err := winsetup.CopyPart(ctx, os.DirFS(abs), dir); err != nil {
			return "", err
		}
	}
	if err := winsetup.CheckPayload(ctx, base, o.keys); err != nil {
		return "", err
	}
	if o.installer != "" && o.migration != "" {
		if err := winmsi.BuildOwnership(ctx, filepath.Join(base, "Full"), filepath.Join(base, "Ownership")); err != nil {
			return "", fmt.Errorf("build independent ownership: %w", err)
		}
		if err := embedDesktop(ctx, work, o.updates); err != nil {
			return "", err
		}
	}
	for _, v := range []struct{ path, prefix string }{{o.previous, "Previous"}, {o.stable, "Stable"}} {
		if v.path != "" {
			if err := o.pinPrevious(ctx, base, v.path, v.prefix); err != nil {
				return "", err
			}
		}
	}
	return strings.NewReplacer("SETUP_KEY", o.keys.Setup, "INSTALLER_KEY", o.keys.Installer, "MIGRATION_KEY", o.keys.Migration).Replace(launcher), nil
}

// Embed only the prior paired manifests and signatures. Do not distribute
// the old executables or install one in place of the current build.
func (o options) pinPrevious(ctx context.Context, base, source, prefix string) (err error) {
	path, err := filepath.Abs(source)
	if err != nil || windowsfull.TrialLocation(ctx, path, true) != "present" {
		return release.ErrInvalid
	}
	key, err := hex.DecodeString(o.keys.Migration)
	if err != nil {
		return release.ErrInvalid
	}
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	p := windowsfull.TrialPaths{FullDir: filepath.Join(path, "Full")}
	recovery := filepath.Join(path, "Recovery")
	verify := lock.VerifyPreviousWizard
	if prefix == "Stable" {
		verify = lock.VerifyStableWizard
	} else if prefix != "Previous" {
		return release.ErrInvalid
	}
	if err := verify(ctx, recovery, key); err != nil {
		return release.ErrInvalid
	}
	_, priorDaemon, err := lock.VerifyPreservedTrial(ctx, p, key)
	if err != nil {
		return release.ErrInvalid
	}
	var current windowsfull.TrialLock
	defer func() { err = errors.Join(err, current.Close()) }()
	_, daemon, err := current.VerifyPreservedTrial(ctx, windowsfull.TrialPaths{FullDir: filepath.Join(base, "Full")}, key)
	if err != nil || priorDaemon == "" || priorDaemon != daemon || !windowsfull.ApprovedPreparedPair(ctx, p.FullDir, recovery) {
		return release.ErrInvalid
	}
	if err := pinManifest(ctx, p.FullDir, filepath.Join(base, prefix+"Full")); err != nil {
		return err
	}
	return pinManifest(ctx, recovery, filepath.Join(base, prefix+"Recovery"))
}

// Source files are held open by the corresponding verified TrialLock.
func pinManifest(ctx context.Context, source, dest string) error {
	if err := os.Mkdir(dest, 0700); err != nil {
		return err
	}
	for _, name := range []string{release.Manifest, release.Signature} {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || len(b) > 4096 {
			return release.ErrInvalid
		}
		if err := os.WriteFile(filepath.Join(dest, name), b, 0600); err != nil {
			return err
		}
	}
	return ctx.Err()
}

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
 <assemblyIdentity type="win32" name="TailnetObserver.Setup" version="1.0.0.0" processorArchitecture="amd64"/>
 <dependency><dependentAssembly>
  <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="amd64" publicKeyToken="6595b64144ccf1df" language="*"/>
 </dependentAssembly></dependency>
 <application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
  <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
 </windowsSettings></application>
 <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges>
  <requestedExecutionLevel level="%s" uiAccess="false"/>
 </requestedPrivileges></security></trustInfo>
 <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application>
  <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
 </application></compatibility>
</assembly>
`

const module = "github.com/molicherry/Tailnet-Observer"

func createMain(ctx context.Context, work, code, level string) error {
	mod, err := os.ReadFile("go.mod")
	if err != nil || !bytes.HasPrefix(mod, []byte("module "+module+"\n")) {
		return release.ErrInvalid
	}
	sum, err := os.ReadFile("go.sum")
	if err != nil {
		return err
	}
	// Keep the main package path deterministic in the disposable module.
	mod = bytes.Replace(mod, []byte("module "+module+"\n"), []byte("module "+module+"/cmd/observer-setup\n"), 1)
	mod = append(mod, []byte("\nrequire "+module+" v0.0.0\nreplace "+module+" => ../..\n")...)
	for name, data := range map[string][]byte{
		"go.mod": mod, "go.sum": sum, "main.go": []byte(code),
		"setup.manifest": []byte(fmt.Sprintf(manifest, level)), "setup.rc": dialogResource, "observer.ico": branding.WindowsIcon(),
	} {
		if err := os.WriteFile(filepath.Join(work, name), data, 0600); err != nil {
			return err
		}
	}
	return pinned.Run(ctx, work, nil, nil, os.Stdout, "windres.exe", "-i", "setup.rc", "-O", "coff", "-o", "setup_windows_amd64.syso")
}

func checkLauncher(path, level string) (err error) {
	f, err := pe.Open(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	r := f.Section(".rsrc")
	if !ok || h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI || f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || r == nil {
		return release.ErrInvalid
	}
	raw, err := r.Data()
	if err != nil || !bytes.Contains(raw, []byte(fmt.Sprintf(manifest, level))) || bytes.Count(raw, []byte("requestedExecutionLevel")) != 1 {
		return release.ErrInvalid
	}
	// Open only the resources. The elevated entry point must never run here.
	module, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_AS_DATAFILE_EXCLUSIVE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, windows.FreeLibrary(module)) }()
	if err := checkAppIcon(module); err != nil {
		return err
	}
	for _, id := range []uint16{101, 102} {
		if _, err := windows.FindResource(module, windows.ResourceID(id), windows.RT_DIALOG); err != nil {
			return release.ErrInvalid
		}
	}
	return nil
}

func build(parent context.Context, o options) (err error) {
	if !o.valid() || runtime.Version() != pinned.OfficialGo {
		return errors.New("expected Go 1.27.5, a new output name and valid signed packages or -preview")
	}
	if err := os.MkdirAll("build", 0755); err != nil {
		return err
	}
	root, err := filepath.Abs("build")
	if err != nil || windowsfull.TrialLocation(parent, root, true) != "present" {
		return release.ErrInvalid
	}
	out := filepath.Join(root, o.name)
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		return errors.New("choose a new output directory")
	}
	work, err := os.MkdirTemp(root, ".setup-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	if o.signed != "" {
		stage := filepath.Join(work, "packed")
		if err := o.pack(ctx, stage); err != nil {
			return err
		}
		if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
			return release.ErrInvalid
		}
		return os.Rename(stage, out)
	}
	src, err := o.materialize(ctx, work)
	if err != nil {
		return err
	}
	name, level, target := windowsfull.SetupName, "asInvoker", release.WindowsSetup
	if o.readOnly {
		name, level, target = "Observer-Preview-x64.exe", "asInvoker", release.WindowsPreview
	}
	if err := createMain(ctx, work, src, level); err != nil {
		return err
	}
	stage := filepath.Join(work, "out")
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	exe := filepath.Join(stage, name)
	env := []string{"CGO_ENABLED=0", "GOOS=windows", "GOARCH=amd64", "GOAMD64=v1"}
	if err := pinned.Run(ctx, work, env, nil, os.Stdout, "go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-ldflags=-s -w -H=windowsgui", "-o", exe, "."); err != nil {
		return err
	}
	if err := checkLauncher(exe, level); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil || info.Path != module+"/cmd/observer-setup" || info.GoVersion != runtime.Version() {
		return release.ErrInvalid
	}
	var notes strings.Builder
	fmt.Fprintf(&notes, "Tailnet Observer %s %s\nWindows Full %s\nSource %s\nExecution %s\n", name, target, release.WindowsCoreBase, release.WindowsRevision, level)
	if !o.readOnly {
		notes.WriteString(release.SingleSetupRecord + "\n")
		// Recheck the sources staged for embedding after the compiler exits.
		base := filepath.Join(work, "payload")
		if err := winsetup.CheckPayload(ctx, base, o.keys); err != nil {
			return err
		}
		notes.WriteString("Elevation: pinned setup via runas. Background enrollment requires a separate approval.\n")
		if o.installer != "" && o.migration != "" {
			notes.WriteString(release.UpdateVersionLine + buildversion.Current + "\n")
			if o.updates != (clientupdate.Trust{}) {
				fmt.Fprintf(&notes, "Update channel %s %s public key %s\n", o.updates.Channel, o.updates.Root, o.updates.FeedKey)
			}
			if err := desktopRecord(ctx, work, &notes); err != nil {
				return err
			}
			msi, err := os.ReadFile(filepath.Join(base, "Ownership", release.WindowsOwnerMSI))
			if err != nil || len(msi) == 0 || len(msi) > 2<<20 {
				return release.ErrInvalid
			}
			fmt.Fprintf(&notes, "Ownership/%s SHA-256 %x\n", release.WindowsOwnerMSI, sha256.Sum256(msi))
		}
		for _, part := range []string{"Clean", "Full", "Recovery", "Maintenance", "PreviousFull", "PreviousRecovery", "StableFull", "StableRecovery"} {
			if part == "Maintenance" && o.maintenance == "" {
				continue
			}
			if strings.HasPrefix(part, "Previous") && o.previous == "" || strings.HasPrefix(part, "Stable") && o.stable == "" {
				continue
			}
			if part == "Clean" && o.installer == "" || part != "Clean" && o.migration == "" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(base, part, release.Manifest))
			if err != nil {
				return err
			}
			fmt.Fprintf(&notes, "%s manifest SHA-256 %x\n", part, sha256.Sum256(data))
		}
	}
	notes.WriteString(info.String())
	if err := os.WriteFile(filepath.Join(stage, "BUILD.txt"), []byte(notes.String()), 0600); err != nil {
		return err
	}
	var sys, winio bytes.Buffer
	if err := pinned.Run(ctx, ".", nil, nil, &sys, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "golang.org/x/sys"); err != nil {
		return err
	}
	if err := pinned.Run(ctx, ".", nil, nil, &winio, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/tailscale/go-winio"); err != nil {
		return err
	}
	for dest, path := range map[string]string{"Go-LICENSE.txt": runtime.GOROOT(), "Sys-LICENSE.txt": strings.TrimSpace(sys.String())} {
		if !filepath.IsAbs(path) {
			return release.ErrInvalid
		}
		data, err := os.ReadFile(filepath.Join(path, "LICENSE"))
		if err != nil || len(data) == 0 {
			return release.ErrInvalid
		}
		if dest == "Sys-LICENSE.txt" {
			dir := strings.TrimSpace(winio.String())
			if !filepath.IsAbs(dir) {
				return release.ErrInvalid
			}
			notice, err := os.ReadFile(filepath.Join(dir, "LICENSE"))
			if err != nil || len(notice) == 0 {
				return release.ErrInvalid
			}
			data = append(data, "\n\ngithub.com/tailscale/go-winio\n"...)
			data = append(data, notice...)
		}
		if err := os.WriteFile(filepath.Join(stage, dest), data, 0600); err != nil {
			return err
		}
	}
	if err := release.Prepare(ctx, stage, release.Target{Version: target, Arch: "amd64"}); err != nil {
		return err
	}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		return release.ErrInvalid
	}
	return os.Rename(stage, out)
}
