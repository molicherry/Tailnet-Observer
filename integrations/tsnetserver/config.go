package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Only a completed trusted pairing can pin a legacy host which cannot
// report a stable network ID locally. A newer daemon must never downgrade.
type hostPairing struct {
	ReaderIP             string `json:"reader_ip"`
	RequirePairedNetwork bool   `json:"require_paired_network,omitempty"`
}

type settings struct {
	Host         *hostPairing              `json:"host,omitempty"`
	Namespace    protocol.NamespaceBinding `json:"namespace"`
	AgentID      string                    `json:"agent_id"`
	ReaderNodeID string                    `json:"reader_node_id"`
	AgentHash    string                    `json:"agent_sha256"`
	ReaderHash   string                    `json:"reader_sha256"`
	ServerIP     string                    `json:"server_tailnet_ip,omitempty"`
}

type listenerConfig struct {
	host     *hostPairing
	grant    server.PrivateConfig
	identity verifier
	port     string
	tls      *tls.Config
}

func (cfg *listenerConfig) listenAddress() (string, string) {
	ip := cfg.identity.serverIP
	if ip.IsValid() {
		return fieldNetwork(ip), net.JoinHostPort(ip.String(), cfg.port)
	}
	return "tcp", ":" + cfg.port
}

var errConfig = errors.New("invalid private configuration or permissions")
var errTLS = errors.New("cannot verify scheme C certificate, key or hostname")

func localRoot(path string) bool {
	if !filepath.IsAbs(path) || filepath.Dir(filepath.Clean(path)) == filepath.Clean(path) {
		return false
	}
	// Reject UNC, device paths and alternate data streams before touching
	// the file system. The operator must verify drive mapping and ACLs.
	return runtime.GOOS != "windows" || (len(filepath.VolumeName(path)) == 2 && !strings.Contains(path[2:], ":"))
}

func privatePath(path string, dir bool) bool {
	fi, err := os.Lstat(path)
	if err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0077 != 0) {
		return false
	}
	if dir {
		return fi.IsDir()
	}
	return fi.Mode().IsRegular() && fi.Size() > 0
}

func loadConfig(root string) (*listenerConfig, error) {
	path := filepath.Join(root, "config.json")
	if !localRoot(root) || !privatePath(root, true) || !privatePath(path, false) {
		return nil, errConfig
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errConfig
	}
	r := &io.LimitedReader{R: f, N: 16 << 10}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var s settings
	ok := d.Decode(&s) == nil && d.Decode(new(json.RawMessage)) == io.EOF && r.N > 0
	if f.Close() != nil || !ok {
		return nil, errConfig
	}
	u := ingest.Target(s.Namespace)
	if u == nil || u.Scheme+"://"+u.Host != s.Namespace.ServerURL ||
		len(s.AgentHash) != 64 || len(s.ReaderHash) != 64 {
		return nil, errConfig
	}
	cfg := &listenerConfig{port: u.Port(), identity: verifier{ns: s.Namespace}, host: s.Host}
	if s.ServerIP != "" {
		ip, err := netip.ParseAddr(s.ServerIP)
		if err != nil || ip.String() != s.ServerIP {
			return nil, errConfig
		}
		if _, err := fieldTarget(s.Namespace, ip); err != nil {
			return nil, errConfig
		}
		cfg.identity.serverIP = ip
	}
	cfg.grant = server.PrivateConfig{Namespace: s.Namespace, AgentID: s.AgentID, ReaderNodeID: s.ReaderNodeID, WhoIs: cfg.identity.whoIs, ServerIP: s.ServerIP}
	if cfg.host != nil {
		addr, err := netip.ParseAddr(cfg.host.ReaderIP)
		if err != nil || addr.String() != cfg.host.ReaderIP || !validFieldIP(addr) ||
			s.ServerIP == "" || addr == cfg.identity.serverIP || addr.BitLen() != cfg.identity.serverIP.BitLen() ||
			s.ReaderNodeID != s.Namespace.LocalNodeID || s.ReaderNodeID == s.Namespace.ServerNodeID {
			return nil, errConfig
		}
		cfg.grant.HostServer = true
	}
	if _, err := hex.Decode(cfg.grant.AgentDigest[:], []byte(s.AgentHash)); err != nil {
		return nil, errConfig
	}
	if _, err := hex.Decode(cfg.grant.ReaderDigest[:], []byte(s.ReaderHash)); err != nil {
		return nil, errConfig
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, errConfig
	}
	if cfg.port == "" {
		cfg.port = "80"
		if u.Scheme == "https" {
			cfg.port = "443"
		}
	}
	if port, err := strconv.ParseUint(cfg.port, 10, 16); err != nil || port == 0 {
		return nil, errConfig
	}
	if u.Scheme == "http" {
		ip, err := protocol.ParseTailnetIP(u.Hostname())
		if err != nil || (s.ServerIP != "" && cfg.identity.serverIP != ip) {
			return nil, errConfig
		}
		cfg.identity.serverIP = ip
		return cfg, nil
	}
	if s.ServerIP != "" {
		cfg.tls, err = serviceTLS(root, u.Hostname())
	} else {
		cfg.tls, err = loadTLS(root, u.Hostname())
	}
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

func loadTLS(root, host string) (*tls.Config, error) {
	cert, key := filepath.Join(root, "fullchain.pem"), filepath.Join(root, "privkey.pem")
	if _, err := netip.ParseAddr(host); err == nil || !strings.Contains(host, ".") || !privatePath(key, false) {
		return nil, errConfig
	}
	for _, label := range strings.Split(host, ".") {
		if !ingest.ValidHost(label) {
			return nil, errConfig
		}
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, errTLS
	}
	return verifiedTLS(host, pair, nil)
}

// Both service modes use system roots. Only offline tests supply a root pool.
func verifiedTLS(host string, pair tls.Certificate, roots *x509.CertPool) (*tls.Config, error) {
	if pair.Leaf == nil {
		return nil, errTLS
	}
	opts := x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: x509.NewCertPool()}
	for _, der := range pair.Certificate[1:] {
		issuer, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, errTLS
		}
		opts.Intermediates.AddCert(issuer)
	}
	if _, err := pair.Leaf.Verify(opts); err != nil {
		return nil, errTLS
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}, nil
}
