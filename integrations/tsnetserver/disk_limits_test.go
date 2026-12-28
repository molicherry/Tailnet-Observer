package main

import (
	"context"
	"strings"
	"testing"
)

func TestServerDiskLimits(t *testing.T) {
	settings := map[string]string{}
	lookup := func(name string) (string, bool) { s, ok := settings[name]; return s, ok }
	if b, err := serverDiskLimits(lookup); err != nil || b.DatabaseMiB != 0 || b.WALMiB != 0 {
		t.Fatal("default", b, err)
	}
	settings["OBSERVER_SERVER_DB_MIB"] = "6144"
	settings["OBSERVER_SERVER_WAL_MIB"] = "128"
	if b, err := serverDiskLimits(lookup); err != nil || b.DatabaseMiB != 6144 || b.WALMiB != 128 {
		t.Fatal("configured", b, err)
	}
	for _, raw := range []string{"", "-1", "0", "+8", "08", " 30", "7", "4097", "64;&unknown", "18446744073709551616", "secret-value"} {
		settings["OBSERVER_SERVER_WAL_MIB"] = raw
		if _, err := serverDiskLimits(lookup); err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Fatal("invalid input was accepted or disclosed")
		}
	}
	t.Setenv("OBSERVER_SERVER_DB_MIB", "63")
	opened := false
	err := serveProfile(t.Context(), t.TempDir(), &listenerConfig{}, false, nil, func(context.Context, string, *listenerConfig) (privateEndpoint, error) {
		opened = true
		panic("unexpected listener")
	})
	if err == nil || opened {
		t.Fatal("invalid local limit must fail before opening the server")
	}
}
