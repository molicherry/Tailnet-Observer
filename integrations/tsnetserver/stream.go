//go:build windows || linux

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

func collectBound(ctx context.Context, client *local.Client, c liteCredential, proofTailnet string, match bool) (protocol.NodeSnapshot, error) {
	n, err := boundInstalledNode(ctx, client, c.LocalIP.Is6(), proofTailnet)
	if err != nil || !c.matches(n) {
		return protocol.NodeSnapshot{}, errIdentity
	}
	var node protocol.NodeSnapshot
	if ingest.FullCollector(c.AgentID) || match {
		var data []byte
		data, err = readLocalCore(ctx, client, "status")
		if err == nil {
			node, err = lite.ParseStatus(data, c.Namespace.TailnetID)
			clear(data)
			if windowsFullBuild && ingest.FullCollector(c.AgentID) {
				if !strings.EqualFold(node.OS, "windows") {
					return protocol.NodeSnapshot{}, errIdentity
				}
				node.OS = "windows"
			}
		}
	} else {
		node, err = lite.Collect(ctx, c.Namespace.TailnetID)
	}
	if err != nil {
		return protocol.NodeSnapshot{}, errors.New("cannot collect local snapshot")
	}
	now, err := boundInstalledNode(ctx, client, c.LocalIP.Is6(), proofTailnet)
	if err != nil || n != now || node.Binding.NodeID != n.id ||
		(node.Binding.TailnetIPv4 != n.ip.String() && node.Binding.TailnetIPv6 != n.ip.String()) {
		return protocol.NodeSnapshot{}, errIdentity
	}
	return node, nil
}

func streamLite(ctx context.Context, root string, client *local.Client, c liteCredential, policy sdk.DialPolicyConfig, proofTailnet, fallback string) error {
	return streamWriter(ctx, root, client, c, policy, proofTailnet, fallback, false, nil, echoTarget{})
}

func streamWriter(ctx context.Context, root string, client *local.Client, c liteCredential, policy sdk.DialPolicyConfig, proofTailnet, fallback string, match bool, notify func(string), target echoTarget) error {
	cfg, err := writerConfig(root, client, c, policy, proofTailnet, fallback, match, notify, target, false)
	if err != nil {
		return err
	}
	defer cfg.Token.Clear()
	err = lite.RunContinuous(ctx, cfg)
	if ctx.Err() == context.Canceled && err == context.Canceled {
		return nil
	}
	return err
}

func writerConfig(root string, client *local.Client, c liteCredential, policy sdk.DialPolicyConfig, proofTailnet, fallback string, match bool, notify func(string), target echoTarget, background bool) (lite.ContinuousConfig, error) {
	if background && (!windowsFullBuild || notify == nil || !ingest.FullCollector(c.AgentID) || fallback != "" || match || target.peer != "" || target.second != "") {
		return lite.ContinuousConfig{}, errProfile
	}
	if !target.valid(c, match, fallback, windowsFullBuild && notify != nil) {
		return lite.ContinuousConfig{}, errProfile
	}
	if ingest.FullCollector(c.AgentID) || match {
		if fallback != "" {
			return lite.ContinuousConfig{}, errProfile
		}
		if match {
			fmt.Println("Lite started. Matching the local core at the private reporting interval (default 30s).")
		} else if notify == nil {
			fmt.Println("Full started. Sampling at the private reporting interval (default 30s).")
		}
	} else if fallback == "" {
		fmt.Println("Lite started. Sampling at the private reporting interval (default 30s).")
	} else {
		fmt.Println("Lite started. Sampling at the private reporting interval (default 30s). Public HTTPS fallback requires separate private authorization.")
	}
	desktop := notify != nil && windowsFullBuild
	if notify == nil {
		fmt.Println("Observer client", buildversion.Current)
		notify = func(message string) { fmt.Println(message) }
	}
	cfg := lite.ContinuousConfig{
		StopOnRejection: background,
		MatchCore:       match,
		FallbackHost:    fallback,
		QueuePath:       filepath.Join(root, "pending.sqlite"), Namespace: c.Namespace, AgentID: c.AgentID,
		Token: protocol.NewSecretString(c.Token), Policy: policy,
		Collect: func(ctx context.Context) (protocol.NodeSnapshot, error) {
			return collectBound(ctx, client, c, proofTailnet, match)
		},
		Notify: notify,
	}
	if desktop {
		cfg.Acknowledged = func(v string) { notify("receipt/" + v) }
	} else {
		cfg.Acknowledged = consoleReceipt(root, ingest.FullCollector(c.AgentID), notify)
	}
	c.Token = ""
	if target.peer != "" {
		cfg.Diagnostics = echoDiagnostics(root, client, c, proofTailnet, target)
	}
	if ingest.FullCollector(c.AgentID) || match {
		cfg.ReadCore = func(ctx context.Context) (full.Frame, error) {
			return readFullCore(ctx, client, c.Namespace.LocalNodeID)
		}
	}
	return cfg, nil
}
