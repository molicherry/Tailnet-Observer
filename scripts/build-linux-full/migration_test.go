package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostOnlyMigrationTemplates(t *testing.T) {
	for name, required := range map[string][]string{
		"systemd/observer-migrate-recover.timer": {
			"Unit=observer-migrate-recover.service", "OnBootSec=15s", "OnUnitInactiveSec=15s", "WantedBy=timers.target",
		},
		"systemd/observer-migrate-recover.service": {
			"Type=oneshot", "ExecStart=/opt/observer-full/bin/observer-migrate watch", "UMask=0077", "LimitCORE=0", "NoNewPrivileges=yes",
		},
		"systemd/observer-tailscaled.service": {
			"ConditionPathExists=!/run/tailscale", "ConditionPathExists=!/sys/class/net/tailscale0",
			"RuntimeDirectory=tailscale", "RuntimeDirectoryPreserve=no", "ExecStartPre=/opt/observer-full/preflight.sh start",
			"ConditionFileIsExecutable=/opt/observer-full/bin/tailscaled", "ExecStartPre=/opt/observer-full/bin/observer-migrate guard-start",
			"ExecStart=/opt/observer-full/bin/tailscaled --tun=tailscale0 --statedir=/var/lib/observer-tailscaled --socket=/run/tailscale/tailscaled.sock --port=0",
		},
		".dockerignore": {"bin/observer-migrate"},
		"Dockerfile":    nil, "compose.yaml": nil, "systemd/observer-agent-full.service": nil,
	} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "full", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		data := string(raw)
		for _, line := range required {
			if !strings.Contains("\n"+data+"\n", "\n"+line+"\n") {
				t.Errorf("%s missing %s", name, line)
			}
		}
		if required == nil && (strings.Contains(data, "observer-migrate") || strings.Contains(data, "systemctl")) {
			t.Errorf("unexpected service control in %s", name)
		}
		if strings.Contains(data, "Conflicts=tailscaled.service") || strings.Contains(data, "--state=/var/lib/tailscale/") {
			t.Errorf("unattended replacement or shared original state in %s", name)
		}
	}
}
