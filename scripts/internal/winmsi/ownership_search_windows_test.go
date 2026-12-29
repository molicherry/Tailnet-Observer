//go:build windows && amd64 && integration && msisearchfixture && !msihostlab && !msiprepare

package winmsi

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Use the actual Windows Installer expression engine in a restricted,
// read-only package session. The test does not call InstallInitialize,
// execute a service action, or modify a machine product.
func TestOwnerNativeConditions(t *testing.T) {
	path := buildTestOwner(t)
	err := runAppSearch(t.Context(), path, func(_, session handle) error {
		set := func(key, value string) {
			t.Helper()
			k, e := windows.UTF16PtrFromString(key)
			if e != nil {
				t.Fatal(e)
			}
			v, e := windows.UTF16PtrFromString(value)
			if e != nil {
				t.Fatal(e)
			}
			code, _, _ := installer.NewProc("MsiSetPropertyW").Call(uintptr(session), uintptr(unsafe.Pointer(k)), uintptr(unsafe.Pointer(v)))
			if e := check(code, "synthetic property"); e != nil {
				t.Fatal(e)
			}
		}
		expect := func(expression string, want bool) {
			t.Helper()
			if e := evalHostCondition(t.Context(), session, expression, want, "ownership"); e != nil {
				t.Fatal(expression, e)
			}
		}
		expect(ownerReady, false)
		for _, key := range strings.Split(ownerInputs, " OR ") {
			set(key, "")
		}
		expect(ownerInputs, false)
		for _, key := range strings.Split(ownerInputs, " OR ") {
			set(key, "external")
			expect(ownerInputs, true)
			set(key, "")
		}
		required := []string{"OWNERSTAGE", "KITROOT", "CLIENTSTATE", "RECOVERYIMAGE", "RECOVERYTYPE"}
		for _, key := range required {
			set(key, "sentinel")
		}
		expect(ownerReady, true)
		for _, key := range required {
			set(key, "")
			expect(ownerReady, false)
			set(key, "sentinel")
		}
		for _, key := range []string{"SERVICEIMAGE", "SERVICETYPE", "STOCKOWNER", "STOCKBUNDLE", "Installed"} {
			set(key, "occupied")
			expect(ownerReady, false)
			set(key, "")
		}
		expect(guardMatches, false)
		for slot := 1; slot <= guardSlots; slot++ {
			for _, key := range []string{"ExpectedGuard", "ExpandedGuard"} {
				name := key + fmt.Sprint(slot)
				set(name, "other")
				expect(guardPair(slot), false)
				set(name, "sentinel")
				expect(guardPair(slot), true)
				set("MatchedGuard", "sentinel")
				expect(guardMatches, true)
				set("MatchedGuard", "other")
				expect(guardMatches, false)
				set("MatchedGuard", "")
				set(name, "")
			}
		}
		set("Installed", "1")
		set("SERVICEIMAGE", "unrelated")
		expect(ownedService, false)
		set("ExpectedService", "unrelated")
		expect(ownedService, true)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
