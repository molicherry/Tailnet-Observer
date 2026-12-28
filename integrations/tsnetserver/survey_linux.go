//go:build !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
)

const surveyHome = "/var/lib/observer-agent-full"

// Only the installed Linux Full CLI can supply the short-lived local grant.
// Do not use the collector queue, a remote scheduler, or any server response
// as authorization. The user's configured reporting mode remains untouched.
func localRelaySurvey(parent context.Context, args []string) error {
	if len(args) != 2 || args[1] != surveyHome || checkEnvironment() != nil {
		return errProfile
	}
	ctx, cancel := context.WithTimeout(parent, 14*time.Second)
	defer cancel()
	p, permit, ok := relayprobe.Receive(ctx)
	if !ok {
		return errProfile
	}
	var report any
	if p.ValidCheck() {
		report = authorizedPacket(ctx, p, permit)
	} else {
		report = authorizedSurvey(ctx, p, permit)
	}
	if json.NewEncoder(os.Stdout).Encode(report) != nil {
		return errProfile
	}
	return nil
}

func localSurveyProfile(ctx context.Context, p relayprobe.Plan) (string, liteCredential, receiverSelection, bool) {
	base, release, e := clientRoot(ctx, surveyHome, false)
	if e != nil || release() != nil {
		return "", liteCredential{}, receiverSelection{}, false
	}
	if ok, e := writerDirectory(base); e != nil || !ok {
		return "", liteCredential{}, receiverSelection{}, false
	}
	c, e := loadWriter(ctx, base)
	c.Token = ""
	if e != nil || !ingest.FullCollector(c.AgentID) || c.Namespace.LocalNodeID != p.Self || c.Namespace.TailnetID != p.Network {
		return "", liteCredential{}, receiverSelection{}, false
	}
	initial, e := receiverState(ctx, surveyHome)
	if e != nil || initial != (receiverSelection{}) && initial.Active.path(surveyHome) != base || initial == (receiverSelection{}) && base != surveyHome {
		return "", liteCredential{}, receiverSelection{}, false
	}
	return base, c, initial, true
}

func authorizedPacket(parent context.Context, p relayprobe.Plan, permit relayprobe.Permit) linkcheck.Report {
	if !p.ValidCheck() || permit == nil || !permit(parent) {
		return linkcheck.Refused(linkcheck.Disabled)
	}
	ctx, cancel := watchLocalGrant(parent, permit)
	defer cancel()
	base, c, initial, ok := localSurveyProfile(ctx, p)
	if !ok {
		return linkcheck.Refused(linkcheck.Unavailable)
	}
	peer := p.Sites[0]
	return runPacketCheck(ctx, base, installedCollector(true), c, packetRequest{node: peer.Node, ip: peer.IPv4, dns: p.SystemDNS}, func(call context.Context) bool {
		if !permit(call) {
			return false
		}
		next, err := receiverState(call, surveyHome)
		return err == nil && next == initial && permit(call)
	})
}

// The worker has no global permissions to change system networking. The
// parent can revoke the socket at any time, including during a blocked read.
func authorizedSurvey(parent context.Context, p relayprobe.Plan, permit relayprobe.Permit) relaysurvey.Report {
	if !p.Valid() || permit == nil || !permit(parent) {
		return relaysurvey.Refused(relaysurvey.Disabled)
	}
	ctx, stopGrant := watchLocalGrant(parent, permit)
	defer stopGrant()
	denied := relaysurvey.Refused(relaysurvey.Unavailable)
	base, c, initial, ok := localSurveyProfile(ctx, p)
	if !ok {
		return denied
	}
	access := installedSurvey(installedCollector(true), c, permit, func(call context.Context) bool {
		current, err := receiverState(call, surveyHome)
		return err == nil && current == initial && permit(call)
	})
	return runRelaySurvey(ctx, base, c, p, nil, access)
}
