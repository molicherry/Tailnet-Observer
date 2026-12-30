//go:build windows && amd64

package winsetup

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestDesktopSetupChoice(t *testing.T) {
	for _, fresh := range []bool{true, false} {
		for _, migrated := range []bool{true, false} {
			s := setupSteps{page: desktopStep, eligible: configure, installed: fresh, migrated: migrated && !fresh}
			if s.choose(clean) || s.choose(resume) || s.choose(preserve) || !s.canCheck() || !s.moreAvailable() ||
				s.expanded || !strings.Contains(s.text().next, "打开客户端") {
				t.Fatal("desktop route should not select installation or migration")
			}
			if r, close := s.next(); !close || r != desktopOnly {
				t.Fatal("opening the desktop must not enroll the device")
			}
			s.preview = true
			if r, close := s.next(); !close || r != "" || s.canCheck() {
				t.Fatal("preview allowed write")
			}
			s.preview = false
			s.eligible = resume
			if r, close := s.next(); !close || r != "" {
				t.Fatal("wrong route")
			}
		}
	}
}

func TestCleanDesktopRequiresRealHostEvidence(t *testing.T) {
	good := observed(clean)
	good.supplement = "missing"
	good.stock.Service, good.stock.Layout, good.stock.Destination = "running", "other", "present"
	if !cleanDesktopCandidate(good) {
		t.Fatal("clean host rejected")
	}
	for _, verified := range []bool{false, true} {
		log := diagnosticLog{cleanFull: verified}
		log.machine(good, 22631, true)
		text := strings.Join(log.lines, "\n")
		if (len(log.issues) == 0) != verified ||
			strings.Contains(text, "[通过] PLAN  已核对全新安装的 Full 和驱动，可在客户端开启监控同步。") != verified ||
			strings.Contains(text, "[通过] SVC01  Observer Full 服务正在运行，进程路径已核对。") != verified {
			t.Fatal("clean host diagnostics trusted a location alone")
		}
	}
	bad := []func(*inspection){
		func(i *inspection) { i.stock.Destination = "missing" }, func(i *inspection) { i.stock.Layout = "original" },
		func(i *inspection) { i.stock.Service = "stopped" }, func(i *inspection) { i.evidence = preparedOnly },
		func(i *inspection) { i.noGuard = false }, func(i *inspection) { i.recovery = "present" }, func(i *inspection) { i.private = "present" },
		func(i *inspection) { i.supplement = "present" }, func(i *inspection) { i.stock.Workstation = false; i.stock.ServerX64 = false },
	}
	for j, mutate := range bad {
		other := good
		mutate(&other)
		if cleanDesktopCandidate(other) {
			t.Fatalf("unauthorized clean host %d", j)
		}
	}
}

func TestDesktopInventoryNeedsBothFiles(t *testing.T) {
	item := func(name, digest string) string {
		return fmt.Sprintf(`{"type":"file","name":%q,"hashes":[{"alg":"SHA-256","content":%q}]}`, name, digest)
	}
	core := item("tailscaled.exe", strings.Repeat("13", 32))
	driver := item("wintun.dll", strings.Repeat("42", 32))
	good := core + "," + driver
	for _, data := range []string{good, "", core, driver, good + "," + driver, core + "," + core + "," + driver,
		strings.Replace(good, "SHA-256", "SHA-1", 1), strings.Replace(good, "file", "application", 1),
		strings.Replace(good, strings.Repeat("42", 32), strings.Repeat("00", 32), 1),
		strings.Replace(good, strings.Repeat("13", 32), "abc", 1)} {
		mock := fstest.MapFS{"Clean/" + windowsfull.InstallerInventory: {Data: []byte(`{"components":[` + data + `]}`)}}
		c, d, e := cleanDesktopFiles(mock)
		if (e == nil) != (data == good) || e == nil && (c[0] != 0x13 || d[31] != 0x42) {
			t.Fatal("invalid release inventory result")
		}
		if _, ok := desktopPayload(mock); ok {
			t.Fatal("legacy kit must not offer a desktop update")
		}
		mock["Desktop/"+desktopExe] = &fstest.MapFile{Data: []byte("synthetic")}
		if _, ok := desktopPayload(mock); !ok {
			t.Fatal("missing desktop")
		}
	}
}

func TestDesktopExistingDirectoryDoesNotMerge(t *testing.T) {
	files := fstest.MapFS{}
	for _, name := range windowsfull.DesktopFiles() {
		files[name] = &fstest.MapFile{Data: []byte("new-" + name)}
	}
	for _, name := range []string{desktopExe, "observer-agent-full.exe", "other.txt"} {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			path := filepath.Join(d, name)
			if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			if publishDesktop(t.Context(), d, files) == nil {
				t.Fatal("accepted a partial or unrelated directory")
			}
			entries, err := os.ReadDir(d)
			if err != nil || len(entries) != 1 || entries[0].Name() != name {
				t.Fatal("changed existing directory", err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != "existing" {
				t.Fatal("overwrote existing file", err)
			}
		})
	}
}

func TestDesktopNativeLinkOnlyInTemp(t *testing.T) {
	if unsafe.Sizeof(shellExecution{}) != 112 || unsafe.Offsetof(shellExecution{}.process) != 104 {
		t.Fatal("incorrect SHELLEXECUTEINFOW layout")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, desktopExe)
	link := filepath.Join(dir, "fixture.lnk")
	if err := os.WriteFile(exe, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if writeDesktopLink(ctx, exe, link) == nil || writeDesktopLink(t.Context(), exe+".wrong", link) == nil {
		t.Fatal("unexpected link")
	}
	if err := writeDesktopLink(t.Context(), exe, link); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(link)
	if err != nil || len(data) < 76 || binary.LittleEndian.Uint32(data) != 76 || binary.LittleEndian.Uint32(data[20:])&0x20 != 0 || !bytes.Contains(data, []byte(desktopExe)) {
		t.Fatal("invalid or parameterized shell link")
	}
	if writeDesktopLink(t.Context(), exe, link) == nil {
		t.Fatal("existing link overwritten")
	}
	if got, err := os.ReadFile(link); err != nil || !bytes.Equal(got, data) {
		t.Fatal("link changed")
	}
}
