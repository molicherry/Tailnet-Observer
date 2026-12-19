//go:build integration && windows && ts_omit_logtail

// This controller uses the pinned official test server on loopback only.
// It runs the staged MetaCubeX control as a separate process.
package control_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

var expectedControlBuild = flag.String("local-test-sha256", "", "digest of the separate local test")

func TestLoopbackStoreLifecycle(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("cannot locate control")
	}
	fixture := filepath.Join(filepath.Dir(exe), "to-reload-cycle.test.exe")
	st, err := os.Lstat(fixture)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 160<<20 {
		t.Fatal("invalid receiver fixture")
	}
	f, err := os.Open(fixture)
	if err != nil {
		t.Fatal("unavailable fixture")
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	if errors.Join(err, f.Close()) != nil || fmt.Sprintf("%x", h.Sum(nil)) != *expectedControlBuild {
		t.Fatal("wrong fixture")
	}
	for _, mode := range []string{"ephemeral", "memory", "stable"} {
		t.Run(mode, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 100*time.Second)
			defer stop()
			srv := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"), Logf: logger.Discard}
			local := httptest.NewServer(srv)
			srv.HTTPTestServer = local
			defer local.Close()
			cmd := exec.CommandContext(ctx, fixture, "-test.run=^TestLabStoreShutdown$", "-test.timeout=90s", "-test.v", "-lab-control="+local.URL, "-lab-life="+mode)
			cmd.Env = []string{"TEMP=" + t.TempDir(), "TMP=" + t.TempDir(), "GOMAXPROCS=2", "SystemRoot=" + os.Getenv("SystemRoot")}
			raw, err := cmd.Output()
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "STORE ") {
					t.Log(strings.TrimSpace(line))
				}
			}
			if err != nil || !strings.Contains(string(raw), "--- PASS: TestLabStoreShutdown") || !strings.Contains(string(raw), "STORE verified="+mode) {
				t.Fatal("lifecycle not confirmed")
			}
		})
	}
}
