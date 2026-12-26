// Command stage-android-full prepares a disposable Android Full module overlay.
// It never edits the module cache, the Linux service or the Embedded source tree.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func main() {
	name := flag.String("out", "android-full-core", "new directory name below build")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := stage(ctx, *name); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func stage(ctx context.Context, name string) error {
	if name == "" || !filepath.IsLocal(name) || name != filepath.Base(name) || strings.ContainsAny(name, "./\\:") {
		return errors.New("expected a new directory name below build")
	}
	dir := filepath.Join("build", name)
	if err := os.MkdirAll("build", 0700); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	src := filepath.Join(dir, "tailscale")
	if err := pinned.StageWindows(ctx, src); err != nil {
		return err
	}
	if err := pinned.PatchAndroid(ctx, src); err != nil {
		return err
	}
	mod, err := pinned.AndroidModule(dir)
	if err != nil {
		return err
	}
	dst := filepath.ToSlash(filepath.Join("..", "..", src))
	return pinned.Run(ctx, pinned.Integration, nil, nil, os.Stdout, "go", "mod", "edit", "-modfile="+mod,
		"-replace="+pinned.WindowsModule+"="+dst,
		"-replace="+pinned.TransportModule+"="+dst+"/observer-wireguard")
}
