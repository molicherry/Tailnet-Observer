package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestDoctor(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"doctor"}, &out, &errOut)
	if runtime.GOOS != "windows" {
		if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), "requires Windows") {
			t.Fatal("unexpected platform support")
		}
		return
	}
	var report windowsfull.Report
	if code != 3 || errOut.Len() != 0 || json.Unmarshal(out.Bytes(), &report) != nil || report.WindowsBuild == 0 ||
		report.Ready || report.Signature != "not_checked" || report.VPNBackend != "not_linked" || report.BinaryArch != runtime.GOARCH {
		t.Fatalf("unexpected self-check result: exit %d, %s", code, out.String())
	}
}

func TestNoAccidentalLaunchOrArgumentDisclosure(t *testing.T) {
	for _, args := range [][]string{nil, {"install"}, {"service", "tskey-private"}, {"doctor", "obs_tok_private"}} {
		var out, errOut bytes.Buffer
		if code := run(t.Context(), args, &out, &errOut); code != 2 || out.Len() != 0 || errOut.String() != usage+"\n" {
			t.Fatal("unexpected argument handling")
		}
	}
}

func TestHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(t.Context(), []string{"--help"}, &out, &errOut); code != 0 || errOut.Len() != 0 || out.String() != usage+"\n" {
		t.Fatal("missing CLI usage")
	}
}

func TestCanceledCommands(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, cmd := range []string{"doctor", "service"} {
		var out, errOut bytes.Buffer
		if code := run(ctx, []string{cmd}, &out, &errOut); code != 1 || out.Len() != 0 || errOut.Len() == 0 {
			t.Fatalf("expected %s to stop without a result", cmd)
		}
	}
}

type closedOutput struct{}

func (closedOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDoctorWriteFailure(t *testing.T) {
	var errOut bytes.Buffer
	want := "cannot write self-check report\n"
	if runtime.GOOS != "windows" {
		want = "this Agent Full prototype requires Windows\n"
	}
	if code := run(t.Context(), []string{"doctor"}, closedOutput{}, &errOut); code != 1 || errOut.String() != want {
		t.Fatalf("unexpected doctor error: code=%d output=%s", code, errOut.String())
	}
}
