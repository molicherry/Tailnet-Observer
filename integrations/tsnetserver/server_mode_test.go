package main

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

func TestServerModeStatus(t *testing.T) {
	for _, tc := range []struct {
		selection modeSelection
		host      string
		dedicated string
		want      string
	}{
		{modeSelection{active: modeStandalone}, "not-paired", "not-paired", "selected=none pending=none failed=none host=not-paired standalone=not-paired"},
		{modeSelection{active: modeStandalone}, "not-paired", "configured", "selected=standalone pending=none failed=none host=not-paired standalone=configured"},
		{modeSelection{active: modeHost, pending: modeStandalone}, "configured", "configured", "selected=host pending=standalone failed=none host=configured standalone=configured"},
		{modeSelection{active: modeStandalone, failed: modeHost}, "invalid", "configured", "selected=standalone pending=none failed=host host=invalid standalone=configured"},
	} {
		if got := tc.selection.status(tc.host, tc.dedicated); got != tc.want {
			t.Fatalf("status %q, want %q", got, tc.want)
		}
	}
}

func TestHostIdleIdentityGuard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		ln := idleListener{make(chan struct{})}
		checked := 0
		ep := privateEndpoint{check: func(ctx context.Context) error {
			checked++
			if checked == 1 {
				return ctx.Err()
			}
			return errIdentity
		}}
		err := ep.serve(ctx, ln, http.NotFoundHandler())
		if !errors.Is(err, errIdentity) || ctx.Err() != nil || checked != 2 {
			t.Fatalf("lost identity did not stop the idle listener: checks=%d, err=%v", checked, err)
		}
		select {
		case <-ln.closed:
		default:
			t.Fatal("host socket still listening after identity loss")
		}
	})
}

func TestServerModeArguments(t *testing.T) {
	for _, m := range []serverMode{modeAuto, modeStandalone, modeHost} {
		for _, extra := range [][]string{nil, {"--https", "example.invalid"}, {"--https", "example.invalid", "--ipv6"}} {
			args := append([]string{"--mode", string(m)}, extra...)
			got, opts, err := parseServerOptions(args)
			if err != nil || got != m || opts.ipv6 != (len(extra) > 2) || (opts.domain != "") != (len(extra) > 0) {
				t.Fatal("mode or TLS option lost")
			}
			if _, err := parseFieldOptions(args); err == nil {
				t.Fatal("server-only option accepted by an agent")
			}
		}
	}
	if m, _, e := parseServerOptions(nil); m != modeAuto || e != nil {
		t.Fatal("fresh installation must prefer host")
	}
	for _, args := range [][]string{{"--mode"}, {"--mode", ""}, {"--mode", "HOST"}, {"--mode", "other"}, {"--mode", "../host"}, {"--mode", "host", "--mode", "standalone"}, {"--mode", "host", "--ipv6"}, {"--mode", "host", "--origins"}} {
		if _, _, err := parseServerOptions(args); err == nil {
			t.Fatal("accepted invalid mode arguments")
		}
	}
}

func TestServerSelectionStrict(t *testing.T) {
	for _, s := range []modeSelection{{active: modeStandalone}, {active: modeHost, pending: modeStandalone}, {active: modeStandalone, failed: modeHost}} {
		actual, e := decodeSelection(s.encode())
		if e != nil || s != actual {
			t.Fatal("selection did not round trip")
		}
		for _, bad := range []string{s.encode() + "\n", s.encode() + "v1 host  \n", s.encode() + "extra", "v1 host host \n", "v1 host standalone standalone\n", "v1 ..  \n", "v1 auto  \n", ""} {
			if _, e := decodeSelection(bad); e == nil {
				t.Fatal("corrupt selector accepted")
			}
		}
	}
}

func TestServerSwitchBothDirections(t *testing.T) {
	for _, s := range []modeSelection{{active: modeHost, pending: modeStandalone}, {active: modeStandalone, pending: modeHost}} {
		if _, e := s.request(s.pending); e == nil {
			t.Fatal("overwrote pending action")
		}
		fresh := modeSelection{active: s.active, failed: s.pending}
		if _, e := fresh.request(s.active); e == nil {
			t.Fatal("same-identity switch")
		}
		if selected, e := fresh.request(s.pending); e != nil || selected != s {
			t.Fatal("could not explicitly retry")
		}
		for _, failure := range []string{"", "target", "both", "runtime", "prepare", "commit", "cancel"} {
			t.Run(string(s.pending)+"/"+failure, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				persisted := s
				var starts []serverMode
				releases, warnings := 0, 0
				fault := errors.New("startup fault")
				err := startSelected(ctx, s, func(state modeSelection) error {
					if failure == "prepare" || failure == "commit" && state.active == s.pending {
						return fault
					}
					persisted = state
					return nil
				}, func() error { releases++; return nil }, func(m serverMode, ready func() error) error {
					starts = append(starts, m)
					if persisted != fresh {
						t.Fatal("unclean exit could replay a request")
					}
					if failure == "both" || failure == "target" && m == s.pending {
						return fault
					}
					if failure == "cancel" {
						cancel()
					}
					if err := ready(); err != nil {
						return err
					}
					if failure == "runtime" {
						return fault
					}
					return nil
				}, func(m serverMode) {
					if m != s.pending {
						t.Fatal("reported wrong mode")
					}
					warnings++
				})
				want := fresh
				attempts := []serverMode{s.pending}
				switch failure {
				case "", "runtime":
					want = modeSelection{active: s.pending}
				case "prepare":
					want = s
					attempts = nil
				case "target", "both":
					attempts = append(attempts, s.active)
				}
				if !reflect.DeepEqual(starts, attempts) || persisted != want || (err == nil) != (failure == "" || failure == "target") ||
					(warnings == 1) != (len(attempts) == 2) || (releases == 1) != (failure == "" || failure == "runtime" || failure == "target") {
					t.Fatalf("starts=%v final=%v released=%d failures=%d err=%v", starts, persisted, releases, warnings, err)
				}
			})
		}
	}
}

func TestServerNoSilentFallback(t *testing.T) {
	for _, s := range []modeSelection{{active: modeHost}, {active: modeStandalone}, {active: modeHost, failed: modeStandalone}} {
		n := 0
		err := startSelected(t.Context(), s, func(modeSelection) error { t.Fatal("ordinary startup changed identity"); return nil },
			func() error { return nil }, func(m serverMode, _ func() error) error {
				n++
				if m != s.active {
					t.Fatal("unexpected mode")
				}
				return errHost
			}, func(serverMode) { t.Fatal("unrequested fallback") })
		if !errors.Is(err, errHost) || n != 1 {
			t.Fatal("unexpected retry")
		}
	}
}
