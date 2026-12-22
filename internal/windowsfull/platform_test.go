package windowsfull

import (
	"strconv"
	"testing"

	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestWindowsFullTargets(t *testing.T) {
	for _, tc := range testutil.WindowsTargets() {
		t.Run(tc.Name, func(t *testing.T) {
			host := Report{NativeArch: tc.Native, BinaryArch: "amd64", WindowsBuild: tc.Build}
			build := strconv.Itoa(int(tc.Build))
			host.classifyOS(tc.Major, tc.Product, tc.Installation, build)
			if host.X64Baseline != tc.Client || host.ServerX64 != tc.Server || host.SupportsFull() != (tc.Client || tc.Server) {
				t.Fatalf("workstation=%t server=%t", host.X64Baseline, host.ServerX64)
			}
			host.BinaryArch = "arm64"
			host.classifyOS(tc.Major, tc.Product, tc.Installation, build)
			if host.X64Baseline || host.ServerX64 || host.SupportsFull() {
				t.Fatal("non-x64 process accepted")
			}
		})
	}
}

func TestWindowsFullServerIncompleteOrConflicting(t *testing.T) {
	host := Report{NativeArch: "amd64", BinaryArch: "amd64", WindowsBuild: 26100}
	for _, value := range []string{"", "20348", "26100.1", "#26100", "026100", "26100 "} {
		host.classifyOS(10, 3, "Server", value)
		if host.SupportsFull() {
			t.Fatalf("invalid registry evidence %q accepted", value)
		}
	}
	if (Report{X64Baseline: true, ServerX64: true}).SupportsFull() {
		t.Fatal("ambiguous target accepted")
	}
}
