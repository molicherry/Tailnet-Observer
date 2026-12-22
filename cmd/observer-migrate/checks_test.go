package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestOriginalVersionByPlatform(t *testing.T) {
	for _, version := range []string{"1.106.5", "1.106.6", "1.106.6-tbd219a182-g123456789"} {
		if nativeVersionFor("linux", version) || !nativeVersionFor("windows", version) {
			t.Errorf("wrong platform for %s", version)
		}
	}
	for _, platform := range []string{"linux", "windows"} {
		for _, version := range []string{"1.106.5-dev", "1.106.06", "1.106.6-dev", "1.106.6-unknown", "1.106.7", "1.107.0"} {
			if nativeVersionFor(platform, version) {
				t.Errorf("unreviewed original %s on %s", version, platform)
			}
		}
	}
}

func TestStorageAndVersionCompatibility(t *testing.T) {
	for _, v := range []string{"1.106.4", "1.104.1-tabcdef001", "1.100.0-tabcdef01-gfdf121231"} {
		if !nativeVersion(v) {
			t.Fatalf("unrecognized stable track %s", v)
		}
	}
	for _, v := range []string{"", "1.106.7", "1.108.0", "1.105.0", "2.0.0", "01.1.1", "1.102.1-other", "1.102.1\n", fullVersion} {
		if nativeVersion(v) {
			t.Fatalf("unsafe version %s", v)
		}
	}
	if !fileStore([]byte(`{"_machinekey":"synthetic","example":"opaque","empty":""}`)) || fileStore([]byte(`{"_machinekey":""}`)) {
		t.Fatal("registered file store not recognized")
	}
	for _, bad := range []string{`{}`, `null`, `{"key":{},"nonce":"x","data":"y"}`, `{"_machinekey":"x","data":"y"}`, `{"_machinekey":null}`, `{"_machinekey":{}}`, "{"} {
		if fileStore([]byte(bad)) {
			t.Fatal("unexpected store recognized")
		}
	}
	if stockUnit([]byte("custom")) {
		t.Fatal("custom service template accepted")
	}
}

func TestOnlyStandardPackageArguments(t *testing.T) {
	valid := []byte("# example\nPORT=\"41641\"\n\nFLAGS=\"\"\n")
	port, err := defaultPort(valid)
	if err != nil || port != "41641" {
		t.Fatal("standard defaults", err)
	}
	for _, extra := range []string{"FLAGS=\"--tun=other\"", "PORT=\"2\"", "OTHER=value"} {
		if _, err := defaultPort(append(bytes.Clone(valid), extra...)); !errors.Is(err, errCustom) {
			t.Fatal("unexpected directive")
		}
	}
	for _, v := range []string{"", "-1", "65536", "02", "3 and 4", "\"1"} {
		if _, err := defaultPort([]byte("FLAGS=\"\"\nPORT=" + v)); err == nil {
			t.Fatal("invalid port")
		}
	}
	old, fresh := string(expectedArgs(false, port)), string(expectedArgs(true, ""))
	if !strings.Contains(old, "--state="+oldState+"\x00") || strings.Contains(old, newDir) || !strings.Contains(fresh, "--statedir="+newDir+"\x00") || strings.Contains(fresh, oldDir) || !strings.HasSuffix(fresh, "--port=0\x00") {
		t.Fatal("wrong service ownership")
	}
}

const testStatus = `{"Version":"1.106.4","BackendState":"Running","TUN":true,
"TailscaleIPs":["100.64.0.10"],"Self":{"ID":"client-a","InNetworkMap":true},
"CurrentTailnet":{"StableID":"network-test","MagicDNSEnabled":true}}`

func TestStatusAndPreferences(t *testing.T) {
	now := time.Unix(1700000000, 0)
	ips := []netip.Addr{netip.MustParseAddr("100.64.0.10")}
	for name, change := range map[string]func(*localStatus, *preferences){
		"ok":               func(*localStatus, *preferences) {},
		"logout":           func(s *localStatus, p *preferences) { p.LoggedOut = true },
		"expired":          func(s *localStatus, p *preferences) { s.Self.Expired = true },
		"key deadline":     func(s *localStatus, p *preferences) { s.Self.KeyExpiry = &now },
		"node missing":     func(s *localStatus, p *preferences) { s.Self = nil },
		"offline":          func(s *localStatus, p *preferences) { s.Self.InNetworkMap = false },
		"not running":      func(s *localStatus, p *preferences) { s.BackendState = "NeedsLogin" },
		"userspace":        func(s *localStatus, p *preferences) { s.TUN = false },
		"foreign control":  func(s *localStatus, p *preferences) { p.ControlURL = "https://example.invalid" },
		"address missing":  func(s *localStatus, p *preferences) { s.TailscaleIPs = nil },
		"kernel mismatch":  func(s *localStatus, p *preferences) { s.TailscaleIPs[0] = netip.MustParseAddr("100.64.0.20") },
		"network missing":  func(s *localStatus, p *preferences) { s.CurrentTailnet = nil },
		"empty network":    func(s *localStatus, p *preferences) { s.CurrentTailnet.StableID = "" },
		"subnet router":    func(s *localStatus, p *preferences) { p.AdvertiseRoutes = []opaqueEntry{{}} },
		"exit node":        func(s *localStatus, p *preferences) { p.ExitNodeID = "another" },
		"firewall changed": func(s *localStatus, p *preferences) { p.NetfilterMode = 1 },
		"web client":       func(s *localStatus, p *preferences) { p.RunWebClient = true },
		"remote config":    func(s *localStatus, p *preferences) { p.RemoteConfig = true },
		"operator":         func(s *localStatus, p *preferences) { p.OperatorUser = "operator" },
	} {
		t.Run(name, func(t *testing.T) {
			var st localStatus
			var p preferences
			if json.Unmarshal([]byte(testStatus), &st) != nil || json.Unmarshal([]byte(`{"ControlURL":"https://login.tailscale.com","NetfilterMode":2,"WantRunning":true,"CorpDNS":true,"RunSSH":true,"ExitNodeIP":""}`), &p) != nil {
				t.Fatal("invalid fixture")
			}
			change(&st, &p)
			got, err := identify(st, p, ips, now)
			if name == "ok" {
				if err != nil || !got.Policy.DNS || !got.Policy.SSH || !got.Policy.MagicDNS || got.Node != hash([]byte("client-a")) {
					t.Fatal("baseline", err)
				}
				return
			}
			if err == nil || got != (identity{}) {
				t.Fatal("unsupported status accepted")
			}
		})
	}
}
