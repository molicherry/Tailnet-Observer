//go:build windows && integration && androidapp && ts_omit_logtail

// Only built into the opt-in Android control. The installed app, its data,
// the system VPN and root are outside this fixture (D07, T40, T81, AT35).
package mobileapp_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const usbCore = "mobile-core-arm64.test"
const usbRoot = "/data/local/tmp/observer-t81-"

var usbHome = regexp.MustCompile("^" + usbRoot + "[A-Za-z0-9]{12}$")
var usbID = regexp.MustCompile("^transport_id:([1-9][0-9]{0,9})$")

// Require a single attached device, identified independently as USB. Retain
// the transport ID, so reconnecting a device cannot silently move a run.
func uniqueUSB(serial, devices string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(devices, "\r", ""), "\n")
	if serial == "" || serial == "unknown" || len(lines) != 2 || lines[0] != "List of devices attached" {
		return "", errors.New("expected one USB device")
	}
	fields := strings.Fields(lines[1])
	if len(fields) < 3 || fields[0] != serial || fields[1] != "device" {
		return "", errors.New("USB identity mismatch")
	}
	id := usbID.FindStringSubmatch(fields[len(fields)-1])
	if id == nil {
		return "", errors.New("missing USB transport")
	}
	return id[1], nil
}

type usbRun func(context.Context, ...string) (string, error)

func adbOutput(adb string) usbRun {
	return func(ctx context.Context, args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(c, adb, args...).Output()
		if err != nil {
			return "", errors.New("ADB operation failed")
		}
		return strings.TrimSpace(string(out)), nil
	}
}

func (run usbRun) shell(ctx context.Context, line string) (string, error) {
	return run(ctx, "shell", "-n", "-T", line)
}

// Bracket the phone's clock by both host times. Only emit the differences.
// ADB scheduling delays widen the bound and are not interpreted as skew.
func (run usbRun) clockBounds(t *testing.T, stage string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for n := 1; n <= 3; n++ {
		start := time.Now().UnixMilli()
		s, err := run.shell(ctx, "date +%s%3N")
		end := time.Now().UnixMilli()
		at, parseErr := strconv.ParseInt(s, 10, 64)
		if err != nil || parseErr != nil || len(s) != 13 || end < start {
			t.Error("USB clock measurement unavailable")
			return
		}
		fmt.Printf("CLOCK stage=%s sample=%d phone_minus_host_min_ms=%d max_ms=%d\n", stage, n, at-end, at-start)
	}
}

// A name alone does not prove ownership. Don't remove a reverse mapping
// whose destination was replaced or a file with changed contents.
type usbLab struct {
	run         usbRun
	dir, digest string
	bound       []string
}

func (d *usbLab) matches(ctx context.Context) bool {
	if !usbHome.MatchString(d.dir) {
		return false
	}
	file := d.dir + "/" + usbCore
	got, err := d.run.shell(ctx, "test ! -L "+file+" && test -f "+file+" && sha256sum "+file)
	return err == nil && got == d.digest+"  "+file
}

func (d *usbLab) unbind(ctx context.Context, spec string) error {
	list, err := d.run(ctx, "reverse", "--list")
	if err != nil {
		return err
	}
	for _, row := range strings.Split(list, "\n") {
		f := strings.Fields(row)
		if len(f) == 3 && f[1] == spec && f[2] == spec {
			_, err = d.run(ctx, "reverse", "--remove", spec)
			return err
		}
	}
	return errors.New("expected reverse mapping changed")
}

func (d *usbLab) cleanup() error {
	// Test callbacks run after cancellation. Give cleanup its own finite budget.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var err error
	for _, spec := range d.bound {
		err = errors.Join(err, d.unbind(ctx, spec))
	}
	if s, e := d.run(ctx, "reverse", "--list"); e != nil || s != "" {
		err = errors.Join(err, errors.New("reverse cleanup unconfirmed"))
	}
	if !usbHome.MatchString(d.dir) {
		return errors.Join(err, errors.New("invalid USB directory"))
	}
	file := d.dir + "/" + usbCore
	if d.matches(ctx) {
		if _, e := d.run.shell(ctx, "rm -- "+file); e != nil {
			err = errors.Join(err, errors.New("test file cleanup failed"))
		}
	}
	// On a partial upload or changed file, rmdir fails without touching it.
	if _, e := d.run.shell(ctx, "rmdir "+d.dir+" && test ! -e "+d.dir); e != nil {
		err = errors.Join(err, errors.New("temporary test directory retained"))
	}
	return err
}

