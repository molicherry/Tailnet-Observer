package main

import (
	"regexp"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// LocalVersions describes what this process and local status report. A
// reported version is never evidence of installation ownership or trust.
type LocalVersions struct {
	Desktop string `json:"desktop"`
	Base    string `json:"base"`
	Core    string `json:"core"`
	Kind    string `json:"kind"`
}

// Only the reviewed numeric part can cross the WebView boundary. Do not
// forward arbitrary build suffixes, even from a local service.
var numericCore = regexp.MustCompile(`^(1\.(?:0|[1-9][0-9]{0,2})\.(?:0|[1-9][0-9]{0,2}))(?:-t[0-9a-f]{7,40}(?:-g[0-9a-f]{7,40})?)?$`)

func localVersions(raw string) LocalVersions {
	v := LocalVersions{Desktop: buildversion.Current, Base: release.WindowsCoreBase, Kind: "unknown"}
	switch raw {
	case release.WindowsCoreLong:
		v.Core, v.Kind = v.Base, "observer-dev"
	case release.WindowsCoreBase + "-ERR-BuildInfo":
		v.Core, v.Kind = v.Base, "unstamped"
	default:
		if len(raw) <= 96 {
			if fields := numericCore.FindStringSubmatch(raw); fields != nil {
				v.Core, v.Kind = fields[1], "reported"
			}
		}
	}
	return v
}
