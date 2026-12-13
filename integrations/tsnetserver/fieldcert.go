package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
)

var errFieldCertificate = errors.New("scheme C requires a dedicated Linux user, system trust and private field certificate files")

func fieldTLS(domain string, chain, key []byte, roots *x509.CertPool) (*tls.Config, error) {
	if !validFieldDomain(domain) {
		return nil, errFieldCertificate
	}
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return nil, errTLS
	}
	cfg, err := verifiedTLS(domain, pair, roots)
	if err != nil {
		return nil, err
	}
	return pinServerName(cfg, domain), nil
}

func serviceTLS(root, domain string) (*tls.Config, error) {
	_, fileSet := os.LookupEnv("SSL_CERT_FILE")
	_, dirSet := os.LookupEnv("SSL_CERT_DIR")
	if !validFieldDomain(domain) || fileSet || dirSet || !privatePath(filepath.Join(root, "fullchain.pem"), false) {
		return nil, errTLS
	}
	cfg, err := loadTLS(root, domain)
	if err != nil {
		return nil, errTLS
	}
	return pinServerName(cfg, domain), nil
}

func pinServerName(cfg *tls.Config, domain string) *tls.Config {
	// A wildcard or multi-SAN certificate must not widen this pairing.
	cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != domain {
			return nil, errTLS
		}
		return nil, nil
	}
	return cfg
}
