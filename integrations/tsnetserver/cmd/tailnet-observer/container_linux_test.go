//go:build observer_container && !android

package main

import "testing"

func TestOnlyBundledDaemon(t *testing.T) {
	v := "/usr/local/bin/tailscaled\x00--tun=tailscale0\x00--statedir=/var/lib/observer-tailscaled\x00--socket=/run/tailscale/tailscaled.sock\x00--port=0\x00"
	for _, p := range []string{"docker-init\n", "tini\n", "catatonit\n"} {
		if !coreCommand(p, []byte(v)) {
			t.Fatal("container rejected")
		}
	}
	for _, s := range []struct{ parent, cmd string }{
		{"systemd", v}, {"tini", "tailscaled\x00"}, {"docker-init", v + "--extra\x00"}, {"docker-init", v[1:]},
	} {
		if coreCommand(s.parent, []byte(s.cmd)) {
			t.Fatal("unexpected daemon accepted")
		}
	}
	for _, args := range [][]string{{}, {"login-key", "argument"}, {"login-key-window"}, {"logout"}} {
		if containerLogin(t.Context(), args) == nil {
			t.Fatal("accepted command")
		}
	}
}