func (d *usbLab) reserve(ctx context.Context, ports []int) error {
	if len(ports) != 2 && len(ports) != 4 {
		return errors.New("unexpected USB port count")
	}
	seen := make(map[int]bool, len(ports))
	for _, p := range ports {
		if p < 1024 || p > 65535 || seen[p] {
			return errors.New("invalid local port")
		}
		seen[p] = true
	}
	for _, p := range ports {
		spec := "tcp:" + strconv.Itoa(p)
		if _, err := d.run(ctx, "reverse", "--no-rebind", spec, spec); err != nil {
			return errors.New("cannot reserve USB reverse")
		}
		d.bound = append(d.bound, spec)
	}
	return nil
}

func TestMobileAndroidReload(t *testing.T) {
	runUSBReload(t, false)
}

func TestMobileAndroidActiveReload(t *testing.T) {
	runUSBReload(t, true)
}

func runUSBReload(t *testing.T, hold bool) {
	t.Helper()
	runReload(t, prepareUSBCore(t, false), hold)
}

// Delivery and reload use different test executables, each pinned by the
// caller before any USB access. They share the same transfer and cleanup.
func prepareUSBCore(t *testing.T, delivery bool) deviceCommand {
	t.Helper()
	file, digest := pinnedMobileCore(t, usbCore)
	adb := os.Getenv("OBSERVER_TEST_ADB_TOOL")
	if !filepath.IsAbs(adb) || !strings.EqualFold(filepath.Base(adb), "adb.exe") {
		t.Fatal("explicit ADB binary required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	host := adbOutput(adb)
	serial, e1 := host(ctx, "-d", "get-serialno")
	devices, e2 := host(ctx, "devices", "-l")
	id, e3 := uniqueUSB(serial, devices)
	if errors.Join(e1, e2, e3) != nil {
		t.Fatal("expected one authorized USB device")
	}
	target := []string{"-t", id}
	run := usbRun(func(ctx context.Context, args ...string) (string, error) {
		return host(ctx, append(target, args...)...)
	})
	abi, err := run.shell(ctx, "getprop ro.product.cpu.abi")
	if err != nil || abi != "arm64-v8a" {
		t.Fatal("ARM64 Android required")
	}
	if list, err := run(ctx, "reverse", "--list"); err != nil || list != "" {
		t.Fatal("expected no pre-existing reverse mappings")
	}
	dir, err := run.shell(ctx, "umask 077; mktemp -d "+usbRoot+"XXXXXXXXXXXX")
	if err != nil || !usbHome.MatchString(dir) {
		t.Fatal("private temporary directory unavailable")
	}
	d := &usbLab{run: run, dir: dir, digest: digest}
	t.Cleanup(func() {
		if err := d.cleanup(); err != nil {
			t.Error(err)
			return
		}
		fmt.Println("USB core_removed=true directory_removed=true reverse_count=0")
	})
	mode, err := run.shell(ctx, "stat -c %a "+dir)
	if err != nil || mode != "700" {
		t.Fatal("device directory permissions")
	}
	dst := dir + "/" + usbCore
	if _, err := run(ctx, "push", file, dst); err != nil || !d.matches(ctx) {
		t.Fatal("device core digest or transfer")
	}
	if _, err := run.shell(ctx, "chmod 700 "+dst); err != nil {
		t.Fatal("device core permissions")
	}
	return func(child context.Context, ports [4]int) *exec.Cmd {
		bindings := ports[:]
		if delivery {
			if ports[2] != 0 || ports[3] != 0 {
				t.Fatal("unexpected delivery port")
			}
			bindings = ports[:2]
			run.clockBounds(t, "before")
			t.Cleanup(func() { run.clockBounds(t, "after") })
		}
		if err := d.reserve(child, bindings); err != nil {
			t.Fatal(err)
		}
		if !d.matches(child) {
			t.Fatal("device core changed")
		}
		fmt.Printf("USB android_arm64=true digest_verified=true reverse_count=%d\n", len(bindings))
		args := " -test.run=^TestObserverMobileReload$ -test.timeout=105s"
		if delivery {
			args = " -test.run=^TestObserverLabDelivery$ -test.timeout=195s"
		}
		line := "cd " + dir + " && export HOME=" + dir + " TMPDIR=" + dir + " && exec ./" + usbCore + args
		return exec.CommandContext(child, adb, "-t", id, "shell", "-T", line)
	}
}

// No device access. Simulate interrupted setup, foreign mappings and partial
// uploads to exercise the same cleanup code as the live fixture.
func TestMobileUSBGuards(t *testing.T) {
	for _, invalid := range [][]int{nil, {2000}, {2000, 3000, 4000}, {2000, 2000}, {2000, 80}, {2000, 65536}} {
		if (&usbLab{}).reserve(t.Context(), invalid) == nil {
			t.Fatal("accepted unexpected USB mapping")
		}
	}
	const header = "List of devices attached\n"
	const one = "sample device usb:1-1 transport_id:42"
	if id, err := uniqueUSB("sample", header+one); err != nil || id != "42" {
		t.Fatal("USB selection")
	}
	for _, line := range []string{"", one + "\n" + one, "sample offline transport_id:42", "elsewhere device transport_id:42", "sample device", "sample device transport_id:1a"} {
		if _, err := uniqueUSB("sample", header+line); err == nil {
			t.Fatal("accepted unverified transport")
		}
	}
	for _, path := range []string{usbRoot, usbRoot + "0123456789AB/..", usbRoot + "abcdefghijk;", usbRoot + "abcdefghijkl/x"} {
		if usbHome.MatchString(path) {
			t.Fatal("accepted invalid temporary directory")
		}
	}
	for _, test := range []struct {
		name              string
		ports             int
		failAt            int
		replaced, changed bool
	}{
		{"normal", 4, 0, false, false}, {"second reservation fails", 4, 2, false, false},
		{"changed reverse", 4, 0, true, false}, {"changed file", 4, 0, false, true},
		{"delivery", 2, 0, false, false}, {"delivery interrupted", 2, 2, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := &usbLab{dir: usbRoot + "abcdefghijkl", digest: strings.Repeat("a", 64)}
			file := d.dir + "/" + usbCore
			reserved := map[string]string{}
			attempts := 0
			removed := false
			d.run = func(_ context.Context, args ...string) (string, error) {
				switch {
				case args[0] == "reverse" && args[1] == "--no-rebind":
					attempts++
					if attempts == test.failAt {
						return "", errors.New("busy")
					}
					if args[2] != args[3] {
						t.Fatal("redirect")
					}
					reserved[args[2]] = args[3]
				case args[0] == "reverse" && args[1] == "--list":
					var result string
					for port, target := range reserved {
						result += "UsbFfs " + port + " " + target + "\n"
					}
					return strings.TrimSpace(result), nil
				case args[0] == "reverse" && args[1] == "--remove":
					if reserved[args[2]] != args[2] {
						t.Fatal("removing foreign mapping")
					}
					delete(reserved, args[2])
				case args[0] == "shell" && strings.HasSuffix(args[3], "sha256sum "+file):
					if test.changed {
						return strings.Repeat("b", 64) + "  " + file, nil
					}
					return d.digest + "  " + file, nil
				case args[0] == "shell" && args[3] == "rm -- "+file:
					if test.changed || removed {
						t.Fatal("removing unverified file")
					}
					removed = true
				case args[0] == "shell" && args[3] == "rmdir "+d.dir+" && test ! -e "+d.dir:
					if !removed {
						return "", errors.New("not empty")
					}
				default:
					t.Fatal("unexpected ADB command")
				}
				return "", nil
			}
			err := d.reserve(t.Context(), []int{26401, 26402, 26403, 26404}[:test.ports])
			if (err != nil) != (test.failAt != 0) || err == nil && len(reserved) != test.ports {
				t.Fatal("reservation outcome")
			}
			if test.replaced {
				reserved["tcp:26401"] = "tcp:26501"
			}
			err = d.cleanup()
			if (err != nil) != (test.changed || test.replaced) || removed == test.changed || len(reserved) != 0 && !test.replaced || test.replaced && len(reserved) != 1 {
				t.Fatal("cleanup did not preserve ownership")
			}
		})
	}
}
