//go:build observer_web

// Package web embeds only the production dashboard built by Vite.
package web

import (
	"embed"
	"io/fs"
)

//go:embed dist/index.html dist/observer.svg dist/assets/*.js dist/assets/*.css dist/licenses.txt dist/notices.txt
var files embed.FS

func Assets() (fs.FS, error) { return fs.Sub(files, "dist") }
