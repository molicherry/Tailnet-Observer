package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Only the Linux service-account CLI calls this. Commit the private file
// before the grant can be visible in the approval UI. No HTTP response or
// console output contains the secret.
func issueEmbedded(ctx context.Context, access *storage.CollectorAccess, target server.PrivateConfig, root, node string) error {
	token, g, err := ingest.IssueEmbedded(target.Namespace, target.ServerIP, node)
	if err != nil {
		return err
	}
	defer token.Clear()
	defer g.Bearer.Clear()
	name := "private-" + g.Agent + ".json"
	path := filepath.Join(root, name)
	if err := writeEmbedded(ctx, path, token, g); err != nil {
		return errors.New("cannot create private file, no grant issued")
	}
	digest := sha256.Sum256([]byte(g.Bearer.Value()))
	state, err := access.RequestMode(ctx, target.Namespace, node, digest, time.Now(), protocol.AgentModeEmbedded)
	if err != nil || state != "pending" {
		if os.Remove(path) != nil {
			return errors.New("cannot stage embedded grant, review private file " + name)
		}
		return errors.New("cannot stage embedded grant, check pending requests")
	}
	_, err = fmt.Printf("Pending Embedded writer %s for %s. Private subscription fragment in %s. Approve only after checking the node.\n", g.Agent, node, name)
	return err
}

func writeEmbedded(ctx context.Context, path string, token protocol.SecretString, g ingest.EmbeddedGrant) error {
	return writeEmbeddedFragment(ctx, path, "token", token, g)
}

func issueInvitation(ctx context.Context, access *storage.CollectorAccess, target server.PrivateConfig, root, node string) error {
	token, g, err := ingest.IssueInvitation(target.Namespace, target.ServerIP, node)
	if err != nil {
		return err
	}
	defer token.Clear()
	defer g.Bearer.Clear()
	proof := sha256.Sum256([]byte(g.Bearer.Value()))
	id := ingest.InvitationID(target.Namespace, node, proof)
	name := "private-" + id + ".json"
	path := filepath.Join(root, name)
	if err := writeEmbeddedFragment(ctx, path, "bootstrap_token", token, g); err != nil {
		return errors.New("cannot create private invitation file")
	}
	if _, err := access.InviteEmbedded(ctx, target.Namespace, node, proof, time.Now()); err != nil {
		if os.Remove(path) != nil {
			return errors.New("cannot issue invitation, review private file " + name)
		}
		return errors.New("cannot issue invitation, check existing requests")
	}
	_, err = fmt.Printf("Invitation %s for %s expires in %s. Private fragment in %s. After redemption check the pending writer and approve its node.\n", id, node, storage.CollectorRequestTTL, name)
	return err
}

func writeEmbeddedFragment(ctx context.Context, path, key string, token protocol.SecretString, g ingest.EmbeddedGrant) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"observer": map[string]any{
		"enabled": true, "mode": "passive", "transport": "tailnet",
		"server": g.Namespace.ServerURL, "server_node_id": g.Namespace.ServerNodeID,
		"server_tailnet_ip": g.Address, key: token.Value(),
	}})
	if err != nil {
		return errProfile
	}
	defer clear(raw)
	// Fail closed on an existing file, including a symlink.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errProfile
	}
	_, err = f.Write(raw)
	if errors.Join(err, f.Sync(), f.Close(), ctx.Err()) != nil {
		if os.Remove(path) != nil {
			return errors.New("review incomplete private file")
		}
		return errProfile
	}
	return nil
}
