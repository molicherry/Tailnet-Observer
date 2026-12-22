package main

import (
	"path"
	"runtime/debug"
	"strings"
)

const (
	aarCore = "jni/arm64-v8a/libgojni.so"
	apkCore = "lib/arm64-v8a/libclash.so"

	outerCore = "core"
	embedded  = "github.com/metacubex/mihomo"
	metaTS    = "github.com/metacubex/tailscale"
	observer  = "github.com/molicherry/Tailnet-Observer"
)

// gomobile converts even relative module replacements to absolute paths.
// Check the build tree relationships before allowing the four logical names.
// Paths are build metadata only. Never open or export any of them.
func androidModules(name string, info *debug.BuildInfo, settings map[string]string) (map[string]bool, error) {
	if name != path.Base(aarCore) && name != path.Base(apkCore) ||
		info.Main.Path != "gobind" || info.Path != "gobind/gobind" ||
		settings["GOARCH"] != "arm64" || settings["CGO_ENABLED"] != "1" ||
		settings["-buildmode"] != "c-shared" || settings["-tags"] != "with_gvisor" || settings["-trimpath"] != "true" {
		return nil, errInfo
	}
	expected := map[string]string{
		outerCore: "v0.0.0-00010101000000-000000000000",
		embedded:  "v0.0.0-00010101000000-000000000000",
		metaTS:    "v0.0.0-20260821153257-ff0ecd818181",
		observer:  "v0.0.0",
	}
	paths := make(map[string]string)
	for _, d := range info.Deps {
		if d == nil || d.Path == "tailscale.com" {
			return nil, errInfo
		}
		v, known := expected[d.Path]
		if !known {
			if d.Replace != nil {
				return nil, errInfo
			}
			continue
		}
		r := d.Replace
		if d.Version != v || d.Sum != "" || r == nil || r.Version != "(devel)" || r.Sum != "" || r.Replace != nil {
			return nil, errInfo
		}
		p := strings.ReplaceAll(r.Path, "\\", "/")
		if !absoluteBuildPath(p) {
			return nil, errInfo
		}
		paths[d.Path] = p
	}
	if len(paths) != len(expected) {
		return nil, errInfo
	}
	workspace := path.Dir(paths[metaTS])
	if path.Dir(workspace) != paths[observer]+"/build" || !validModule(path.Base(workspace)) ||
		paths[metaTS] != workspace+"/metacubex-tailscale" || paths[outerCore] != workspace+"/flclash/core" ||
		paths[embedded] != paths[outerCore]+"/Clash.Meta" {
		return nil, errInfo
	}
	approved := make(map[string]bool, len(paths))
	for module := range paths {
		approved[module] = true
	}
	return approved, nil
}

// Treat paths from the builder the same way on the Windows and Linux hosts.
func absoluteBuildPath(p string) bool {
	if len(p) >= 3 && p[1:3] == ":/" && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z') {
		p = p[2:]
	}
	return path.IsAbs(p) && p != "/" && p == path.Clean(p) && !strings.ContainsAny(p, ":\r\n\t\x00")
}
