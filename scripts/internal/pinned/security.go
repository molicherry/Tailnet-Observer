package pinned

import (
	"errors"
	"runtime/debug"
)

// Match the exact modules recorded by the linked binary, independently of
// the builder's go.mod. Source-only modules that were not linked don't count.
type modulePin struct {
	path, version, sum string
}

func hasPins(info *debug.BuildInfo, pins ...modulePin) bool {
	if info == nil {
		return false
	}
	for _, want := range pins {
		seen := false
		for _, dep := range info.Deps {
			if dep == nil {
				return false
			}
			if dep.Path != want.path {
				continue
			}
			if seen || dep.Version != want.version || dep.Sum != want.sum || dep.Replace != nil {
				return false
			}
			seen = true
		}
		if !seen {
			return false
		}
	}
	return true
}

func networkPins(info *debug.BuildInfo) bool {
	return info != nil && info.GoVersion == OfficialGo && hasPins(info,
		modulePin{"golang.org/x/crypto", "v0.60.0", "h1:ZZMKc4TJTB73XU6H3cfAlI5bOWTnn47DUwAop52Vv/I="},
		modulePin{"golang.org/x/net", "v0.64.0", "h1:53ifrhEzp+ONK30skBCpjs0ucZyn/eIpWUhqQQjrFNM="},
	)
}

// The Linux desktop client and collector use a dedicated build list, while
// the Server and Lite keep the old integration pin. Check linked bytes.
func LinuxClientPins(info *debug.BuildInfo) bool {
	return networkPins(info) && hasPins(info, modulePin{"tailscale.com", "v1.106.6", LinuxSum})
}

// AndroidInventoryPins accepts the prior development build for read-only
// inventory. Never use this function to approve a newly compiled executable.
func AndroidInventoryPins(info *debug.BuildInfo) bool {
	if info != nil && info.GoVersion == "go1.27.4" {
		return hasPins(info,
			modulePin{"golang.org/x/crypto", "v0.59.0", "h1:xS2jhqYbzNrpvkWP2YTDf4TJwBy3ykR03i8vFDxEc7c="},
			modulePin{"golang.org/x/net", "v0.62.0", "h1:18ELalfM5+XNRwzM2nYqXsZQ9ByS1uhj2O/U7+5jqRY="},
		)
	}
	return networkPins(info)
}

func checkDaemonPins(info *debug.BuildInfo) error {
	if !networkPins(info) {
		return errors.New("unexpected Full compiler or network dependencies")
	}
	var platform string
	for _, setting := range info.Settings {
		if setting.Key == "GOOS" {
			if platform != "" {
				return errors.New("duplicate Full platform")
			}
			platform = setting.Value
		}
	}
	switch platform {
	case "windows":
		return nil
	case "linux":
		if hasPins(info, modulePin{"github.com/pkg/sftp", "v1.13.13", "h1:lfbNTnT3zEilT8XxmwBBb5sdqJJBTunll5OVNCZPwrs="}) {
			return nil
		}
	}
	return errors.New("unexpected Full platform or SFTP dependency")
}

func desktopPins(info *debug.BuildInfo) bool {
	return networkPins(info) && hasPins(info,
		modulePin{"github.com/wailsapp/wails/v2", "v2.13.0", "h1:S7OgXWpj72V91unF8iDWJKbcS9ZpwCT3R0QVru4v2Mg="},
		modulePin{"github.com/wailsapp/go-webview2", "v1.0.22", "h1:YT61F5lj+GGaat5OB96Aa3b4QA+mybD0Ggq6NZijQ58="},
		modulePin{"git.sr.ht/~jackmordaunt/go-toast/v2", "v2.0.3", "h1:N3IGoHHp9pb6mj1cbXbuaSXV/UMKwmbKLf53nQmtqMA="},
	)
}
