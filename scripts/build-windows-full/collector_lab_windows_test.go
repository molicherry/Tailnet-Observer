//go:build windows && amd64 && integration && observer_background_lab

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"fmt"
	"go/format"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

//go:embed testdata/collector_producer_test.go
var testFeedProducer []byte

// The two binaries are built separately. The installed Windows client and
// its state directory, service, registry, and named pipes are never queried.
func TestWindowsBackgroundFeedLab(t *testing.T) {
	if runtime.Version() != pinned.OfficialGo {
		t.Fatal("use the pinned Go toolchain")
	}
	t.Chdir("../..")
	ctx := t.Context()
	if err := os.MkdirAll("build", 0700); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat("build")
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("build directory")
	}
	work, err := os.MkdirTemp("build", "feed-lab-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if !filepath.IsLocal(work) || filepath.Dir(work) != "build" || os.RemoveAll(work) != nil {
			t.Error("temporary core cleanup")
		}
	}()
	src := filepath.Join(work, "core")
	if err := pinned.StageWindows(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := pinned.PatchWindows(ctx, src); err != nil {
		t.Fatal(err)
	}
	fixture, err := format.Source(testFeedProducer)
	if err != nil || !bytes.Equal(fixture, bytes.ReplaceAll(testFeedProducer, []byte("\r\n"), []byte("\n"))) {
		t.Fatal("producer fixture format")
	}
	dest := filepath.Join(src, "ipn", "localapi", "observer_feed_producer_windows_test.go")
	if _, err := os.Lstat(dest); !os.IsNotExist(err) || os.WriteFile(dest, fixture, 0600) != nil {
		t.Fatal("lab fixture")
	}
	mod, err := pinned.WindowsAgentModule(work)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := []string{"CGO_ENABLED=1", "GOAMD64=v1"}
	compile := func(d, tag, name string, args ...string) string {
		t.Helper()
		target := filepath.Join(dir, name+".test.exe")
		flags := []string{"test", "-c", "-race", "-buildvcs=false", "-mod=readonly", "-tags=" + tag, "-o", target}
		if err := pinned.Run(ctx, d, env, nil, os.Stdout, "go", append(flags, args...)...); err != nil {
			t.Fatal(err)
		}
		return target
	}
	core := compile(src, "ts_omit_logtail,observer_full,observer_background_lab", "feed", "./ipn/localapi")
	client := compile(pinned.Integration, "ts_omit_logtail,observer_windows_full,integration,observer_background_lab", "client", "-modfile="+mod, ".")
	pairBackgroundPipes(t, dir, core, client)
}

// Exchange only a random local pipe suffix and the sibling PID. Each end
// checks the other with the Windows pipe APIs. No parent has to listen.
func pairBackgroundPipes(t *testing.T, dir, core, client string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	type child struct {
		cmd  *exec.Cmd
		name string
		in   io.WriteCloser
		out  bytes.Buffer
	}
	a := &child{name: "TestObserverFeedProducerLab"}
	b := &child{name: "TestBackgroundFeedConsumerLab"}
	children := []*child{a, b}
	defer func() {
		cancel()
		for _, c := range children {
			if c.in != nil && c.in.Close() != nil {
				t.Error("lab stdin cleanup")
			}
			if c.cmd != nil && c.cmd.Process != nil && c.cmd.ProcessState == nil {
				if err := c.cmd.Wait(); err != nil {
					t.Log("cancelled lab child")
				}
			}
		}
	}()
	for i, path := range []string{core, client} {
		ch := children[i]
		cmd := exec.CommandContext(ctx, path, "-test.v", "-test.count=1", "-test.timeout=30s", "-test.run=^"+ch.name+"$")
		cmd.Dir = dir
		cmd.Stdout, cmd.Stderr = &ch.out, &ch.out
		ch.cmd = cmd
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal("lab stdin")
		}
		ch.in = input
		if err := cmd.Start(); err != nil {
			t.Fatal("lab start")
		}
	}
	var session [16]byte
	rand.Read(session[:])
	for i, ch := range children {
		if n, err := ch.in.Write(session[:]); n != len(session) || err != nil {
			t.Fatal("lab session")
		}
		if _, err := fmt.Fprintln(ch.in, children[1-i].cmd.Process.Pid); err != nil || ch.in.Close() != nil {
			t.Fatal("lab peer")
		}
		ch.in = nil
	}
	for _, ch := range []*child{b, a} {
		if err := ch.cmd.Wait(); err != nil || !bytes.Contains(ch.out.Bytes(), []byte("--- PASS: "+ch.name+" (")) {
			t.Errorf("%s failed: %v", ch.name, err)
			cancel()
		}
	}
}
