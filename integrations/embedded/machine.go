package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"runtime"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const maxMachineFile = 8192

func machineScope(id, backup string) string {
	sum := sha256.Sum256([]byte(backup))
	return "observer-embedded-1\n" + id + "\n" + hex.EncodeToString(sum[:]) + "\n"
}

// Machine files belong to one app, one invitation and one delivery policy.
// Never replace, follow a link to, or repair a damaged credential.
func machineGrant(ctx context.Context, c Config, id string, ticket ingest.EmbeddedGrant) (g ingest.EmbeddedGrant, err error) {
	if !ingest.ValidInvitation(id) || ctx.Err() != nil {
		return g, ingest.ErrEmbeddedBinding
	}
	dir, err := privateDirectory(c.StateDir)
	if err != nil {
		return g, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return g, ingest.ErrEmbeddedBinding
	}
	defer func() {
		if root.Close() != nil {
			g.Bearer.Clear()
			err = ingest.ErrEmbeddedBinding
		}
	}()
	name := id + ".credential"
	scope := machineScope(id, c.PublicFallbackURL)
	info, err := root.Lstat(name)
	var created string
	if errors.Is(err, os.ErrNotExist) && ticket.Bearer.IsSet() {
		token, grant, issueErr := ingest.IssueEmbedded(ticket.Namespace, ticket.Address, c.Self)
		if issueErr != nil {
			return g, ingest.ErrEmbeddedBinding
		}
		defer token.Clear()
		grant.Bearer.Clear()
		created = grant.Agent
		if err := persistMachine(ctx, root, name, scope, token); err != nil {
			return g, err
		}
		info, err = root.Lstat(name)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxMachineFile ||
		(runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) || ctx.Err() != nil {
		return g, ingest.ErrEmbeddedBinding
	}
	f, err := root.Open(name)
	if err != nil {
		return g, ingest.ErrEmbeddedBinding
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || !actual.Mode().IsRegular() {
		if f.Close() != nil {
			return g, errors.New("cannot close rejected machine file")
		}
		return g, ingest.ErrEmbeddedBinding
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxMachineFile+1))
	defer clear(raw)
	if errors.Join(err, f.Close(), ctx.Err()) != nil || int64(len(raw)) != info.Size() {
		return g, ingest.ErrEmbeddedBinding
	}
	plain, err := protectMachine(raw, dir, scope, false)
	if err != nil {
		return g, ingest.ErrEmbeddedBinding
	}
	defer clear(plain)
	encoded, ok := bytes.CutPrefix(plain, []byte(scope))
	if !ok {
		return g, ingest.ErrEmbeddedBinding
	}
	token := protocol.NewSecretString(string(encoded))
	defer token.Clear()
	g, err = ingest.BindEmbedded(token, c.Server, c.ServerNodeID, c.ServerTailnetIP, c.Self)
	if err != nil || created != "" && created != g.Agent ||
		ticket.Bearer.IsSet() && (ticket.Address != g.Address || ticket.Namespace.TailnetID != g.Namespace.TailnetID) {
		g.Bearer.Clear()
		return ingest.EmbeddedGrant{}, ingest.ErrEmbeddedBinding
	}
	return g, nil
}

func persistMachine(ctx context.Context, root *os.Root, name, scope string, token protocol.SecretString) error {
	plain := append([]byte(scope), token.Value()...)
	defer clear(plain)
	data, err := protectMachine(plain, root.Name(), scope, true)
	if err != nil {
		return ingest.ErrEmbeddedBinding
	}
	defer clear(data)
	if len(data) == 0 || len(data) > maxMachineFile || ctx.Err() != nil {
		return ingest.ErrEmbeddedBinding
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ingest.ErrEmbeddedBinding
	}
	n, writeErr := f.Write(data)
	if errors.Join(writeErr, f.Sync(), f.Close()) != nil || n != len(data) {
		return ingest.ErrEmbeddedBinding
	}
	if runtime.GOOS != "windows" {
		dir, err := root.Open(".")
		if err != nil || errors.Join(dir.Sync(), dir.Close()) != nil {
			return ingest.ErrEmbeddedBinding
		}
	}
	return ctx.Err()
}
