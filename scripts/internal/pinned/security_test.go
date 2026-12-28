package pinned

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestExactCompilerAndLinkedDependencies(t *testing.T) {
	if OfficialGo != release.WindowsGo || release.WindowsLegacyGo == release.WindowsGo {
		t.Fatal("release toolchain drift")
	}
	current := &debug.BuildInfo{GoVersion: OfficialGo, Deps: []*debug.Module{
		{Path: "golang.org/x/crypto", Version: "v0.60.0", Sum: "h1:ZZMKc4TJTB73XU6H3cfAlI5bOWTnn47DUwAop52Vv/I="},
		{Path: "golang.org/x/net", Version: "v0.64.0", Sum: "h1:53ifrhEzp+ONK30skBCpjs0ucZyn/eIpWUhqQQjrFNM="},
	}}
	previous := &debug.BuildInfo{GoVersion: release.WindowsLegacyGo, Deps: []*debug.Module{
		{Path: "golang.org/x/crypto", Version: "v0.59.0", Sum: "h1:xS2jhqYbzNrpvkWP2YTDf4TJwBy3ykR03i8vFDxEc7c="},
		{Path: "golang.org/x/net", Version: "v0.62.0", Sum: "h1:18ELalfM5+XNRwzM2nYqXsZQ9ByS1uhj2O/U7+5jqRY="},
	}}
	if !networkPins(current) || networkPins(previous) || !AndroidInventoryPins(previous) || !AndroidInventoryPins(current) ||
		AndroidInventoryPins(nil) || desktopPins(current) || checkDaemonPins(current) == nil {
		t.Fatal("generation checks")
	}
	test := *current
	test.GoVersion = previous.GoVersion
	if AndroidInventoryPins(&test) {
		t.Fatal("mixed compiler")
	}
	test.GoVersion = current.GoVersion
	test.Settings = []debug.BuildSetting{{Key: "GOOS", Value: "windows"}}
	if checkDaemonPins(&test) != nil {
		t.Fatal("Windows Full")
	}
	test.Settings[0].Value = "linux"
	if checkDaemonPins(&test) == nil {
		t.Fatal("missing SFTP")
	}
	test.Deps = append(slices.Clone(current.Deps), &debug.Module{Path: "github.com/pkg/sftp", Version: "v1.13.13", Sum: "h1:lfbNTnT3zEilT8XxmwBBb5sdqJJBTunll5OVNCZPwrs="})
	if err := checkDaemonPins(&test); err != nil {
		t.Fatal(err)
	}
	test.Deps[2].Version = "v1.13.11"
	if checkDaemonPins(&test) == nil {
		t.Fatal("outdated SFTP")
	}
	test.Deps[2].Version = "v1.13.13"
	test.Settings = append(test.Settings, test.Settings[0])
	if checkDaemonPins(&test) == nil {
		t.Fatal("mixed platform")
	}
	test.Deps = append(slices.Clone(current.Deps), &debug.Module{Path: "git.sr.ht/~jackmordaunt/go-toast/v2", Version: "v2.0.3", Sum: "h1:N3IGoHHp9pb6mj1cbXbuaSXV/UMKwmbKLf53nQmtqMA="}, &debug.Module{Path: "github.com/wailsapp/go-webview2", Version: "v1.0.22", Sum: "h1:YT61F5lj+GGaat5OB96Aa3b4QA+mybD0Ggq6NZijQ58="}, &debug.Module{Path: "github.com/wailsapp/wails/v2", Version: "v2.13.0", Sum: "h1:S7OgXWpj72V91unF8iDWJKbcS9ZpwCT3R0QVru4v2Mg="})
	if !desktopPins(&test) {
		t.Fatal("valid desktop")
	}
	for _, m := range test.Deps {
		v := *m
		m.Sum = ""
		if desktopPins(&test) {
			t.Fatal("missing checksum")
		}
		*m = v
		m.Replace = &debug.Module{Path: "somewhere"}
		if desktopPins(&test) {
			t.Fatal("module substitution")
		}
		*m = v
	}
	test.Deps = append(test.Deps, test.Deps[1])
	if desktopPins(&test) {
		t.Fatal("duplicate")
	}
	test.Deps[5] = nil
	if desktopPins(&test) {
		t.Fatal("nil dependency")
	}
}

func TestDesktopTermsCoverOnlyLinkedSources(t *testing.T) {
	ctx := t.Context()
	const obs = "github.com/molicherry/Tailnet-Observer"
	const gui = "github.com/wailsapp/wails/v2"
	root := t.TempDir()
	write := func(file, body string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("LICENSE", "fixture license\r\n")
	write("NOTICE", "fixture notice")
	write("license_test.go", "not a notice")
	linked := []*debug.Module{
		{Path: obs, Version: "v0.0.0", Replace: &debug.Module{Path: "..", Version: "(devel)"}},
		{Path: gui, Version: "v2.13.0"},
	}
	list := obs + "|v0.0.0|" + root + "\n" + gui + "|v2.13.0|" + root + "\n"
	out, err := desktopTerms(ctx, linked, list+list)
	if err != nil || bytes.Count(out, []byte("fixture license")) != 2 || bytes.Count(out, []byte("fixture notice")) != 2 ||
		bytes.Contains(out, []byte(root)) || bytes.Contains(out, []byte("not a notice")) || bytes.Contains(out, []byte{'\r'}) {
		t.Fatal("notice output", err)
	}
	slices.Reverse(linked)
	if reverse, e := desktopTerms(ctx, linked, list); e != nil || !bytes.Equal(out, reverse) {
		t.Fatal("unstable output", e)
	}
	for _, bad := range []string{"", gui + "|v2.13.0|" + root, list + gui + "|v2.13.0|" + root + "-second", list + "unknown|v1|relative", strings.ReplaceAll(list, "v2.13.0", "v2.0.0")} {
		if _, e := desktopTerms(ctx, linked, bad); e == nil {
			t.Fatal("invalid source accepted")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := desktopTerms(canceled, linked, list); !errors.Is(e, context.Canceled) {
		t.Fatal("cancellation", e)
	}
	for _, bad := range []string{"", " \t", "\x00", "\xff", strings.Repeat("x", 256<<10+1)} {
		write("LICENSE", bad)
		if _, e := desktopTerms(ctx, linked, list); e == nil {
			t.Fatal("invalid text")
		}
	}
	if err := os.Remove(filepath.Join(root, "LICENSE")); err != nil {
		t.Fatal(err)
	}
	if _, e := desktopTerms(ctx, linked, list); e == nil {
		t.Fatal("NOTICE alone")
	}
	write("COPYING", "copying")
	if _, e := desktopTerms(ctx, linked, list); e != nil {
		t.Fatal(e)
	}
}
