//go:build integration && desktoplab

package main

import (
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
)

func TestLocalReadOnly(t *testing.T) {
	d := newDesktop()
	d.start(t.Context())
	defer d.stop(t.Context())
	v, err := d.Inspect()
	if err != nil || v.At.IsZero() || v.Platform.WindowsBuild == 0 || v.Platform.Ready {
		t.Fatal("unexpected inspection", err)
	}
	if v.Versions.Desktop != buildversion.Current || v.Versions.Base != "1.106.6" || v.Service.Startup == "" ||
		v.Service.State != "running" && v.Versions.Kind != "unknown" {
		t.Fatal("inconsistent local version or startup information")
	}
	if v.Service.Location != "adjacent" && v.Controls != nil {
		t.Fatal("unrelated service has local controls")
	}
	t.Logf("system=%s service=%s service_location=%s startup=%s version_kind=%s network_state_available=%t counts_available=%t", v.Platform.NativeArch, v.Service.State, v.Service.Location, v.Service.Startup, v.Versions.Kind, v.Network.State != "unknown", v.Network.Peers != nil)
}
