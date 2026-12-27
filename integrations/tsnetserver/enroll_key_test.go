package main

import "testing"

func TestStandaloneKeyOptIn(t *testing.T) {
	for _, args := range [][]string{{"--auth-key"}, {"--mode", "auto", "--auth-key"}, {"--mode", "host", "--auth-key"},
		{"--mode", "standalone", "--auth-key", "value"}, {"--mode", "standalone", "--auth-key=value"},
		{"--mode", "standalone", "--auth-key", "--auth-key"}} {
		if _, _, err := parseServerOptions(args); err == nil {
			t.Fatal("unexpected enrollment target or inline key")
		}
	}
	for _, args := range [][]string{{"--mode", "standalone", "--auth-key"}, {"--mode", "standalone", "--auth-key", "--https", "relay.example.invalid", "--ipv6"}} {
		m, o, err := parseServerOptions(args)
		if err != nil || m != modeStandalone || !o.keyPrompt || o.ipv6 != (len(args) > 3) {
			t.Fatal("missing standalone prompt")
		}
	}
	if _, err := parseFieldOptions([]string{"--auth-key"}); err == nil {
		t.Fatal("Lite cannot start network enrollment")
	}
}
