//go:build windows || linux

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

func collectBound(ctx context.Context, client *local.Client, c liteCredential, proofTailnet string) (protocol.NodeSnapshot, error) {
	n, err := boundInstalledNode(ctx, client, c.LocalIP.Is6(), proofTailnet)
	if err != nil || !c.matches(n) {
		return protocol.NodeSnapshot{}, errIdentity
	}
	node, err := lite.Collect(ctx, c.Namespace.TailnetID)
	if err != nil {
		return protocol.NodeSnapshot{}, errors.New("cannot collect local Lite snapshot")
	}
	now, err := boundInstalledNode(ctx, client, c.LocalIP.Is6(), proofTailnet)
	if err != nil || n != now || node.Binding.NodeID != n.id ||
		(node.Binding.TailnetIPv4 != n.ip.String() && node.Binding.TailnetIPv6 != n.ip.String()) {
		return protocol.NodeSnapshot{}, errIdentity
	}
	return node, nil
}

func streamLite(ctx context.Context, root string, client *local.Client, c liteCredential, policy sdk.DialPolicyConfig, proofTailnet, fallback string) error {
	if fallback == "" {
		fmt.Println("Lite started. Sampling every 30 seconds. Only the paired Tailnet route is enabled.")
	} else {
		fmt.Println("Lite started. Sampling every 30 seconds. Public HTTPS fallback requires separate private authorization.")
	}
	cfg := lite.ContinuousConfig{
		FallbackHost: fallback,
		QueuePath:    filepath.Join(root, "pending.sqlite"), Namespace: c.Namespace, AgentID: c.AgentID,
		Token: protocol.NewSecretString(c.Token), Policy: policy,
		Collect: func(ctx context.Context) (protocol.NodeSnapshot, error) {
			return collectBound(ctx, client, c, proofTailnet)
		},
		Notify: func(message string) { fmt.Println(message) },
	}
	c.Token = ""
	defer cfg.Token.Clear()
	err := lite.RunContinuous(ctx, cfg)
	if ctx.Err() == context.Canceled && err == context.Canceled {
		return nil
	}
	return err
}
