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
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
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
	keys                       winsetup.Keys
	readOnly                   bool
}

func main() {
	var o options
	var outer, clean, trial string
	flag.StringVar(&o.name, "out", "", "new output directory under build")
	flag.BoolVar(&o.readOnly, "preview", false, "build only the non-elevated read-only compatibility viewer")
	flag.StringVar(&o.installer, "msi", "", "verified clean MSI directory")
	flag.StringVar(&o.migration, "migration", "", "independently signed preserve and recovery pair")
	flag.StringVar(&outer, "setup-pub", "", "separate setup signing public PEM")
	flag.StringVar(&clean, "msi-pub", "", "clean MSI public PEM")
	flag.StringVar(&trial, "migration-pub", "", "same-device migration public PEM")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	for path, dest := range map[*string]*string{&outer: &o.keys.Setup, &clean: &o.keys.Installer, &trial: &o.keys.Migration} {
		var err error
		*dest, err = pinned.ReadReleasePublicKey(*path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := build(ctx, o)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build Windows setup:", err)
		os.Exit(1)
	}
}

func (o options) valid() bool {
	if !regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$").MatchString(o.name) || !filepath.IsLocal(o.name) {
		return false
	}
	if o.readOnly {
		return o.keys == (winsetup.Keys{}) && o.migration == "" && o.installer == ""
	}
	return o.keys.Valid() && (o.keys.Installer == "") == (o.installer == "") && (o.keys.Migration == "") == (o.migration == "")
}

func (o options) materialize(ctx context.Context, work string) (string, error) {
	if o.readOnly {
		return preview, nil
	}
	base := filepath.Join(work, "payload")
	if err := os.Mkdir(base, 0700); err != nil {
		return "", err
	}
	paths := map[string]string{}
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
	return strings.NewReplacer("SETUP_KEY", o.keys.Setup, "INSTALLER_KEY", o.keys.Installer, "MIGRATION_KEY", o.keys.Migration).Replace(launcher), nil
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
		"setup.manifest": []byte(fmt.Sprintf(manifest, level)), "setup.rc": dialogResource,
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
	if _, err := windows.FindResource(module, windows.ResourceID(101), windows.RT_DIALOG); err != nil {
		return release.ErrInvalid
	}
	return nil
}

func build(parent context.Context, o options) (err error) {
	if !o.valid() || runtime.Version() != pinned.OfficialGo {
		return errors.New("expected Go 1.27.4, a new output name and valid signed packages or -preview")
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
	src, err := o.materialize(ctx, work)
	if err != nil {
		return err
	}
	name, level, target := windowsfull.SetupName, "requireAdministrator", release.WindowsSetup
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
		// Recheck the sources staged for embedding after the compiler exits.
		base := filepath.Join(work, "payload")
		if err := winsetup.CheckPayload(ctx, base, o.keys); err != nil {
			return err
		}
		for _, part := range []string{"Clean", "Full", "Recovery"} {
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
	var sys bytes.Buffer
	if err := pinned.Run(ctx, ".", nil, nil, &sys, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "golang.org/x/sys"); err != nil {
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
