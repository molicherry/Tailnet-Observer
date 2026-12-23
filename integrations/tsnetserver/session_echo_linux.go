package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/sessionecho"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"tailscale.com/ipn/ipnstate"
)

func resolveSession(st *ipnstate.Status, c liteCredential, boot, record string) string {
	if st == nil || !sessionecho.Valid(record) {
		return ""
	}
	peer := ""
	for _, p := range st.Peer {
		if p == nil || !sessionecho.MatchesDevice(record, boot, c.Namespace.TailnetID, c.Namespace.LocalNodeID, string(p.ID)) {
			continue
		}
		if peer != "" || sessionecho.Bind(boot, c.Namespace, c.AgentID, string(p.ID)) != record {
			return ""
		}
		peer = string(p.ID)
	}
	return peer
}

func sessionPermit(record string, read func(context.Context) (string, error)) func(context.Context) bool {
	return func(ctx context.Context) bool {
		if !sessionecho.Valid(record) || ctx.Err() != nil {
			return false
		}
		current, e := read(ctx)
		return e == nil && record == current
	}
}

// Private pair of installed commands. The desktop obtains only a digest
// from full-check running as observer-full. It never opens the profile.
// An absent or unresolvable choice must not block normal passive reporting.
func systemEcho(ctx context.Context, args []string) (result error) {
	if len(args) < 3 || args[1] != "/var/lib/observer-agent-full" || args[2] != "--session-echo" ||
		!(len(args) == 3 && args[0] == "full-run" || len(args) == 4 && args[0] == "full-check" && ingest.ValidID(args[3])) {
		return errProfile
	}
	root, release, err := clientRoot(ctx, args[1], args[0] == "full-run")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, release()) }()
	if ok, err := writerDirectory(root); err != nil || !ok {
		return errProfile
	}
	c, e := loadWriter(ctx, root)
	if e != nil || !ingest.FullCollector(c.AgentID) {
		return errProfile
	}
	lc := installedCollector(true)
	boot := sessionecho.Boot(ctx)
	if args[0] == "full-check" {
		record := sessionecho.Bind(boot, c.Namespace, c.AgentID, args[3])
		if record == "" {
			return errProfile
		}
		call, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		if _, e = verifyEchoPair(call, lc, c, proofTailnet(c.Namespace.TailnetID), args[3]); e != nil {
			return errIdentity
		}
		_, e = fmt.Println(record)
		return e
	}
	var target echoTarget
	record, err := sessionecho.Read(ctx)
	if record != "" && err == nil {
		call, cancel := context.WithTimeout(ctx, 4*time.Second)
		st, readErr := lc.Status(call)
		cancel()
		if readErr == nil {
			target.peer = resolveSession(st, c, boot, record)
			target.permit = sessionPermit(record, sessionecho.Read)
		}
	}
	if err != nil || record != "" && target.peer == "" {
		fmt.Println("Local echo choice unavailable. Using passive monitoring.")
	}
	return runWriter(ctx, root, lc, c, "", false, nil, target)
}
