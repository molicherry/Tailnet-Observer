package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
)

func TestLocalVersionsDoNotExportBuildDetails(t *testing.T) {
	for _, tc := range []struct {
		raw, core, kind string
	}{
		{"1.106.6-dev-observer-full", "1.106.6", "observer-dev"},
		{"1.106.6-ERR-BuildInfo", "1.106.6", "unstamped"},
		{"1.106.6", "1.106.6", "reported"},
		{"1.104.2-tabcdef012-g123456789", "1.104.2", "reported"},
		{"1.108.0-tabcdef012", "1.108.0", "reported"},
		{"", "", "unknown"},
		{"1.106.6-dev-observer-full-private", "", "unknown"},
		{"1.106.6-tabcdef012\n", "", "unknown"},
		{"1.106.04", "", "unknown"},
		{"1.106.6-private", "", "unknown"},
		{"1.1000.0", "", "unknown"},
		{strings.Repeat("private", 1024), "", "unknown"},
	} {
		got := localVersions(tc.raw)
		if got.Desktop != buildversion.Current || got.Base != "1.106.6" || got.Kind != tc.kind || got.Core != tc.core {
			t.Fatal("unexpected version classification")
		}
		data, err := json.Marshal(got)
		if err != nil || strings.ContainsAny(string(data), "\n\r") || strings.Contains(string(data), "private") ||
			strings.Contains(string(data), "abcdef") || strings.Contains(string(data), "123456789") {
			t.Fatal("build details escaped")
		}
	}
}
