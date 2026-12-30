package main

import (
	"context"
	"errors"
	"fmt"
)

// A Windows Full build exposes no server initialization, public origin,
// pairing helper, reader or VPN control commands.
func windowsFullCLI(ctx context.Context, args []string) error {
	const usage = "observer-agent-full full-inspect NODE_ID TAILNET_ID | full-join ABSOLUTE_DIR SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN] | full-rebind ABSOLUTE_DIR status|stage|apply|cancel|rollback | full-check ABSOLUTE_DIR | full-run ABSOLUTE_DIR [--probe-peer STABLE_NODE_ID] | full-service enable [ADDRESS [PRIVATE_IP]]|compare|server|pause|resume|remove"
	if !windowsFullBuild {
		return errProfile
	}
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := fmt.Println(usage)
		return err
	}
	if len(args) == 2 && args[0] == "full-run" && args[1] == "--desktop-survey" {
		return desktopSurvey(ctx)
	}
	if len(args) == 2 && args[0] == "full-run" && args[1] == "--desktop-check" {
		return desktopPacket(ctx)
	}
	if len(args) == 2 && args[0] == "full-run" && args[1] == "--desktop" {
		return desktopFull(ctx)
	}
	if len(args) >= 2 {
		switch args[0] {
		case "full-service":
			return backgroundCommand(ctx, args[1:])
		case "full-rebind":
			return receiverCommand(ctx, args[1], args[2:], true)
		case "full-inspect", "full-join", "full-check", "full-run":
			return fullCommand(ctx, args)
		}
	}
	return errors.New(usage)
}
