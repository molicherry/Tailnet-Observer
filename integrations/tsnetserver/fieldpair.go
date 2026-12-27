package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/term"
)

const (
	windowsPrefix = "TO1W."
	linuxPrefix   = "TO1L."
	maxFieldLine  = 1024
)

type pairProtocol struct {
	request, response, context string
}

var (
	testPairing    = pairProtocol{windowsPrefix, linuxPrefix, "Tailnet Observer field check v1"}
	servicePairing = pairProtocol{"TOP1W.", "TOP1L.", "Tailnet Observer private service v1"}
)

type fieldPair struct {
	src, dst                                          liveNode
	ns                                                protocol.NamespaceBinding
	agentID, writer, reader, fingerprint, restartCode string
}

var errFieldPair = errors.New("invalid pairing data, use the messages from this pairing session")

// Operators transfer the two public lines via a trusted SSH console.
// Never encode a bearer token, login URL or private key in these lines.
func publicLine(prefix string, n liveNode, key *ecdh.PublicKey, request, domain string) string {
	// The extension cannot be a v1 node ID. An A-only host rejects it
	// before enrollment. The unextended A transcript stays byte-compatible.
	var body []byte
	if domain != "" {
		body = []byte("!C1|" + domain + "|")
	}
	body = append(body, n.id+"|"+n.tailnet+"|"+n.ip.String()+"|"...)
	body = append(body, key.Bytes()...)
	if request != "" {
		sum := sha256.Sum256([]byte(request))
		body = append(body, sum[:]...)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(body)
}

func validFieldNode(n liveNode, domain string) bool {
	return ingest.ValidID(n.id) && ingest.ValidID(n.tailnet) && validFieldIP(n.ip) &&
		((domain == "" && n.ip.Is4()) || validFieldDomain(domain))
}

type fieldHello struct {
	node   liveNode
	key    *ecdh.PublicKey
	domain string
}

func parseFieldLine(line, prefix, request string) (fieldHello, error) {
	encoded, ok := strings.CutPrefix(line, prefix)
	if !ok || len(line) >= maxFieldLine {
		return fieldHello{}, errFieldPair
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return fieldHello{}, errFieldPair
	}
	domain := ""
	if rest, extended := bytes.CutPrefix(body, []byte("!C1|")); extended {
		raw, payload, found := bytes.Cut(rest, []byte{'|'})
		if !found || len(raw) == 0 {
			return fieldHello{}, errFieldPair
		}
		domain, body = string(raw), payload
	}
	parts := bytes.SplitN(body, []byte{'|'}, 4)
	if len(parts) != 4 {
		return fieldHello{}, errFieldPair
	}
	ip, err := netip.ParseAddr(string(parts[2]))
	n := liveNode{id: string(parts[0]), tailnet: string(parts[1]), ip: ip}
	if err != nil || !validFieldNode(n, domain) {
		return fieldHello{}, errFieldPair
	}
	keyData := parts[3]
	if request != "" {
		sum := sha256.Sum256([]byte(request))
		if len(keyData) != 32+len(sum) || !bytes.Equal(keyData[32:], sum[:]) {
			return fieldHello{}, errFieldPair
		}
		keyData = keyData[:32]
	}
	key, err := ecdh.X25519().NewPublicKey(keyData)
	if err != nil || publicLine(prefix, n, key, request, domain) != line {
		return fieldHello{}, errFieldPair
	}
	return fieldHello{n, key, domain}, nil
}

func validateFieldRequest(s string) (fieldHello, error) {
	return testPairing.validate(s)
}

func (mode pairProtocol) validate(s string) (fieldHello, error) {
	hello, err := parseFieldLine(s, mode.request, "")
	if err != nil {
		return fieldHello{}, err
	}
	// X25519 rejects low-order points at ECDH time. Check before
	// requesting approval for a new server, using a throwaway key.
	test, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return fieldHello{}, errFieldPair
	}
	check, err := test.ECDH(hello.key)
	clear(check)
	if err != nil {
		return fieldHello{}, errFieldPair
	}
	return hello, nil
}

