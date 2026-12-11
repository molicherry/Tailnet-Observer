// Command g01probe is a Phase 0 verification harness for gate G01.
//
// It joins a real Tailnet with tsnet, obtains the patched magicsock.Conn via
// (*tsnet.Server).Sys().MagicSock.Get(), subscribes to path-change events,
// drives real peer traffic, and reports per-peer / per-path byte deltas.
//
// This is a verification tool, not product code. Upstream marks Server.Sys()
// explicitly as an unstable internal API ("This is not a stable API, nor are
// the APIs of the returned subsystems"). The future pkg/sdk must NOT rely on
// tsnet internals; it needs a formal injected Conn / observer interface, as
// recorded in REPORT.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"tailscale.com/tsnet"
	"tailscale.com/types/key"
	"tailscale.com/wgengine/magicsock"
)

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() error {
	hostname := flag.String("hostname", "g01-probe", "tsnet hostname to register")
	stateDir := flag.String("state-dir", "", "tsnet state directory (default: temporary directory removed on exit)")
	targetsFlag := flag.String("targets", "", "comma separated host:port peers to dial after join")
	attempts := flag.Int("attempts", 3, "dial attempts per target")
	settle := flag.Duration("settle", 700*time.Millisecond, "wait after traffic before snapshot")
	verbose := flag.Bool("verbose", false, "emit tsnet internal logs")
	timeout := flag.Duration("timeout", 90*time.Second, "overall join timeout")
	flag.Parse()

	keyStr := os.Getenv("TS_AUTHKEY")
	if keyStr == "" {
		fmt.Fprintln(os.Stderr, "TS_AUTHKEY is not set")
		return errors.New("TS_AUTHKEY is not set")
	}

	if *verbose {
		log.SetFlags(log.Ltime | log.Lmicroseconds)
	}

	var dir string
	if *stateDir == "" {
		tmpDir, err := os.MkdirTemp("", "g01-probe-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "create temp state dir: %v\n", err)
			return err
		}
		dir = tmpDir
		defer func() {
			if err := os.RemoveAll(dir); err != nil && *verbose {
				log.Printf("cleanup temp state dir %s: %v", dir, err)
			}
		}()
	} else {
		dir = filepath.Clean(*stateDir)
	}

	// Host dials must use the system resolver and routing table. Left unset,
	// tsnet builds a netns dialer bound to a concrete interface, which bypasses
	// TUN policy routing in a FakeIP environment and stalls in NeedsLogin with
	// no controlplane error at all.
	dialer := &net.Dialer{Timeout: 20 * time.Second}

	s := &tsnet.Server{
		Hostname:   *hostname,
		Dir:        dir,
		AuthKey:    keyStr,
		Ephemeral:  true,
		SystemDial: dialer.DialContext,
	}
	if *verbose {
		s.Logf = log.Printf
	} else {
		s.Logf = func(string, ...any) {}
	}
	defer func() {
		if err := s.Close(); err != nil && *verbose {
			log.Printf("tsnet close: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	t0 := time.Now()
	st, err := s.Up(ctx)
	if err != nil {
		fmt.Printf("RESULT up=FAIL err=%v elapsed=%s\n", err, time.Since(t0).Round(time.Millisecond))
		return err
	}
	fmt.Printf("RESULT up=OK elapsed=%s backend=%v peers=%d\n",
		time.Since(t0).Round(time.Millisecond), st.BackendState, len(st.Peer))

	sys := s.Sys()
	if sys == nil {
		fmt.Printf("RESULT magicsock=FAIL reason=tsd-system-nil\n")
		return errors.New("tsd system is nil")
	}
	conn := sys.MagicSock.Get()
	if conn == nil {
		fmt.Printf("RESULT magicsock=FAIL reason=conn-nil\n")
		return errors.New("magicsock conn is nil")
	}
	fmt.Printf("RESULT magicsock=OK\n")

	sub, err := conn.SubscribeObserverPathEvents(64)
	if err != nil {
		fmt.Printf("RESULT events=FAIL err=%v\n", err)
		return err
	}
	var (
		evMu     sync.Mutex
		events   []magicsock.ObserverPathEvent
		evDone   = make(chan struct{})
		evClosed sync.Once
	)
	closeSub := func() {
		evClosed.Do(func() {
			sub.Close()
			<-evDone
		})
	}
	go func() {
		defer close(evDone)
		for ev := range sub.Events() {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		}
	}()
	defer closeSub()

	before := snapshotByKey(conn.SnapshotObserverPeerTraffic())
	fmt.Printf("SNAPSHOT phase=before peers=%d\n", len(before))

	if *targetsFlag != "" {
		for _, tgt := range strings.Split(*targetsFlag, ",") {
			tgt = strings.TrimSpace(tgt)
			if tgt == "" {
				continue
			}
			okCount := 0
			for i := 0; i < *attempts; i++ {
				cctx, ccancel := context.WithTimeout(ctx, 8*time.Second)
				// Named differently from the magicsock conn above on purpose:
				// shadowing it with a net.Conn reads as a bug on inspection.
				tconn, derr := s.Dial(cctx, "tcp", tgt)
				ccancel()
				if derr != nil {
					fmt.Printf("DIAL target=%s attempt=%d result=FAIL err=%v\n", tgt, i+1, derr)
					continue
				}
				if cerr := tconn.Close(); cerr != nil && *verbose {
					log.Printf("close target %s: %v", tgt, cerr)
				}
				okCount++
			}
			fmt.Printf("DIAL target=%s ok=%d/%d\n", tgt, okCount, *attempts)
		}
	}

	time.Sleep(*settle)

	afterSnap := conn.SnapshotObserverPeerTraffic()
	closeSub()
	fmt.Printf("SNAPSHOT phase=after peers=%d\n", len(afterSnap))

	evMu.Lock()
	evCopy := make([]magicsock.ObserverPathEvent, len(events))
	copy(evCopy, events)
	evMu.Unlock()

	fmt.Printf("EVENTS count=%d dropped=%d\n", len(evCopy), sub.Dropped())
	for _, ev := range evCopy {
		fmt.Printf("PATH_EVENT addr=%s prev=%s next=%s prev_vni=%d next_vni=%d\n",
			ev.NodeAddr, ev.PreviousKind, ev.CurrentKind, ev.PreviousVNI, ev.CurrentVNI)
	}

	sort.Slice(afterSnap, func(i, j int) bool {
		ai, aj := afterSnap[i].NodeAddr.String(), afterSnap[j].NodeAddr.String()
		if ai != aj {
			return ai < aj
		}
		return afterSnap[i].NodeKey.String() < afterSnap[j].NodeKey.String()
	})

	for _, a := range afterSnap {
		b := before[a.NodeKey]
		fmt.Printf("TRAFFIC addr=%s path=%s tx4=%d rx4=%d tx6=%d rx6=%d prtx4=%d prrx4=%d prtx6=%d prrx6=%d derp_tx=%d derp_rx=%d derp_region=%d\n",
			a.NodeAddr, a.ActivePath,
			subDelta(a.TxBytesDirectIPv4, b.TxBytesDirectIPv4),
			subDelta(a.RxBytesDirectIPv4, b.RxBytesDirectIPv4),
			subDelta(a.TxBytesDirectIPv6, b.TxBytesDirectIPv6),
			subDelta(a.RxBytesDirectIPv6, b.RxBytesDirectIPv6),
			subDelta(a.TxBytesPeerRelayIPv4, b.TxBytesPeerRelayIPv4),
			subDelta(a.RxBytesPeerRelayIPv4, b.RxBytesPeerRelayIPv4),
			subDelta(a.TxBytesPeerRelayIPv6, b.TxBytesPeerRelayIPv6),
			subDelta(a.RxBytesPeerRelayIPv6, b.RxBytesPeerRelayIPv6),
			subDelta(a.TxBytesDERP, b.TxBytesDERP),
			subDelta(a.RxBytesDERP, b.RxBytesDERP),
			a.LastDERPRegion,
		)
	}
	return nil
}

func snapshotByKey(snap []magicsock.ObserverPeerTraffic) map[key.NodePublic]magicsock.ObserverPeerTraffic {
	m := make(map[key.NodePublic]magicsock.ObserverPeerTraffic, len(snap))
	for _, p := range snap {
		m[p.NodeKey] = p
	}
	return m
}

func subDelta(after, before uint64) uint64 {
	if after < before {
		return 0
	}
	return after - before
}
