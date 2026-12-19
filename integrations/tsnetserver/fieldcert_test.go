package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
)

func TestFieldCertificateValidation(t *testing.T) {
	const domain = "observer.example.com"
	material := func(expired bool) ([]byte, []byte, *x509.CertPool) {
		t.Helper()
		cert, roots := newFieldTestCert(t, domain, expired)
		der, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}),
			pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), roots
	}
	chain, key, roots := material(false)
	cfg, err := fieldTLS(domain, chain, key, roots)
	if err != nil || cfg.MinVersion < tls.VersionTLS12 || cfg.GetConfigForClient == nil {
		t.Fatal("valid field certificate or SNI check missing")
	}
	for _, name := range []string{domain, "", "other.example.com"} {
		_, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{ServerName: name})
		if (err == nil) != (name == domain) {
			t.Error("incorrect SNI decision")
		}
	}
	expired, otherKey, otherRoots := material(true)
	badIssuer := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("invalid issuer")})
	for _, test := range []struct {
		name, host string
		cert, key  []byte
		roots      *x509.CertPool
	}{
		{"wrong domain", "other.example.com", chain, key, roots},
		{"untrusted issuer", domain, chain, key, otherRoots},
		{"expired", domain, expired, otherKey, otherRoots},
		{"wrong key", domain, chain, otherKey, roots},
		{"missing certificate", domain, nil, key, roots},
		{"missing key", domain, chain, nil, roots},
		{"malformed issuer", domain, append(chain, badIssuer...), key, roots},
	} {
		t.Run(test.name, func(t *testing.T) {
			if cfg, err := fieldTLS(test.host, test.cert, test.key, test.roots); cfg != nil || err != errTLS {
				t.Fatal("invalid certificate accepted or detailed error exposed")
			}
		})
	}
}

func TestFieldCertificatePreflight(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if cfg, err := fieldCertificate(ctx, "observer.example.com"); cfg != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("ignored preflight cancellation")
	}
	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "untrusted")
			if cfg, err := fieldCertificate(t.Context(), "observer.example.com"); cfg != nil || err != errFieldCertificate {
				t.Fatal("accepted trust override")
			}
		})
	}
}
