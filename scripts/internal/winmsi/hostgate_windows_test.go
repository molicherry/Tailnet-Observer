//go:build integration && msireadback && msihostlab && !msiprepare

package winmsi

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"flag"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Both supported host families must still reject an existing stock client.
// Kept out of the database reader, the package builder and normal CI.
var hostCase = flag.String("host-case", "", "stock-workstation or stock-server")

func checkStockSession(ctx context.Context, path string, workstation bool) error {
	return runAppSearch(ctx, path, func(db, session handle) error {
		productType := "MsiNTProductType = 3"
		if workstation {
			productType = "MsiNTProductType = 1"
		}
		if err := evalHostCondition(ctx, session, "VersionNT64 AND NOT Installed AND "+productType, true, "fresh product and OS type"); err != nil {
			return err
		}
		if !workstation {
			if err := evalHostCondition(ctx, session, `WININSTALL = "Server" AND (WINBUILD = "20348" OR WINBUILD = "26100")`, true, "Server Desktop Experience"); err != nil {
				return err
			}
		}
		for _, fact := range []struct{ name, expr string }{
			{"architecture", `NATIVEARCH = "AMD64"`},
			{"Windows major", `WINMAJOR = "#10"`},
			{"stock service path", "SERVICEIMAGE"},
			{"stock service type", `SERVICETYPE = "#16"`},
			{"stock state directory", "CLIENTSTATE"},
			{"stock program directory", "ORIGINALDIR"},
			{"absent Full directory", "NOT KITROOT"},
		} {
			if err := evalHostCondition(ctx, session, fact.expr, true, fact.name); err != nil {
				return err
			}
		}
		// Check every actual row, independent of the order returned by MSI.
		rules := map[string]struct {
			label string
			want  bool
		}{
			"Installed OR (" + platform + ")":         {"supported Windows x64", true},
			"Installed OR (" + cleanHost + ")":        {"clean host", false},
			"NOT Installed OR (" + ownedService + ")": {"maintenance guard on fresh install", true},
		}
		if err := query(ctx, db, "SELECT `Condition` FROM `LaunchCondition`", func(row handle) error {
			expression, err := field(row, 1)
			if err != nil {
				return err
			}
			rule, ok := rules[expression]
			if !ok {
				return errors.New("unexpected or duplicate launch condition")
			}
			delete(rules, expression)
			return evalHostCondition(ctx, session, expression, rule.want, rule.label)
		}); err != nil {
			return err
		}
		if len(rules) != 0 {
			return errors.New("missing launch condition")
		}
		return ctx.Err()
	})
}

func inspectStockKit(ctx context.Context, dist, scratch string, key ed25519.PublicKey, workstation bool) (err error) {
	// Keep the same ordinary file locked from verification of the detached
	// signature and exact tables through the end of the condition session.
	path := filepath.Join(dist, fileName)
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(h)) }()
	if err := readSignedMSI(ctx, dist, scratch, key); err != nil {
		return err
	}
	if err := windowsfull.CheckPackageDriver(ctx, filepath.Join(scratch, "checked")); err != nil {
		return err
	}
	return checkStockSession(ctx, path, workstation)
}

func TestWindowsHostGate(t *testing.T) {
	workstation := *hostCase == "stock-workstation"
	if !workstation && *hostCase != "stock-server" {
		t.Fatal("explicit stock host case required")
	}
	key, err := hex.DecodeString(*readbackKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatal("independent test public key required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	before, err := windowsfull.InspectOriginal(ctx)
	if err != nil || before.Workstation != workstation || before.ServerX64 == workstation || before.Service != "running" || before.Layout != "standard" || before.Destination != "missing" {
		t.Fatal("expected a running standard original client and no Full directory on the specified platform")
	}
	// Resolve known folders only. Do not open the original state, create a
	// directory, or enter the service handoff path.
	locations, err := windowsfull.LocalTrialPaths()
	if err != nil || locations.Core(false) == locations.Core(true) || locations.OriginalState == locations.Profile {
		t.Fatal("supported platform did not resolve separate trial paths")
	}
	dist, scratch := t.TempDir(), t.TempDir()
	if err := readTransfer(ctx, *readbackZIP, dist); err != nil {
		t.Fatal("unpack fixed test layout", err)
	}
	gateErr := inspectStockKit(ctx, dist, scratch, key, workstation)
	after, err := windowsfull.InspectOriginal(ctx)
	if err != nil || before != after {
		t.Error("original client status changed or could not be verified")
	}
	if gateErr != nil {
		t.Fatal("verify stock host", gateErr)
	}
	t.Logf("OS accepted=true, server=%t, clean host=false, fresh maintenance guard=true, installation eligible=false", before.ServerX64)
}
