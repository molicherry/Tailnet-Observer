//go:build windows && amd64

package winmsi

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestManagedMSIContract(t *testing.T) {
	if productCode != windowsfull.CleanProduct || installerVersion != windowsfull.CleanVersion || !slices.Equal(payload, windowsfull.CleanFiles()) {
		t.Fatal("managed upgrade does not match the published clean installation")
	}
	for _, n := range payload {
		if windowsfull.CleanComponent(n) != componentID(n) {
			t.Fatal("unexpected component ID", n)
		}
	}
	// Only the table layout is under test. There is no executable payload.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, cabinet), []byte("placeholder"), 0600); err != nil {
		t.Fatal(err)
	}
	var files []file
	for i, n := range payload {
		files = append(files, file{ID: fmt.Sprintf("F%03d", i+1), Name: n, Size: 1})
	}
	clean := filepath.Join(dir, fileName)
	if err := writeDatabase(t.Context(), dir, clean, tables(files)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path       string
		own, other windowsfull.ManagedKind
	}{
		{clean, windowsfull.ManagedClean, windowsfull.ManagedOwner},
		{buildTestOwner(t), windowsfull.ManagedOwner, windowsfull.ManagedClean},
	} {
		if err := verifyManagedTables(t.Context(), tc.path, tc.own); err != nil {
			t.Fatal(tc.own, err)
		}
		if verifyManagedTables(t.Context(), tc.path, tc.other) == nil {
			t.Fatal("accepted registration for another source", tc.other)
		}
	}
}

// Read the same identifiers as the elevated updater. In particular, a
// component with the right GUID but a different key file must not pass.
// Only database queries are used, without creating an installation session.
func verifyManagedTables(ctx context.Context, path string, kind windowsfull.ManagedKind) (err error) {
	db, err := open(path, false)
	if err != nil {
		return err
	}
	defer db.close(&err)
	names, guid := windowsfull.CleanFiles(), windowsfull.CleanComponent
	product, name, version := windowsfull.CleanProduct, windowsfull.TrialName, windowsfull.CleanVersion
	if kind == windowsfull.ManagedOwner {
		names, guid = windowsfull.OwnershipFiles(), release.WindowsOwnerComponent
		product, name, version = release.WindowsOwnerProduct, release.WindowsOwnerName, release.WindowsCoreBase
	} else if kind != windowsfull.ManagedClean {
		return fmt.Errorf("unknown installation kind")
	}
	props := map[string]string{
		"ProductCode": product, "ProductName": name, "ProductVersion": version,
		"Manufacturer": "Tailnet Observer", "ALLUSERS": "1",
	}
	if err := query(ctx, db, "SELECT `Property`, `Value` FROM `Property`", func(record handle) error {
		k, e := field(record, 1)
		if e != nil {
			return e
		}
		if want, ok := props[k]; ok {
			if actual, e := field(record, 2); e != nil || actual != want {
				return fmt.Errorf("unexpected MSI property %s", k)
			}
			delete(props, k)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(props) != 0 {
		return fmt.Errorf("missing machine registration fields")
	}
	comp := table{Name: "Component", Columns: "Component ComponentId Directory_ Attributes Condition KeyPath"}
	files := table{Name: "File", Columns: "File Component_ FileName"}
	service := table{Name: "ServiceInstall", Columns: "Name ServiceType StartType Component_"}
	for i, n := range names {
		id := fmt.Sprintf("F%03d", i+1)
		if kind == windowsfull.ManagedOwner {
			id = fmt.Sprintf("Owned%02d", i)
		}
		comp.Rows = append(comp.Rows, []string{"C" + id, guid(n), "InstallDir", "256", "", id})
		files.Rows = append(files.Rows, []string{id, "C" + id, fmt.Sprintf("OB%03d.BIN|%s", i+1, n)})
		if n == "tailscaled.exe" {
			service.Rows = append(service.Rows, []string{"Tailscale", "16", "2", "C" + id})
		}
	}
	for _, g := range []table{comp, files, service} {
		if err := checkTable(ctx, db, g); err != nil {
			return err
		}
	}
	return ctx.Err()
}
