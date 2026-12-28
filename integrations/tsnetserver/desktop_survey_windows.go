//go:build windows && observer_windows_full

package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func desktopSurvey(parent context.Context) error {
	if checkEnvironment() != nil {
		return errProfile
	}
	ctx, cancel := context.WithTimeout(parent, 14*time.Second)
	defer cancel()
	instance, root, ok := windowsfull.DesktopMonitor(ctx)
	if !ok {
		return errProfile
	}
	g, ok := readDesktopGrant(ctx, os.Stdin, windowsfull.SurveyGrantSize, windowsfull.ReadSurveyGrant)
	if !ok {
		return errProfile
	}
	r := desktopSurveyRun(ctx, instance, desktopProfiles(root), g, desktopPermit)
	if !r.Valid(len(g.Sites)) || json.NewEncoder(os.Stdout).Encode(r) != nil {
		return errProfile
	}
	return nil
}

func desktopSurveyRun(parent context.Context, instance windowsfull.Installation, store desktopStore, g windowsfull.SurveyGrant, permit relayprobe.Permit) relaysurvey.Report {
	if permit == nil || !permit(parent) {
		return relaysurvey.Refused(relaysurvey.Disabled)
	}
	ctx, cancel := watchLocalGrant(parent, permit)
	defer cancel()
	denied := relaysurvey.Refused(relaysurvey.Unavailable)
	if _, e := g.Frame(); e != nil {
		return denied
	}
	initial, c, ok := packetProfile(ctx, store)
	if !ok || g.Network != c.Namespace.TailnetID {
		return denied
	}
	hello, ok := instance.MonitorBinding(c.Namespace.LocalNodeID)
	if !ok || hello != g.Binding {
		return denied
	}
	p := relayprobe.Plan{Network: g.Network, Self: c.Namespace.LocalNodeID}
	witnesses := make([][32]byte, len(g.Sites))
	for i, s := range g.Sites {
		p.Sites = append(p.Sites, relayprobe.Candidate{Node: s.Peer, IPv4: s.Address})
		witnesses[i] = s.Witness
	}
	access := installedSurvey(desktopLocalReader(instance), c, permit, sameLocalSelection(store, initial, c, permit))
	return runRelaySurvey(ctx, initial.root, c, p, witnesses, access)
}
