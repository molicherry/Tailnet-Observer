//go:build integration && wintunlab

package windowsfull

import (
	"flag"
	"runtime"
	"testing"
)

var driverDir = flag.String("wintun-dir", "", "existing local folder containing the pinned Wintun DLL")

func TestPinnedDriver(t *testing.T) {
	if *driverDir == "" {
		t.Fatal("provide -wintun-dir for this lab")
	}
	d, s, err := inspectDriver(t.Context(), *driverDir, runtime.GOARCH)
	t.Logf("arch=%s digest=%s authenticode=%s", runtime.GOARCH, d, s)
	if err != nil || d != "match" || s != "verified_cached" {
		t.Fatal("driver integrity or cached trust not established")
	}
}
