package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func TestGuardRoleFollowsMeasuredCore(t *testing.T) {
	base := "\n" + release.WindowsWizard + "\n"
	recovery := base
	if windowsupdate.RestoredFull == windowsupdate.Full {
		t.Fatal("a new core must not acquire the restored 25d exception")
	}
	inventories := "Managed Full inventories: " + windowsupdate.Full + "/" + windowsupdate.Clean + "\n"
	maintenance := base + release.MaintenanceMark + "\n" + inventories
	for _, record := range []string{
		recovery, maintenance, "", recovery + base, recovery + inventories,
		base + release.MaintenanceMark + "\n", base + "Managed Full update v2.\n",
		maintenance + inventories, maintenance + windowsupdate.RestoredMark + "\n",
		recovery + windowsupdate.RestoredMark + "\n", recovery + "Restored x64 predecessor: unknown\n",
		base + release.MaintenanceMark + "\nManaged Full inventories: " + windowsupdate.Clean + "/" + windowsupdate.Full + "\n",
	} {
		for _, managed := range []bool{false, true} {
			want := (!managed && record == recovery) || (managed && record == maintenance)
			if validGuardRole([]byte(record), managed, windowsupdate.Full) != want ||
				validGuardRole([]byte(record), managed, windowsupdate.RestoredFull) ||
				validGuardRole([]byte(record), managed, "") {
				t.Fatal("incorrect guard role or inventory")
			}
		}
	}
}

func TestMigrationKitBoundaries(t *testing.T) {
	for _, args := range [][3]string{{"amd64", "", ""}, {"amd64", "msi", ""}, {"amd64", "msi", "trial"}, {"arm64", "", "trial"}} {
		if err := buildWindowsMode(t.Context(), "invalid", args[0], true, args[1], args[2], "", true); err == nil {
			t.Fatal("preserve mode outside of the dedicated x64 migration target")
		}
	}
	for _, args := range [][4]string{
		{"arm64", "", "driver", ""}, {"amd64", "msi", "driver", ""}, {"amd64", "", "", "public"},
	} {
		if err := buildWindows(t.Context(), "invalid", args[0], true, args[1], args[2], args[3]); err == nil {
			t.Fatal("mixed trial and standard kit")
		}
	}
	if key, err := pinned.ReadReleasePublicKey(""); key != "" || err != nil {
		t.Fatal("offline-only mode")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	raw, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw})
	path := filepath.Join(t.TempDir(), "public.pem")
	for i, input := range [][]byte{
		data, public, append(append([]byte{}, data...), data...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("synthetic")}), []byte("untrusted"),
	} {
		if err := os.WriteFile(path, input, 0600); err != nil {
			t.Fatal(err)
		}
		key, err := pinned.ReadReleasePublicKey(path)
		if i == 0 && (err != nil || key != hex.EncodeToString(public)) || i != 0 && (err == nil || key != "") {
			t.Fatal("key format", i)
		}
	}
}
