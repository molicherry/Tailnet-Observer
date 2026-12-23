//go:build windows || linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const writerFile = "collector.profile"

type joinTarget struct {
	ns   protocol.NamespaceBinding
	ip   netip.Addr
	full bool
}

// All arguments are public routing parameters. No identity, bearer, reader
// credential or network endpoint can be supplied by the service's reply.
func parseJoin(args []string) (joinTarget, error) {
	if len(args) != 3 && len(args) != 5 {
		return joinTarget{}, errProfile
	}
	ip, err := netip.ParseAddr(args[0])
	if err != nil || !validFieldIP(ip) || ip.String() != args[0] || !ingest.ValidID(args[1]) || !ingest.ValidID(args[2]) {
		return joinTarget{}, errProfile
	}
	ns := protocol.NamespaceBinding{ServerNodeID: args[1], TailnetID: args[2]}
	if len(args) == 3 {
		if !ip.Is4() {
			return joinTarget{}, errProfile
		}
		ns.ServerURL = "http://" + netip.AddrPortFrom(ip, fieldPort).String()
		ns.Channel = protocol.TransportModeSchemeATailnetHTTP
	} else {
		if args[3] != "--https" || !validFieldDomain(args[4]) {
			return joinTarget{}, errProfile
		}
		ns.ServerURL = "https://" + args[4] + ":8080"
		ns.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
	}
	return joinTarget{ns: ns, ip: ip}, nil
}

func (target joinTarget) writer(node liveNode, token string) (liteCredential, error) {
	if node.tailnet != target.ns.TailnetID {
		return liteCredential{}, errIdentity
	}
	agent, ns := ingest.WriterIdentity(target.ns, node.id, sha256.Sum256([]byte(token)), target.full)
	c := liteCredential{AgentID: agent, Namespace: ns, Role: "writer", LocalIP: node.ip, ServerIP: target.ip, Token: token}
	if !c.valid("writer") {
		return liteCredential{}, errProfile
	}
	return c, nil
}

func newWriter(target joinTarget, node liveNode) (liteCredential, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return liteCredential{}, errProfile
	}
	defer clear(entropy[:])
	return target.writer(node, hex.EncodeToString(entropy[:]))
}

func saveWriter(ctx context.Context, root string, c liteCredential) error {
	if !validWriter(c) {
		return errProfile
	}
	data, err := json.Marshal(c)
	if err != nil {
		return errProfile
	}
	defer clear(data)
	data, err = protectWriter(data, root, true)
	if err != nil {
		return errProfile
	}
	defer clear(data)
	if err := publishPrivate(ctx, filepath.Join(root, writerFile), data); err != nil {
		return err
	}
	saved, err := loadWriter(ctx, root)
	if err != nil || saved != c {
		return errWriteProfile
	}
	return nil
}

func validWriter(c liteCredential) bool {
	agent, ns := ingest.WriterIdentity(c.Namespace, c.Namespace.LocalNodeID, sha256.Sum256([]byte(c.Token)), ingest.FullCollector(c.AgentID))
	return c.valid("writer") && agent == c.AgentID && ns == c.Namespace
}

func loadWriter(ctx context.Context, root string) (liteCredential, error) {
	path := filepath.Join(root, writerFile)
	if err := checkWriterFile(path); err != nil {
		return liteCredential{}, err
	}
	data, err := readPrivate(ctx, path)
	if err != nil {
		return liteCredential{}, err
	}
	defer clear(data)
	data, err = protectWriter(data, root, false)
	if err != nil {
		return liteCredential{}, errProfile
	}
	defer clear(data)
	var c liteCredential
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || !validWriter(c) {
		return liteCredential{}, errProfile
	}
	return c, nil
}

// Never install a new identity into an old queue, server or reader directory.
func writerDirectory(root string) (exists bool, err error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, errProfile
	}
	other := false
	for _, entry := range entries {
		if entry.Name() == receiverDir && entry.IsDir() && checkLiteDir(filepath.Join(root, receiverDir), false) == nil {
			other = true
			continue
		}
		if !entry.Type().IsRegular() {
			return false, errProfile
		}
		switch entry.Name() {
		case writerFile:
			exists = true
		case "lite.lock":
			if runtime.GOOS != "windows" {
				return false, errProfile
			}
		case "pending.sqlite", "pending.sqlite-wal", "pending.sqlite-shm", "pending.sqlite-journal",
			"echo.sqlite", "echo.sqlite-wal", "echo.sqlite-shm", "echo.sqlite-journal":
			other = true
		default:
			return false, errProfile
		}
	}
	if !exists && other {
		return false, errProfile
	}
	return exists, nil
}
