package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var (
	errProfile      = errors.New("invalid private profile, permissions or target binding")
	errWriteProfile = errors.New("cannot create private profile without overwriting existing state")
)

// A proof authenticates this pairing transcript in one direction only.
// Neither approval codes nor bearer tokens are exchanged through the terminal.
func serviceProof(pair fieldPair, role string) string {
	h := hmac.New(sha256.New, []byte(pair.writer))
	h.Write([]byte(servicePairing.context + "/" + role + "/" + pair.ns.Key()))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func finishServicePair(line string, finish func(string) (fieldPair, error)) (fieldPair, error) {
	response, proof, ok := strings.Cut(line, " ")
	if !ok || len(proof) != 32 {
		return fieldPair{}, errFieldPair
	}
	p, err := finish(response)
	if err != nil || !hmac.Equal([]byte(proof), []byte(serviceProof(p, "server"))) {
		return fieldPair{}, errFieldPair
	}
	return p, nil
}

func serverGrant(p fieldPair, receipt string) (settings, error) {
	if !hmac.Equal([]byte(receipt), []byte("TOP1OK."+serviceProof(p, "client"))) {
		return settings{}, errFieldPair
	}
	digest := func(token string) string {
		h := sha256.Sum256([]byte(token))
		return hex.EncodeToString(h[:])
	}
	return settings{Namespace: p.ns, AgentID: p.agentID, ReaderNodeID: p.src.id,
		AgentHash: digest(p.writer), ReaderHash: digest(p.reader), ServerIP: p.dst.ip.String()}, nil
}

// A credential is sealed in its entirety. A changed endpoint, address, agent
// or role therefore requires a new pairing instead of reusing a saved token.
type liteCredential struct {
	Namespace         protocol.NamespaceBinding
	AgentID           string
	LocalIP, ServerIP netip.Addr
	Role, Token       string
}

func (p fieldPair) credential(role string) liteCredential {
	c := liteCredential{Namespace: p.ns, AgentID: p.agentID, LocalIP: p.src.ip, ServerIP: p.dst.ip, Role: role}
	switch role {
	case "reader":
		c.Token = p.reader
	case "writer":
		c.Token = p.writer
	}
	return c
}

func (c liteCredential) valid(role string) bool {
	_, err := fieldTarget(c.Namespace, c.ServerIP)
	return err == nil && ingest.ValidID(c.AgentID) && validFieldIP(c.LocalIP) &&
		c.LocalIP.BitLen() == c.ServerIP.BitLen() && c.LocalIP != c.ServerIP &&
		c.Namespace.LocalNodeID != c.Namespace.ServerNodeID &&
		(role == "reader" || role == "writer") && c.Role == role && fieldHostSHA.MatchString(c.Token)
}

func (c liteCredential) matches(n liveNode) bool {
	return n.ip == c.LocalIP && n.id == c.Namespace.LocalNodeID && n.tailnet == c.Namespace.TailnetID
}

// Publish only a complete, synced file, in the same private directory.
// Each platform uses a single operation that refuses to replace a file.
func publishPrivate(ctx context.Context, path string, data []byte) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".observer-*")
	if err != nil {
		return errWriteProfile
	}
	moved := false
	defer func() {
		if !moved && os.Remove(f.Name()) != nil {
			err = errors.Join(err, errWriteProfile)
		}
	}()
	n, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if n != len(data) || writeErr != nil || syncErr != nil || closeErr != nil {
		return errWriteProfile
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	moved, err = publishExclusive(f.Name(), path)
	if err != nil {
		return errWriteProfile
	}
	return nil
}

func readPrivate(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !privatePath(path, false) {
		return nil, errProfile
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errProfile
	}
	const limit = 32 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if f.Close() != nil || err != nil || len(data) == 0 || len(data) > limit {
		return nil, errProfile
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data, nil
}
