package linuxupdate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
	"time"
)

func manifestFor(tag string) []byte {
	var b bytes.Buffer
	for _, p := range Members() {
		suffix := tag
		if strings.HasPrefix(p, "systemd/") {
			suffix = ""
		}
		fmt.Fprintf(&b, "%s  %s\n", SHA([]byte(p+suffix)), p)
	}
	return b.Bytes()
}

func TestUpdateBindsBothKitsAndTrust(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	defer clear(key)
	der, e := x509.MarshalPKIXPublicKey(pub)
	if e != nil {
		t.Fatal(e)
	}
	trust := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	old, next := manifestFor("old"), manifestFor("new")
	m, r := fixture()
	a := r.Approval
	a.From = SHA(old)
	a.To = SHA(next)
	raw, e := a.Canonical()
	if e != nil {
		t.Fatal(e)
	}
	sig := ed25519.Sign(key, raw)
	now := time.Unix(m.clock.UTC, 0)
	got, e := Verify(trust, raw, sig, now, a.Version)
	if e != nil || got != a || got.Matches(old, next) != nil {
		t.Fatal("bad signed approval", e)
	}
	for _, bad := range [][]byte{nil, append(bytes.Clone(old), old...), bytes.Replace(old, []byte("bin/tailscale"), []byte("../payload"), 1), bytes.Replace(old, []byte("\n"), []byte("\r\n"), 1)} {
		test := a
		test.From = SHA(bad)
		if test.Matches(bad, next) == nil {
			t.Fatal("unknown instruction signed")
		}
	}
	changed := bytes.Replace(next, []byte(SHA([]byte("systemd/observer-agent-full.service"))), []byte(SHA([]byte("other"))), 1)
	a.To = SHA(changed)
	if a.Matches(old, changed) == nil {
		t.Fatal("unit change accepted")
	}
	for _, test := range []struct {
		pub, doc, signature []byte
		at                  time.Time
		name                string
	}{
		{append(bytes.Clone(trust), trust...), raw, sig, now, a.Version}, {trust, raw, sig[:63], now, a.Version},
		{trust, raw, sig, time.Unix(a.Issued-1, 0), a.Version}, {trust, raw, sig, time.Unix(a.Expires, 0), a.Version},
		{trust, raw, sig, now, "26a"}, {nil, raw, sig, now, a.Version},
		{trust, append(bytes.Clone(raw), ' '), sig, now, a.Version},
	} {
		if _, e := Verify(test.pub, test.doc, test.signature, test.at, test.name); e == nil {
			t.Fatal("authorization was mutable")
		}
	}
	extra := append([]byte("{\"sequence\":1,"), raw[1:]...)
	if _, e := Verify(trust, extra, ed25519.Sign(key, extra), now, a.Version); e == nil {
		t.Fatal("duplicate field")
	}
}
