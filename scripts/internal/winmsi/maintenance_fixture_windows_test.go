//go:build integration && msisearchfixture && !msihostlab && !msiprepare

package winmsi

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only properties of the restricted session for our synthetic package are
// changed. In particular no installed product is opened or reconfigured.
func setFixtureProperty(session handle, name, value string) error {
	key, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	v, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return err
	}
	code, _, _ := installer.NewProc("MsiSetPropertyW").Call(uintptr(session), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(v)))
	return check(code, "set fixture property "+name)
}

// Interpret the type 51 format strings as data. Never run custom actions or
// dispatch actions read from the sequence table.
func formatFixtureValue(session handle, value string) (out string, err error) {
	v, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return "", err
	}
	record, _, _ := msiNewRecord.Call(0)
	if record == 0 {
		return "", errors.New("could not create format record")
	}
	defer handle(record).close(&err)
	code, _, _ := installer.NewProc("MsiRecordSetStringW").Call(record, 0, uintptr(unsafe.Pointer(v)))
	if err := check(code, "set format string"); err != nil {
		return "", err
	}
	var b [2048]uint16
	n := uint32(len(b))
	code, _, _ = installer.NewProc("MsiFormatRecordW").Call(uintptr(session), record, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)))
	if err := check(code, "format session value"); err != nil {
		return "", err
	}
	return windows.UTF16ToString(b[:]), nil
}

func maintenanceValues(ctx context.Context, db, session handle) (string, error) {
	dir, err := formatFixtureValue(session, "[InstallDir]")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) || !strings.EqualFold(filepath.Base(filepath.Clean(dir)), "Tailnet Observer Full") {
		return "", errors.New("unexpected development installation directory")
	}
	exe := filepath.Join(dir, "tailscaled.exe")
	want := map[string]string{"ExpectedService": `"` + exe + `"`, "ExpectedExpandable": `#%"` + exe + `"`, "ExpectedUnquoted": exe, "ExpectedRaw": "#%" + exe}
	err = query(ctx, db, "SELECT `Source`, `Target` FROM `CustomAction` WHERE `Type` = 51", func(row handle) error {
		name, e := field(row, 1)
		if e != nil {
			return e
		}
		template, e := field(row, 2)
		if e != nil {
			return e
		}
		target, ok := want[name]
		if !ok {
			return errors.New("unexpected or duplicate fixture property")
		}
		delete(want, name)
		got, e := formatFixtureValue(session, template)
		if e != nil {
			return e
		}
		if got != target {
			return fmt.Errorf("unexpected service template for %s", name)
		}
		return setFixtureProperty(session, name, got)
	})
	if err != nil {
		return "", err
	}
	if len(want) != 0 {
		return "", errors.New("missing service template")
	}
	return exe, nil
}

// Exercise the package's conditions under native Windows Installer semantics.
// Installed and REMOVE here are test inputs. Only a disposable supported host
// can establish the actual state and sequencing of a real installation.
func TestMSIClientShortcut(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	path := nativeSearchPackage(t, ctx, "none")
	if err := runAppSearch(ctx, path, func(_, session handle) error {
		for _, v := range []string{"", "1", "0", "other"} {
			if e := setFixtureProperty(session, "OBSERVERDESKTOP", v); e != nil {
				return e
			}
			if e := evalHostCondition(ctx, session, standaloneLink, v != "1", "standalone desktop"); e != nil {
				return e
			}
			if e := evalHostCondition(ctx, session, cleanHost, true, "unchanged installation decision"); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMSINativeMaintenance(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	path := nativeSearchPackage(t, ctx, "none")
	for _, tc := range []struct {
		name, image, serviceType, remove string
		owned, blockMaintenance          bool
	}{
		{"removed_service", "", "", "ALL", true, false},
		{"quoted", `"[exe]"`, "#16", "ALL", true, false},
		{"expandable_quoted", `#%"[exe]"`, "#16", "all", true, false},
		{"unquoted", "[exe]", "#16", "ALL", true, false},
		{"expandable_raw", "#%[exe]", "#16", "ALL", true, false},
		{"different_path", `"[exe].other"`, "#16", "ALL", false, false},
		{"missing_path", "", "#16", "ALL", false, false},
		{"modify", `"[exe]"`, "#16", "", true, true},
		{"partial_remove", `"[exe]"`, "#16", "Full", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runAppSearch(ctx, path, func(db, session handle) error {
				if err := evalHostCondition(ctx, session, cleanHost, true, "fresh fixture"); err != nil {
					return err
				}
				exe, err := maintenanceValues(ctx, db, session)
				if err != nil {
					return err
				}
				image := strings.Replace(tc.image, "[exe]", exe, 1)
				for _, p := range [][2]string{{"Installed", "1"}, {"SERVICEIMAGE", image}, {"SERVICETYPE", tc.serviceType}, {"REMOVE", tc.remove}} {
					if err := setFixtureProperty(session, p[0], p[1]); err != nil {
						return err
					}
				}
				if err := evalHostCondition(ctx, session, "Installed", true, "simulated maintenance"); err != nil {
					return err
				}
				if err := evalHostCondition(ctx, session, cleanHost, false, "installed is not a fresh machine"); err != nil {
					return err
				}
				launch := map[string]bool{
					"Installed OR (" + platform + ")":         true,
					"Installed OR (" + cleanHost + ")":        true,
					"NOT Installed OR (" + ownedService + ")": tc.owned,
				}
				if err := query(ctx, db, "SELECT `Condition` FROM `LaunchCondition`", func(row handle) error {
					cond, err := field(row, 1)
					if err != nil {
						return err
					}
					want, ok := launch[cond]
					if !ok {
						return errors.New("unexpected or duplicate launch condition")
					}
					delete(launch, cond)
					return evalHostCondition(ctx, session, cond, want, "maintenance eligibility")
				}); err != nil {
					return err
				}
				if len(launch) != 0 {
					return errors.New("missing launch condition")
				}
				// These are individual condition results, not permission to run a
				// later action if a preceding launch or maintenance guard refused.
				full := strings.EqualFold(tc.remove, "ALL")
				rules := map[string]bool{"GuardMaintenance": tc.blockMaintenance, "StopServices": full, "DeleteServices": full, "InstallServices": false, "StartServices": false}
				if err := query(ctx, db, "SELECT `Action`, `Condition` FROM `InstallExecuteSequence`", func(row handle) error {
					name, e := field(row, 1)
					if e != nil {
						return e
					}
					want, ok := rules[name]
					if !ok {
						return nil
					}
					expr, e := field(row, 2)
					if e != nil {
						return e
					}
					delete(rules, name)
					return evalHostCondition(ctx, session, expr, want, name)
				}); err != nil {
					return err
				}
				if len(rules) != 0 {
					return errors.New("missing maintenance conditions")
				}
				return ctx.Err()
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
