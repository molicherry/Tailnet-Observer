//go:build linux && amd64

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func preservingLab() *lab {
	l := newLab()
	l.base.Version = "1.106.4-t495fc46e0"
	l.base.Identity.Device = hash([]byte("device"))
	l.base.Identity.Addresses = hash([]byte("addresses"))
	l.base.Daemon = hash([]byte("daemon"))
	l.live = l.base.Identity
	return l
}

func TestLinuxPreservationRecovery(t *testing.T) {
	for _, scenario := range []string{"confirm", "identity", "device", "ips", "policy", "pending", "expired", "reboot", "incompatible", "interrupted", "unknown", "windows"} {
		t.Run(scenario, func(t *testing.T) {
			l := preservingLab()
			var tx transaction
			if scenario == "incompatible" {
				l.base.Version = "1.106.2"
			}
			e := execute(t.Context(), l, &tx, command{action: "begin", preserve: true})
			if scenario == "incompatible" {
				if !errors.Is(e, errPreserve) || l.mutations != 0 || tx.ID != "" {
					t.Fatal("mutated an incompatible original")
				}
				return
			}
			if e != nil || tx.Phase != awaitingIdentity || tx.Schema != linuxPreserveSchema || tx.Candidate != l.base.Identity.Node {
				t.Fatal(e, tx.Phase)
			}
			data, err := json.Marshal(tx)
			if err != nil {
				t.Fatal(err)
			}
			if got, e := decodeJournal(data); e != nil || got != tx {
				t.Fatal("durable record", e)
			}
			var out bytes.Buffer
			if err := report(&out, command{action: "begin"}, tx, nil); err != nil || !strings.Contains(out.String(), "--same-node") || strings.Contains(out.String(), "tailscale up") || strings.Contains(out.String(), " up --accept-dns") {
				t.Fatal("unsafe guidance")
			}
			switch scenario {
			case "windows", "unknown":
				if scenario == "windows" {
					tx.Schema = preserveSchema
				} else {
					tx.Schema = 9
				}
				raw, err := json.Marshal(tx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := decodeJournal(raw); !errors.Is(err, errInvalid) {
					t.Fatal("invalid journal accepted")
				}
				return
			case "confirm":
				if e = execute(t.Context(), l, &tx, command{action: "verify", sameNode: true, id: tx.ID}); e != nil || tx.Phase != verified {
					t.Fatal(e)
				}
				l.must(t, "confirm")
				if l.disk.Phase != committed || !l.autoStart {
					t.Fatal("policy not inherited")
				}
				l.must(t, "rollback")
			case "interrupted":
				tx.Phase = switching
				if err := execute(t.Context(), l, &tx, command{action: "watch"}); err != nil {
					t.Fatal(err)
				}
			default:
				switch scenario {
				case "identity":
					l.live.Node = hash([]byte("other"))
				case "device":
					l.live.Device = hash([]byte("changed device"))
				case "ips":
					l.live.Addresses = hash([]byte("changed addresses"))
				case "policy":
					l.live.Policy.Routes = !l.live.Policy.Routes
				case "pending":
					l.pending = true
				case "expired":
					l.at.Uptime += 16 * time.Minute
				case "reboot":
					l.at.Boot = hash([]byte("boot change"))
				}
				if err := l.run(t.Context(), "watch"); err == nil {
					t.Fatal("accepted a changed identity or expired trial")
				}
			}
			if l.disk.Phase != restored {
				t.Fatal("did not restore", l.disk.Phase)
			}
		})
	}
}
