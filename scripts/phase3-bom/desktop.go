package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"unicode/utf8"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

const (
	desktopName    = "Observer-Desktop.exe"
	desktopNotices = "Desktop-Notices.txt"
	desktopModule  = observer + "/desktop"
	noticeHeader   = "# Licenses\n\nThe app bundles dependencies which contain the following licenses:\n"
)

var (
	errDesktop  = errors.New("desktop binary, bundled notices and lock file do not match")
	noticeEntry = regexp.MustCompile("^((?:@[a-z0-9-]+/)?[a-z0-9-]+) - ([0-9]+[.][0-9]+[.][0-9]+) [(]([A-Za-z0-9.-]+)[)]$")
	// Review the set again if the fixed desktop build starts shipping new code.
	noticeLicenses = map[string]string{
		"@lucide/vue": "ISC", "@vue/reactivity": "MIT", "@vue/runtime-core": "MIT",
		"@vue/runtime-dom": "MIT", "@vue/shared": "MIT",
	}
)

func digestHex(raw []byte) string {
	d := sha256.Sum256(raw)
	return hex.EncodeToString(d[:])
}

func addDesktop(ctx context.Context, source, lock string, binary []byte, info *debug.BuildInfo, doc *bom.Document) error {
	if doc == nil || doc.Metadata.Component.Name != desktopName || info == nil || info.Main.Path != desktopModule || info.Path != desktopModule {
		return errDesktop
	}
	// goInventory has already checked the platform, architecture, CGO, main
	// module and uniqueness of all these build settings.
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != "windows" || settings["-buildmode"] != "exe" || settings["-tags"] != "desktop,production,ts_omit_logtail" || settings["-trimpath"] != "true" {
		return errDesktop
	}
	raw, err := regular(ctx, filepath.Join(filepath.Dir(source), desktopNotices), 256<<10)
	if err != nil {
		return err
	}
	// The exact Vite notice is embedded via go:embed as well as copied into
	// the kit. Require both representations to agree before parsing anything.
	if bytes.Count(binary, raw) != 1 {
		return errDesktop
	}
	locked, err := regular(ctx, lock, 1<<20)
	if err != nil {
		return err
	}
	packages, err := desktopComponents(ctx, raw, locked)
	if err != nil {
		return err
	}
	app := &doc.Metadata.Component
	app.Properties = append(app.Properties,
		bom.Property{Name: "observer:frontend-evidence", Value: "Bundled Vite notices and matching npm lock entries only. Incomplete."},
		bom.Property{Name: "observer:desktop-notices-sha256", Value: digestHex(raw)},
		bom.Property{Name: "observer:desktop-lock-sha256", Value: digestHex(locked)},
	)
	for i, p := range app.Properties {
		if p.Name == "observer:scope" {
			app.Properties[i].Value = "Go build metadata and bundled desktop notices. No assurance of complete licenses, source provenance or signatures."
		}
	}
	doc.Components = append(doc.Components, packages...)
	return ctx.Err()
}

// Object fields used for identity must have one interpretation. In
// particular a second entry with the same (even escaped) key is not valid.
func lockObject(b []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, e := dec.Token(); e != nil || t != json.Delim('{') {
		return nil, errDesktop
	}
	m := make(map[string]json.RawMessage)
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		var v json.RawMessage
		if err != nil || !ok || m[key] != nil || dec.Decode(&v) != nil {
			return nil, errDesktop
		}
		m[key] = v
	}
	if t, e := dec.Token(); e != nil || t != json.Delim('}') {
		return nil, errDesktop
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errDesktop
	}
	return m, nil
}

func lockString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func licenseRecord(name, ver, license string, raw json.RawMessage) (bom.Component, error) {
	p, err := lockObject(raw)
	if err != nil || lockString(p["version"]) != ver || lockString(p["license"]) != license || p["link"] != nil || p["dev"] != nil || p["optional"] != nil {
		return bom.Component{}, errDesktop
	}
	if p["name"] != nil && lockString(p["name"]) != name {
		return bom.Component{}, errDesktop
	}
	if lockString(p["resolved"]) != "https://registry.npmjs.org/"+name+"/-/"+path.Base(name)+"-"+ver+".tgz" {
		return bom.Component{}, errDesktop
	}
	sum := lockString(p["integrity"])
	h, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sum, "sha512-"))
	if err != nil || len(h) != sha512.Size || "sha512-"+base64.StdEncoding.EncodeToString(h) != sum {
		return bom.Component{}, errDesktop
	}
	// The lock's integrity string covers the package archive, not the
	// rendered JS. Record it as evidence, not as a hash of a component.
	return bom.Component{Type: "library", Name: name, Version: ver, Properties: []bom.Property{
		{Name: "npm:integrity", Value: sum}, {Name: "npm:declared-license", Value: license}, {Name: "observer:source", Value: "vite-bundled-notices"},
	}}, nil
}

// Keep the additional Feather notice that accompanies the icon package.
// Text markers are a regression check, not a legal assessment.
func noticeText(name, body string) bool {
	if !strings.Contains(body, "Copyright") || !strings.Contains(body, "The MIT License (MIT)") || !strings.Contains(body, "Permission is hereby granted") {
		return false
	}
	return name != "@lucide/vue" || (strings.Contains(body, "ISC License") && strings.Contains(body, "Permission to use") && strings.Contains(body, "Feather"))
}

func desktopComponents(ctx context.Context, notice, locked []byte) ([]bom.Component, error) {
	return viteComponents(ctx, notice, locked, "observer-desktop", noticeLicenses, noticeText)
}

// Both frontends ship Vite notices. Only the reviewed set for the selected
// application may appear, even when the input lock also contains other packages.
func viteComponents(ctx context.Context, notice, locked []byte, app string, expected map[string]string, checkText func(string, string) bool) ([]bom.Component, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !utf8.Valid(notice) || !utf8.Valid(locked) || bytes.IndexByte(notice, 0) >= 0 {
		return nil, errDesktop
	}
	sections := strings.Split(strings.ReplaceAll(string(notice), "\r\n", "\n"), "\n## ")
	if len(sections) != 1+len(expected) || sections[0] != noticeHeader {
		return nil, errDesktop
	}
	root, err := lockObject(locked)
	if err != nil || string(root["lockfileVersion"]) != "3" || lockString(root["name"]) != app {
		return nil, errDesktop
	}
	pkgs, err := lockObject(root["packages"])
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []bom.Component
	for _, sec := range sections[1:] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		header, body, ok := strings.Cut(sec, "\n")
		m := noticeEntry.FindStringSubmatch(header)
		if !ok || len(m) != 4 || seen[m[1]] || expected[m[1]] != m[3] || !checkText(m[1], body) {
			return nil, errDesktop
		}
		name := m[1]
		seen[name] = true
		k := "node_modules/" + name
		for other := range pkgs {
			if strings.HasSuffix(other, "/"+k) {
				return nil, errDesktop
			}
		}
		c, err := licenseRecord(name, m[2], m[3], pkgs[k])
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}