func startFieldPair(src liveNode, domain string) (string, func(string) (fieldPair, error), error) {
	return testPairing.start(src, domain)
}

func (mode pairProtocol) start(src liveNode, domain string) (string, func(string) (fieldPair, error), error) {
	if !validFieldNode(src, domain) {
		return "", nil, errFieldPair
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, errFieldPair
	}
	req := publicLine(mode.request, src, priv.PublicKey(), "", domain)
	return req, func(resp string) (fieldPair, error) {
		reply, err := parseFieldLine(resp, mode.response, req)
		if err != nil || reply.domain != domain {
			return fieldPair{}, errFieldPair
		}
		return mode.derive(src, reply.node, req, resp, priv, reply.key, domain)
	}, nil
}

func acceptFieldPair(req string, dst liveNode) (string, fieldPair, error) {
	return testPairing.accept(req, dst)
}

func (mode pairProtocol) accept(req string, dst liveNode) (string, fieldPair, error) {
	hello, err := parseFieldLine(req, mode.request, "")
	if err != nil || !validFieldNode(dst, hello.domain) {
		return "", fieldPair{}, errFieldPair
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", fieldPair{}, errFieldPair
	}
	resp := publicLine(mode.response, dst, priv.PublicKey(), req, hello.domain)
	pair, err := mode.derive(hello.node, dst, req, resp, priv, hello.key, hello.domain)
	if err != nil {
		return "", fieldPair{}, err
	}
	return resp, pair, nil
}

func (mode pairProtocol) derive(src, dst liveNode, req, resp string, priv *ecdh.PrivateKey, remote *ecdh.PublicKey, domain string) (fieldPair, error) {
	if src.tailnet != dst.tailnet || src.id == dst.id || src.ip == dst.ip || src.ip.BitLen() != dst.ip.BitLen() || priv.PublicKey().Equal(remote) {
		return fieldPair{}, errFieldPair
	}
	secret, err := priv.ECDH(remote)
	if err != nil {
		return fieldPair{}, errFieldPair
	}
	defer clear(secret)
	salt := sha256.Sum256([]byte(req + "\n" + resp))
	// Fixed, disjoint output segments: 2 x 32-byte tokens, 2 x
	// 16-byte identifiers, 2 x 4-byte interactive cross-checks.
	key, err := hkdf.Key(sha256.New, secret, salt[:], mode.context, 104)
	if err != nil {
		return fieldPair{}, errFieldPair
	}
	defer clear(key)
	h := hex.EncodeToString
	ns := protocol.NamespaceBinding{
		ServerNodeID: dst.id, TailnetID: src.tailnet, LocalNodeID: src.id, InstanceID: h(key[80:96]),
	}
	if domain != "" {
		ns.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
		ns.ServerURL = "https://" + domain + ":8080"
	} else {
		ns.Channel = protocol.TransportModeSchemeATailnetHTTP
		ns.ServerURL = "http://" + netip.AddrPortFrom(dst.ip, fieldPort).String()
	}
	if _, err := fieldTarget(ns, dst.ip); err != nil {
		return fieldPair{}, err
	}
	return fieldPair{
		src: src, dst: dst, ns: ns, writer: h(key[:32]), reader: h(key[32:64]),
		agentID: h(key[64:80]), fingerprint: h(key[96:100]), restartCode: h(key[100:104]),
	}, nil
}

// Each process owns a single console for the duration of one check. A
// bounded reader lets the controller shut down on a timer or Ctrl+C even
// while the operator is away from the terminal.
func fieldInput(ctx context.Context) (<-chan string, error) {
	return fieldLines(ctx, false)
}

// Stop the normal scanner at the pairing request when a hidden terminal
// prompt must follow. Never let the two readers compete for the same tty.
func fieldLines(ctx context.Context, one bool) (<-chan string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return nil, errors.New("interactive terminal required; use PowerShell or SSH with a PTY and no redirection")
	}
	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, maxFieldLine), maxFieldLine)
		for sc.Scan() {
			select {
			case lines <- strings.TrimSpace(sc.Text()):
				if one {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines, nil
}
