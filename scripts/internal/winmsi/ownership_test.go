package winmsi

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func ownershipFixture() []file {
	var files []file
	for j, n := range ownershipNames() {
		files = append(files, file{ID: fmt.Sprintf("Owned%02d", j), Name: n, Size: int64(1 + j)})
	}
	return files
}

func TestOwnershipInstallerContract(t *testing.T) {
	files := ownershipFixture()
	a, b := tables(files), ownershipTables(files)
	first, e := ownershipCode(b)
	if e != nil || first == "" {
		t.Fatal("invalid owner metadata", e)
	}
	next, e := ownershipCode(ownershipTables(files))
	if e != nil || first != next {
		t.Fatal("unstable package code")
	}
	files[0].Size++
	last, e := ownershipCode(ownershipTables(files))
	if e != nil || last == first {
		t.Fatal("package code not bound to file sizes")
	}
	byName := func(plan []table, key string) [][]string {
		for _, t := range plan {
			if t.Name == key {
				return t.Rows
			}
		}
		return nil
	}
	if productCode == release.WindowsOwnerProduct || byName(a, "Property")[0][1] != productCode || byName(b, "Property")[0][1] != release.WindowsOwnerProduct ||
		byName(a, "LaunchCondition")[1][0] == byName(b, "LaunchCondition")[1][0] || byName(b, "Shortcut") != nil {
		t.Fatal("independent and clean operations overlap")
	}
	for _, t1 := range b {
		if _, e := t1.text(); e != nil {
			t.Fatal(e)
		}
		for _, r := range t1.Rows {
			for i, v := range r {
				if strings.Fields(t1.Types)[i] == "S255" || strings.Fields(t1.Types)[i] == "s255" {
					if len(v) > 255 {
						t.Fatal("MSI column overflow", r[0])
					}
				}
			}
		}
	}
	for _, r := range byName(b, "CustomAction") {
		if !slices.Contains([]string{"19", "51"}, r[1]) {
			t.Fatal("executable CA", r)
		}
	}
	for _, r := range byName(b, "InstallExecuteSequence") {
		if strings.Contains(r[0], "InstallFiles") || r[0] == "RemoveFiles" && r[1] != `Installed AND REMOVE~="ALL"` {
			t.Fatal("unsafe payload mutation", r)
		}
	}
	if len(byName(b, "ServiceInstall")) != 1 || byName(b, "ServiceInstall")[0][1] != "Tailscale" ||
		byName(b, "ServiceControl")[1][2] != "160" || byName(b, "Media")[0][3] != "" {
		t.Fatal("incorrect service or media")
	}
	if len(byName(b, "File")) != len(payload)+3 {
		t.Fatal("inventory mismatch")
	}
	for _, row := range byName(b, "File") {
		_, filename, ok := strings.Cut(row[2], "|")
		if !ok || !slices.Contains(ownershipNames(), filename) {
			t.Fatal("unknown file in registered inventory")
		}
	}
}
