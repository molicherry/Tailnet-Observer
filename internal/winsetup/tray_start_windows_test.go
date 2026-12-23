//go:build windows && amd64

package winsetup

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestClientTrayShortcutNeverExecuted(t *testing.T) {
	// The shell expands 8.3 aliases in TEMP when saving a local link.
	// Use the long fixture path and keep the target comparison exact.
	dir := testutil.TempDir(t)
	exe := filepath.Join(dir, desktopExe)
	dst := filepath.Join(dir, "test.lnk")
	if err := os.WriteFile(exe, []byte("not an executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeClientLink(t.Context(), exe, dst, true); err != nil {
		t.Fatal(err)
	}
	b, err := trayFile(dst)
	if err != nil || !knownTrayLink(b, exe, "--tray") {
		if len(b) >= 24 {
			t.Fatalf("unexpected native link, flags %x", binary.LittleEndian.Uint32(b[20:]))
		}
		t.Fatal(err)
	}
	if knownTrayLink(b, exe, "--autostart") || knownTrayLink(b, exe+".other", "--tray") || knownTrayLink(b[:81], exe, "--tray") {
		t.Fatal("accepted wrong program, arguments or short input")
	}
	link := filepath.Join(dir, "menu.lnk")
	if err := writeDesktopLink(t.Context(), exe, link); err != nil {
		t.Fatal(err)
	}
	menu, e := trayFile(link)
	if e != nil || !knownTrayLink(menu, exe, "") || knownTrayLink(menu, exe, "--tray") || knownTrayLink(menu, exe+".other", "") || knownTrayLink(b, exe, "") {
		t.Fatal("menu and startup link must not be interchangeable", e)
	}
	for i := range b {
		// Exercise bounds for every prefix. Some legal extra blocks are
		// optional and are never used for approval or execution.
		knownTrayLink(b[:i], exe, "--tray")
	}
	for _, off := range []int{0, 4, 20, 76, 77} {
		c := append([]byte(nil), b...)
		c[off] ^= 0xff
		if knownTrayLink(c, exe, "--tray") {
			t.Fatal("accepted corrupt header", off)
		}
	}
}

func TestNewClientDoesNotRequestLegacyShortcut(t *testing.T) {
	name := filepath.Join(t.TempDir(), "demo.msi")
	want := []string{"/i", name, "/passive", "/norestart"}
	if !slices.Equal(installerArgs(name, false), want) || !slices.Equal(installerArgs(name, true), append(want, "OBSERVERDESKTOP=1")) {
		t.Fatal("wrong MSI menu ownership")
	}
}

func TestIndependentTrayNeverRestoresOfficialLauncher(t *testing.T) {
	for _, archived := range []bool{true, false} {
		p := loginPaths(t.TempDir(), t.TempDir())
		h := trayHashes{client: sha256.Sum256([]byte("client")), stock: sha256.Sum256([]byte("stock"))}
		if err := os.WriteFile(p.held, []byte("client"), 0600); err != nil {
			t.Fatal(err)
		}
		if archived {
			if err := os.WriteFile(p.old, []byte("stock"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, enable := range []bool{true, false, true, false} {
			if err := p.changeFor(t.Context(), h, enable, true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(p.stock); !os.IsNotExist(err) {
				t.Fatal("uninstalled client restored")
			}
			on, between, err := p.currentFor(h, true)
			if err != nil || on != enable || between {
				t.Fatal("wrong startup state")
			}
		}
		if archived {
			if data, err := os.ReadFile(p.old); err != nil || string(data) != "stock" {
				t.Fatal("archive modified")
			}
		}
		if err := os.WriteFile(p.stock, []byte("stock"), 0600); err != nil {
			t.Fatal(err)
		}
		if p.changeFor(t.Context(), h, true, true) == nil {
			t.Fatal("unexpected competing client")
		}
	}
}

func TestClientStartupMovesOnlyExactFilesInTemporaryDirectories(t *testing.T) {
	for _, which := range []string{"clean", "migrated", "interrupted", "occupied", "corrupt", "canceled", "changed-record", "hardlink"} {
		t.Run(which, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := loginPaths(t.TempDir(), t.TempDir())
			write := func(path, text string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			h := trayHashes{client: sha256.Sum256([]byte("client"))}
			write(p.held, "client")
			if which != "clean" {
				write(p.stock, "stock")
				h.stock = sha256.Sum256([]byte("stock"))
			}
			if err := os.WriteFile(p.record, append(h.stock[:], h.client[:]...), 0600); err != nil {
				t.Fatal(err)
			}
			if actual, e := p.load(); e != nil || actual != h {
				t.Fatal("invalid receipt")
			}
			switch which {
			case "interrupted":
				if err := moveNew(p.stock, p.old); err != nil {
					t.Fatal(err)
				}
			case "occupied":
				write(p.client, "other")
			case "corrupt":
				write(p.stock, "other")
			case "changed-record":
				write(p.record, "x")
				if _, e := p.load(); e == nil {
					t.Fatal("short record")
				}
				return
			case "canceled":
				cancel()
			case "hardlink":
				if e := os.Link(p.stock, p.stock+".second"); e != nil {
					t.Fatal(e)
				}
			}
			err := p.change(ctx, h, true)
			if which != "clean" && which != "migrated" && which != "interrupted" {
				if err == nil {
					t.Fatal("unexpected startup change")
				}
				if _, e := os.Stat(p.stock); e != nil {
					t.Fatal("lost stock")
				}
				if _, e := os.Stat(p.held); e != nil {
					t.Fatal("lost staged client")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, enable := range []bool{true, false, false, true, false} {
				if e := p.change(ctx, h, enable); e != nil {
					t.Fatal(e)
				}
				if on, between, e := p.current(h); e != nil || between || on != enable {
					t.Fatal("not reversible")
				}
			}
		})
	}
}
