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

type fieldPair struct {
	src, dst                                          liveNode
	ns                                                protocol.NamespaceBinding
	agentID, writer, reader, fingerprint, restartCode string
}

var errFieldPair = errors.New("invalid pairing data; use the two lines from this test session")

// Operators transfer the two public lines via a trusted SSH console.
// Never encode a bearer token, login URL or private key in these lines.
func publicLine(prefix string, n liveNode, key *ecdh.PublicKey, request string) string {
	body := []byte(n.id + "|" + n.tailnet + "|" + n.ip.String() + "|")
	body = append(body, key.Bytes()...)
	if request != "" {
		sum := sha256.Sum256([]byte(request))
		body = append(body, sum[:]...)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(body)
}

func validFieldNode(n liveNode) bool {
	return ingest.ValidID(n.id) && ingest.ValidID(n.tailnet) && n.ip.Is4() && protocol.IsTailnetIP(n.ip)
}

func parseFieldLine(line, prefix, request string) (liveNode, *ecdh.PublicKey, error) {
	encoded, ok := strings.CutPrefix(line, prefix)
	if !ok || len(line) > maxFieldLine {
		return liveNode{}, nil, errFieldPair
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(body) != encoded {
		return liveNode{}, nil, errFieldPair
	}
	parts := bytes.SplitN(body, []byte{'|'}, 4)
	if len(parts) != 4 {
		return liveNode{}, nil, errFieldPair
	}
	ip, err := netip.ParseAddr(string(parts[2]))
	n := liveNode{id: string(parts[0]), tailnet: string(parts[1]), ip: ip}
	if err != nil || !validFieldNode(n) {
		return liveNode{}, nil, errFieldPair
	}
	keyData := parts[3]
	if request != "" {
		sum := sha256.Sum256([]byte(request))
		if len(keyData) != 32+len(sum) || !bytes.Equal(keyData[32:], sum[:]) {
			return liveNode{}, nil, errFieldPair
		}
		keyData = keyData[:32]
	}
	key, err := ecdh.X25519().NewPublicKey(keyData)
	if err != nil || publicLine(prefix, n, key, request) != line {
		return liveNode{}, nil, errFieldPair
	}
	return n, key, nil
}

func validateFieldRequest(s string) error {
	_, peer, err := parseFieldLine(s, windowsPrefix, "")
	if err != nil {
		return err
	}
	// X25519 rejects low-order points at ECDH time. Check before
	// requesting approval for a new server, using a throwaway key.
	test, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return errFieldPair
	}
	check, err := test.ECDH(peer)
	clear(check)
	if err != nil {
		return errFieldPair
	}
	return nil
}

func startFieldPair(src liveNode) (string, func(string) (fieldPair, error), error) {
	if !validFieldNode(src) {
		return "", nil, errFieldPair
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, errFieldPair
	}
	req := publicLine(windowsPrefix, src, priv.PublicKey(), "")
	return req, func(resp string) (fieldPair, error) {
		dst, key, err := parseFieldLine(resp, linuxPrefix, req)
		if err != nil {
			return fieldPair{}, err
		}
		return deriveFieldPair(src, dst, req, resp, priv, key)
	}, nil
}

func acceptFieldPair(req string, dst liveNode) (string, fieldPair, error) {
	src, key, err := parseFieldLine(req, windowsPrefix, "")
	if err != nil || !validFieldNode(dst) {
		return "", fieldPair{}, errFieldPair
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", fieldPair{}, errFieldPair
	}
	resp := publicLine(linuxPrefix, dst, priv.PublicKey(), req)
	pair, err := deriveFieldPair(src, dst, req, resp, priv, key)
	if err != nil {
		return "", fieldPair{}, err
	}
	return resp, pair, nil
}

func deriveFieldPair(src, dst liveNode, req, resp string, priv *ecdh.PrivateKey, remote *ecdh.PublicKey) (fieldPair, error) {
	if src.tailnet != dst.tailnet || src.id == dst.id || src.ip == dst.ip || priv.PublicKey().Equal(remote) {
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
	key, err := hkdf.Key(sha256.New, secret, salt[:], "Tailnet Observer field check v1", 104)
	if err != nil {
		return fieldPair{}, errFieldPair
	}
	defer clear(key)
	h := hex.EncodeToString
	return fieldPair{
		src: src, dst: dst, writer: h(key[:32]), reader: h(key[32:64]),
		agentID: h(key[64:80]), fingerprint: h(key[96:100]), restartCode: h(key[100:104]),
		ns: protocol.NamespaceBinding{
			ServerNodeID: dst.id, TailnetID: src.tailnet, LocalNodeID: src.id, InstanceID: h(key[80:96]),
			ServerURL: "http://" + netip.AddrPortFrom(dst.ip, 8080).String(), Channel: protocol.TransportModeSchemeATailnetHTTP,
		},
	}, nil
}

// Each process owns a single console for the duration of one check. A
// bounded reader lets the controller shut down on a timer or Ctrl+C even
// while the operator is away from the terminal.
func fieldInput(ctx context.Context) (<-chan string, error) {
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
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines, nil
}
