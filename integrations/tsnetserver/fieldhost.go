package main

import (
	"context"
	"errors"
	"reflect"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

var errFieldNoSnapshot = errors.New("no committed snapshot for this pairing")

func fieldReceipt(ctx context.Context, s *liveSession) (storage.Node, error) {
	ns := s.grant.Namespace
	nodes, err := s.db.Nodes(ctx, ns.TailnetID)
	if err != nil {
		return storage.Node{}, errors.New("cannot check the stored snapshot")
	}
	if len(nodes) != 1 || nodes[0].AgentID != s.grant.AgentID ||
		nodes[0].InstanceID != ns.InstanceID || nodes[0].NodeID != ns.LocalNodeID ||
		nodes[0].Snapshot == nil || nodes[0].ReceivedAt == nil {
		return storage.Node{}, errFieldNoSnapshot
	}
	return nodes[0], nil
}

// The restart code is released only after a committed sample survives a full
// listener and database reopen. The caller always closes the current session.
func restartFieldHost(ctx context.Context, s *liveSession) error {
	before, err := fieldReceipt(ctx, s)
	if err != nil {
		return err
	}
	if err := s.close(); err != nil {
		return err
	}
	if err := s.start(ctx); err != nil {
		return err
	}
	after, err := fieldReceipt(ctx, s)
	if err != nil || !reflect.DeepEqual(before, after) {
		return errors.New("stored snapshot changed during restart")
	}
	return nil
}

func fieldCommands(ctx context.Context, terminal fieldConsole, code string, restart func() error) error {
	const prompt = "Enter restart when Windows asks, or quit to clean up"
	msg := prompt
	for {
		cmd, err := terminal.prompt(ctx, msg)
		if err != nil || cmd == "quit" {
			return err
		}
		msg = prompt
		if cmd == "restart" {
			if err := restart(); errors.Is(err, errFieldNoSnapshot) {
				msg = "No committed snapshot yet. Wait for the Windows restart prompt"
			} else if err != nil {
				return err
			} else {
				msg = "Restart complete\nRestart code " + code + "\nEnter quit after Windows finishes"
			}
		}
	}
}
