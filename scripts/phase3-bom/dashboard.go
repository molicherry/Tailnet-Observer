package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"unicode/utf8"

	bom "github.com/molicherry/Tailnet-Observer/scripts/internal/cyclonedx"
)

const (
	serverName   = "observer-server"
	serverModule = observer + "/integrations/tsnetserver"
)

var (
	errDashboard = errors.New("expected matching Linux server, dashboard build, notices and npm lock")
	webAsset     = regexp.MustCompile("^(index|PathChart|style)-[A-Za-z0-9_-]{8}[.](js|css)$")
)

func webNoticeText(name, body string) bool {
	switch name {
	case "echarts":
		return strings.Contains(body, "Apache License") && strings.Contains(body, "Version 2.0, January 2004") &&
			strings.Contains(body, "END OF TERMS AND CONDITIONS") && strings.Contains(body, "WITHOUT WARRANTIES OR CONDITIONS")
	case "tslib":
		return strings.Contains(body, "Copyright (c) Microsoft Corporation.") &&
			strings.Contains(body, "Permission to use, copy, modify, and/or distribute") && strings.Contains(body, "DISCLAIMS ALL WARRANTIES")
	case "zrender":
		return strings.Contains(body, "BSD 3-Clause License") && strings.Contains(body, "Baidu Inc.") &&
			strings.Contains(body, "Redistributions of source code") && strings.Contains(body, "IN NO EVENT SHALL THE COPYRIGHT HOLDER")
	default:
		return noticeText(name, body)
	}
}

func dashboardComponents(ctx context.Context, licenses, notices, locked []byte) ([]bom.Component, error) {
	// The Vite license output does not include the additional upstream
	// NOTICE and D3 text emitted by the dashboard's generateBundle hook.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !utf8.Valid(notices) || bytes.IndexByte(notices, 0) >= 0 ||
		!bytes.HasPrefix(notices, []byte("Apache ECharts\n")) ||
		!bytes.Contains(notices, []byte("The Apache Software Foundation")) ||
		!bytes.Contains(notices, []byte("Copyright 2010-2016 Mike Bostock")) ||
		!bytes.Contains(notices, []byte("Redistributions in binary form")) ||
		!bytes.Contains(notices, []byte("IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS")) {
		return nil, errDashboard
	}
	expected := maps.Clone(noticeLicenses)
	expected["echarts"], expected["tslib"], expected["zrender"] = "Apache-2.0", "0BSD", "BSD-3-Clause"
	items, err := viteComponents(ctx, licenses, locked, "web", expected, webNoticeText)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errDashboard
	}
	return items, nil
}

// Accept the reviewed production layout only. A renamed chunk, a source map
// or an unexpected file requires checking the build and updating this list.
// All names used in the report come from this allowlist.
func dashboardFiles(root *os.Root) ([]string, error) {
	files := []string{"index.html", "observer.svg", "licenses.txt", "notices.txt"}
	for _, dir := range []string{"dist", "dist/assets"} {
		st, err := root.Lstat(dir)
		if err != nil || !st.IsDir() {
			return nil, errDashboard
		}
		d, err := root.Open(dir)
		if err != nil {
			return nil, errDashboard
		}
		entries, readErr := d.ReadDir(6)
		if closeErr := d.Close(); (readErr != nil && !errors.Is(readErr, io.EOF)) || closeErr != nil {
			return nil, errDashboard
		}
		if dir == "dist" {
			if len(entries) != len(files)+1 {
				return nil, errDashboard
			}
			for _, e := range entries {
				if e.Name() != "assets" && !slices.Contains(files, e.Name()) {
					return nil, errDashboard
				}
			}
			continue
		}
		if len(entries) != 3 {
			return nil, errDashboard
		}
		want := map[string]string{"index": "js", "PathChart": "js", "style": "css"}
		for _, e := range entries {
			m := webAsset.FindStringSubmatch(e.Name())
			if len(m) != 3 || want[m[1]] != m[2] {
				return nil, errDashboard
			}
			delete(want, m[1])
			files = append(files, "assets/"+e.Name())
		}
	}
	return files, nil
}

func addDashboard(ctx context.Context, dir string, binary []byte, info *debug.BuildInfo, doc *bom.Document) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if doc == nil || doc.Metadata.Component.Name != serverName || info == nil || info.Main.Path != serverModule || info.Path != serverModule {
		return errDashboard
	}
	// goInventory has checked the architecture, CGO and duplicate settings.
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != "linux" || settings["-buildmode"] != "exe" || settings["-tags"] != "ts_omit_logtail,observer_web" || settings["-trimpath"] != "true" {
		return errDashboard
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() {
		return errDashboard
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errDashboard
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	files, err := dashboardFiles(root)
	if err != nil {
		return err
	}
	locked, err := rootedFile(ctx, root, "package-lock.json", 1<<20)
	if err != nil {
		return err
	}
	var assets []bom.Component
	expected := map[string][]byte{"dist/": nil, "dist/assets/": nil}
	for _, name := range files {
		data, err := rootedFile(ctx, root, "dist/"+name, 2<<20)
		if err != nil {
			return err
		}
		expected["dist/"+name] = data
		assets = append(assets, bom.Component{Type: "file", Name: name, Hashes: []bom.Hash{{Algorithm: "SHA-256", Content: digestHex(data)}}})
	}
	if err := checkDashboardFS(ctx, binary, settings["GOARCH"], expected); err != nil {
		return err
	}
	packages, err := dashboardComponents(ctx, expected["dist/licenses.txt"], expected["dist/notices.txt"], locked)
	if err != nil {
		return err
	}
	app := &doc.Metadata.Component
	for i, p := range app.Properties {
		if p.Name == "observer:scope" {
			app.Properties[i].Value = "Go build metadata, matching dashboard files and Vite notices. No assurance of complete licenses, source provenance or signatures."
		}
	}
	app.Properties = append(app.Properties,
		bom.Property{Name: "observer:frontend-evidence", Value: "Dashboard files matched by name and content, Vite notices and matching npm lock entries only. Incomplete."},
		bom.Property{Name: "observer:web-lock-sha256", Value: digestHex(locked)},
	)
	doc.Components = append(doc.Components, assets...)
	doc.Components = append(doc.Components, packages...)
	return ctx.Err()
}
