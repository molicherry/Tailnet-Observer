//go:build e2e && windows && ts_omit_logtail

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

// This attended check has no generic shell, authentication key or arbitrary URL inputs.
// The controller pins both nodes before startup and exchanges only digests of public IDs.
var liveDocker = flag.String("live-docker", "", "verified temporary container identity digest")
var liveReader = flag.String("live-reader", "", "verified installed reader identity digest")
var liveWitness = flag.String("live-witness", "", "new file for the confirmed public writer ID digest")
var dockerHash = regexp.MustCompile("^[a-f0-9]{64}$")

func dockerNodeHash(n, id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("observer-full-e2e/v1\n"+n+"\n"+id)))
}

func TestDockerFullRecovery(t *testing.T) {
	if !dockerHash.MatchString(*liveDocker) || !dockerHash.MatchString(*liveReader) || *liveReader == *liveDocker || !filepath.IsAbs(*liveWitness) || checkEnvironment() != nil {
		t.Fatal("explicit temporary test inputs required")
	}
	for _, p := range []string{*liveWitness, *liveWitness + ".listener"} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expected fresh test paths")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Minute)
	defer cancel()
	installed := new(local.Client)
	src, err := installedNode(ctx, installed, false)
	if err != nil || dockerNodeHash(src.tailnet, src.id) != *liveReader {
		t.Fatal("local reader changed")
	}
	dir, err := liveDir()
	if err != nil {
		t.Fatal("private working directory unavailable")
	}
	defer func() {
		for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
			if err := os.Remove(filepath.Join(dir, "collectors.sqlite"+suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Error("grant database cleanup incomplete")
			}
		}
		if clearSession(dir) != nil {
			t.Error("temporary directory cleanup incomplete")
		} else {
			fmt.Println("DISPOSED LOCAL TEST DATABASES")
		}
	}()
	s := &tsnet.Server{Dir: dir, Store: new(mem.Store), Hostname: "observer-full-check", Ephemeral: true, ControlURL: ipn.DefaultControlURL, Logf: discardLog, UserLogf: discardLog, SystemDial: (&net.Dialer{Timeout: 20 * time.Second}).DialContext}
	lc, err := s.LocalClient()
	if err != nil {
		t.Fatal("cannot start ephemeral node")
	}
	defer func() {
		off, stop := context.WithTimeout(context.Background(), 12*time.Second)
		defer stop()
		if lc.Logout(off) != nil {
			t.Error("temporary logout not acknowledged")
		} else {
			fmt.Println("EPHEMERAL LOGOUT ACKNOWLEDGED")
		}
		if s.Close() != nil {
			t.Error("ephemeral node shutdown failed")
		}
	}()
	wait, stop := context.WithTimeout(ctx, 8*time.Minute)
	defer stop()
	if err := awaitApprovalWith(wait, lc, func(link string) error {
		if err := openApproval(link); err != nil {
			return err
		}
		fmt.Println("BROWSER OPENED FOR TEMPORARY OBSERVER-FULL-CHECK")
		return nil
	}); err != nil {
		t.Fatal("temporary official login incomplete", err)
	}
	st, err := s.Up(wait)
	if err != nil {
		t.Fatal("ephemeral node did not start")
	}
	dst, err := liveIdentity(st, false)
	if err != nil || src.id == dst.id || src.tailnet != dst.tailnet || src.ip == dst.ip || dockerNodeHash(dst.tailnet, dst.id) == *liveDocker {
		t.Fatal("test identities cannot be confirmed")
	}
	stop()
	ns := protocol.NamespaceBinding{ServerNodeID: dst.id, TailnetID: src.tailnet, LocalNodeID: src.id, InstanceID: rand.Text(), ServerURL: "http://" + dst.ip.String() + ":8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	policy, err := livePolicy(installed, ns, src.ip, dst.ip)
	if err != nil {
		t.Fatal("no pinned reader")
	}
	v := &verifier{client: lc, ns: ns, serverIP: dst.ip}
	onlyTest := func(c context.Context, remote string) (string, error) {
		id, err := v.whoIs(c, remote)
		if err != nil || id != src.id && dockerNodeHash(dst.tailnet, id) != *liveDocker {
			return "", errIdentity
		}
		return id, nil
	}
	reader := rand.Text() + rand.Text()
	cfg := server.PrivateConfig{Namespace: ns, AgentID: rand.Text(), ReaderNodeID: src.id, WhoIs: onlyTest, ServerIP: dst.ip.String(), AgentDigest: sha256.Sum256([]byte(rand.Text() + rand.Text())), ReaderDigest: sha256.Sum256([]byte(reader))}
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(dir, "collectors.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal("temporary grants unavailable")
	}
	defer func() {
		if access.Close() != nil {
			t.Error("grant close failed")
		}
	}()
	cfg.Collectors = access
	session := &liveSession{ts: s, path: filepath.Join(dir, "snapshot.sqlite"), grant: cfg, ip: dst.ip}
	if session.start(ctx) != nil {
		t.Fatal("cannot start temporary private API")
	}
	defer func() {
		if session.close() != nil {
			t.Error("private API shutdown failed")
		}
	}()
	cred := liteCredential{Namespace: ns, AgentID: cfg.AgentID, LocalIP: src.ip, ServerIP: dst.ip, Role: "reader", Token: reader}
	ready, done := context.WithTimeout(ctx, 65*time.Second)
	defer done()
	for {
		if _, err := readRoster(ready, policy, cred); err == nil {
			break
		}
		select {
		case <-ready.Done():
			t.Fatal("private reader preflight failed")
		case <-time.After(time.Second):
		}
	}
	done()
	if err := writeFullListener(*liveWitness+".listener", dockerNodeHash(dst.tailnet, dst.id)); err != nil {
		t.Fatal("cannot record temporary receiver digest")
	}
	defer func() {
		if err := os.Remove(*liveWitness + ".listener"); err != nil {
			t.Error("temporary digest cleanup failed")
		}
	}()
	fmt.Println("VERIFIED TEMPORARY LISTENER")
	var approved storage.CollectorGrant
	defer func() {
		if approved.AgentID == "" {
			return
		}
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if access.Decide(c, approved.AgentID, "revoke", time.Now()) != nil {
			t.Error("temporary grant revocation failed")
			return
		}
		roster, err := readRoster(c, policy, cred)
		if err != nil || len(roster.Sources) != 1 {
			t.Error("revocation not confirmed by reader")
			return
		}
		fmt.Println("REVOKED TEMPORARY GRANT AND VERIFIED ROSTER")
	}()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for approved.AgentID == "" {
		select {
		case <-ctx.Done():
			t.Fatal("temporary grant timeout")
		case <-tick.C:
		}
		grants, err := access.List(ctx, time.Now(), false)
		if err != nil || len(grants) > 1 {
			t.Fatal("unexpected grant roster")
		}
		if len(grants) == 0 {
			continue
		}
		g := grants[0]
		if g.State != "pending" || !ingest.FullCollector(g.AgentID) || dockerNodeHash(src.tailnet, g.NodeID) != *liveDocker {
			t.Fatal("unexpected requesting identity")
		}
		stat, err := os.Lstat(*liveWitness)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !stat.Mode().IsRegular() || stat.Size() != 64 {
			t.Fatal("invalid approval evidence")
		}
		data, err := os.ReadFile(*liveWitness)
		if err != nil || string(data) != fmt.Sprintf("%x", sha256.Sum256([]byte(g.AgentID))) {
			t.Fatal("full collector ID did not match")
		}
		if err := access.Decide(ctx, g.AgentID, "approve", time.Now()); err != nil {
			t.Fatal("temporary approval not committed")
		}
		approved = g
		fmt.Println("VERIFIED FULL REQUEST AND APPROVED TEMPORARY GRANT")
	}
	// Wait for the real writer, not a synthetic substitute. Three committed
	// frames establish the first two intervals before disturbing the receiver.
	sample := func() []fullFieldReceipt {
		q, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		data, err := readFieldLedger(q, session.path, approved.AgentID)
		if err != nil {
			t.Fatal("cannot verify receipt ledger")
		}
		if err := checkFieldLedger(data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	waitFor := func(limit time.Duration, ready func([]fullFieldReceipt) bool) []fullFieldReceipt {
		t.Helper()
		deadline, stop := context.WithTimeout(ctx, limit)
		defer stop()
		for {
			data := sample()
			if ready(data) {
				return data
			}
			select {
			case <-deadline.Done():
				t.Fatalf("receipt condition not met, committed=%d", len(data))
			case <-tick.C:
			}
		}
	}
	inspect := func(ledger []fullFieldReceipt, phase string) {
		t.Helper()
		list, err := readRoster(ctx, policy, cred)
		if err != nil || len(list.Sources) != 2 {
			t.Fatal("invalid private source list")
		}
		wr := list.Sources[1]
		if wr.AgentID != approved.AgentID || wr.NodeID != approved.NodeID || wr.InstanceID != approved.InstanceID || wr.Mode != protocol.AgentModeFull || !wr.Registered || wr.SampledAt == nil {
			t.Fatal("unexpected collector scope")
		}
		sel, err := readerSource(ctx, policy, cred, wr.AgentID)
		if err != nil || !sel.full {
			t.Fatal("pinned Full read route missing")
		}
		for j, peer := range []string{dst.id, src.id} {
			var r server.LinkHistory
			if !readPinnedJSON(ctx, policy, reader, sel.prefix+"links/"+peer+"/history", 200, &r) || !expectedHistory(r, sel.ns, peer) || !validTraffic(r, true) {
				t.Fatal("invalid Full history or missing target")
			}
			stat := r.Traffic
			if stat == nil || stat.Resets != 0 || stat.Breaks != 0 || stat.EventGaps != 0 || r.Excluded != 0 {
				t.Fatal("traffic discontinuity or excluded sample")
			}
			var tx, rx, ptx, prx uint64
			for _, p := range stat.Paths {
				tx += uint64(p.TxBytes)
				rx += uint64(p.RxBytes)
				ptx += uint64(p.TxPackets)
				prx += uint64(p.RxPackets)
			}
			fmt.Printf("HISTORY phase=%s monitor=%t samples=%d intervals=%d covered_ms=%d tx_B=%d rx_B=%d tx_packets=%d rx_packets=%d events=%d\n", phase, j == 0, r.Samples, stat.Intervals, stat.CoveredMS, tx, rx, ptx, prx, len(stat.Events))
			if r.Samples < len(ledger) || stat.Intervals != r.Samples-1 || stat.CoveredMS <= 0 || tx == 0 || rx == 0 || ptx == 0 || prx == 0 {
				t.Errorf("incomplete %s history or bidirectional traffic for link %d", phase, j)
			}
		}
	}
	ping := func(phase string) {
		c, stop := context.WithTimeout(ctx, 6*time.Second)
		defer stop()
		ok := pingFullPeer(c, installed, src, approved.NodeID)
		fmt.Printf("TSMP phase=%s confirmed=%t\n", phase, ok)
		if !ok {
			t.Errorf("unconfirmed test peer during %s", phase)
		}
	}
	waitFor(4*time.Minute, func(r []fullFieldReceipt) bool { return len(r) > 0 })
	ping("baseline")
	before := waitFor(3*time.Minute, func(r []fullFieldReceipt) bool { return len(r) >= 3 })
	inspect(before, "baseline")
	if err := session.close(); err != nil {
		t.Fatal("receiver close failed")
	}
	offAt := time.Now()
	fmt.Printf("RECEIVER CLOSED committed=%d\n", len(before))
	// Keep the tsnet endpoint itself and the writer running. A probe does not
	// count as delivery or a substitute for passively observed traffic.
	for _, delay := range []time.Duration{10, 40, 70, 105} {
		select {
		case <-ctx.Done():
			t.Fatal("outage interrupted")
		case <-time.After(time.Until(offAt.Add(delay * time.Second))):
		}
		if delay < 105 {
			ping("outage")
		}
	}
	during := sample()
	if len(during) != len(before) {
		t.Fatal("commit count changed across stopped listener")
	}
	resumeAt := time.Now()
	if err := session.start(ctx); err != nil {
		t.Fatal("receiver reopen failed")
	}
	fmt.Printf("RECEIVER REOPENED stopped_ms=%d committed=%d\n", resumeAt.Sub(offAt).Milliseconds(), len(during))
	ping("restored")
	final := waitFor(6*time.Minute, func(r []fullFieldReceipt) bool {
		if len(r) <= len(before) {
			return false
		}
		last := r[len(r)-1]
		return last.captured > resumeAt.Add(35*time.Second).UnixNano() && last.received-last.captured <= int64(5*time.Second)
	})
	report, err := fieldBackfill(final, offAt, resumeAt)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("RECOVERY committed=%d offline=%d recovered=%d fresh=%d last_replay_ms=%d max_lag_ms=%d\n", len(final), report.offline, report.recovered, report.fresh, report.replay.Milliseconds(), report.lag.Milliseconds())
	inspect(final, "recovered")
	if current, err := installedNode(ctx, installed, false); err != nil || current != src {
		t.Fatal("installed reader identity changed")
	}
	fmt.Println("PRIVATE RECEIPTS AND BOTH HISTORIES CHECKED")
}

func writeFullListener(path, digest string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(digest)
	return errors.Join(err, f.Close())
}

func pingFullPeer(ctx context.Context, client *local.Client, reader liveNode, peerID string) bool {
	st, err := client.Status(ctx)
	if err != nil {
		return false
	}
	self, err := liveIdentity(st, false)
	if err != nil || self != reader || dockerNodeHash(self.tailnet, peerID) != *liveDocker {
		return false
	}
	var target netip.Addr
	for _, p := range st.Peer {
		if p == nil || string(p.ID) != peerID || p.Expired || !p.Online {
			continue
		}
		for _, addr := range p.TailscaleIPs {
			if addr.Is4() && validFieldIP(addr) {
				target = addr
			}
		}
	}
	if !target.IsValid() {
		return false
	}
	r, err := client.Ping(ctx, target, tailcfg.PingTSMP)
	return err == nil && r != nil && r.Err == "" && r.IP == target.String() && (r.NodeIP == "" || r.NodeIP == target.String())
}

// Reading the temporary database in read-only mode observes the actual commit
// order. The test never queries telemetry payloads, grants or credential data.
type fullFieldReceipt struct {
	first, last, events, captured, received, monotonic int64
	session, boot, source                              string
	gap, eventGap                                      bool
}

func readFieldLedger(ctx context.Context, path, agent string) (out []fullFieldReceipt, err error) {
	uri := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(path), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	rows, err := db.QueryContext(ctx, `SELECT b.first_sequence,b.sequence,f.event_count,f.captured_ns,b.received_ns,
        f.monotonic_ns,b.session_id,f.boot_id,f.core_source,f.gap_before,f.event_gap
        FROM batches AS b LEFT JOIN link_frames AS f USING(agent_id,session_id,sequence)
        WHERE b.agent_id=? ORDER BY f.id LIMIT 128`, agent)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var f fullFieldReceipt
		if err := rows.Scan(&f.first, &f.last, &f.events, &f.captured, &f.received, &f.monotonic, &f.session, &f.boot, &f.source, &f.gap, &f.eventGap); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if len(out) == 128 {
		return nil, errors.New("receipt limit reached")
	}
	return out, rows.Err()
}

func checkFieldLedger(data []fullFieldReceipt) error {
	var prev fullFieldReceipt
	for i, r := range data {
		if r.first != prev.last+1 || r.events < 0 || r.last-r.first+1 != max(1, r.events) || r.session == "" || r.boot == "" || r.source == "" {
			return fmt.Errorf("invalid sequence range or identity at receipt %d", i+1)
		}
		if i > 0 && (prev.boot != r.boot || prev.session != r.session || prev.source != r.source) {
			return fmt.Errorf("unexpected writer or core restart at receipt %d", i+1)
		}
		if r.gap || r.eventGap || r.captured <= prev.captured || r.received < prev.received || r.monotonic < 0 || i > 0 && r.monotonic <= prev.monotonic {
			return fmt.Errorf("discontinuous observations at receipt %d", i+1)
		}
		prev = r
	}
	return nil
}

type fieldReplay struct {
	offline, recovered, fresh int
	replay, lag               time.Duration
}

func fieldBackfill(data []fullFieldReceipt, down, up time.Time) (fieldReplay, error) {
	var s fieldReplay
	if err := checkFieldLedger(data); err != nil {
		return s, err
	}
	// Cross-host classification is inconclusive for skewed clocks. Demand
	// near-live pre/post frames and exclude the edges of the outage.
	const edge = 5 * time.Second
	if up.Sub(down) < 100*time.Second {
		return s, errors.New("insufficient disruption")
	}
	before := 0
	for _, r := range data {
		captured := time.Unix(0, r.captured)
		received := time.Unix(0, r.received)
		lag := received.Sub(captured)
		if lag < -edge {
			return s, errors.New("capture clock outside tolerance")
		}
		if !received.Before(down) && received.Before(up) {
			return s, errors.New("unexpected receipt while stopped")
		}
		if received.Before(down) && lag <= edge {
			before++
		}
		if captured.After(down.Add(edge)) && captured.Before(up.Add(-edge)) {
			s.offline++
			if !received.Before(up) {
				s.recovered++
				s.replay = max(s.replay, received.Sub(up))
				s.lag = max(s.lag, lag)
			}
		}
		if captured.After(up.Add(edge)) && lag <= edge {
			s.fresh++
		}
	}
	if before < 2 || s.fresh < 1 || s.offline < 2 || s.recovered != s.offline {
		return s, fmt.Errorf("unconfirmed backfill or clocks: baseline=%d outage=%d recovered=%d live=%d", before, s.offline, s.recovered, s.fresh)
	}
	return s, nil
}

func TestFullRecoveryLedger(t *testing.T) {
	down := time.Unix(100000, 0)
	up := down.Add(105 * time.Second)
	var data []fullFieldReceipt
	var seq int64
	for i, offset := range []int{-75, -45, -15, 15, 45, 75, 105, 135} {
		captured := down.Add(time.Duration(offset) * time.Second)
		received := captured.Add(time.Second)
		if offset > 0 && offset <= 105 {
			received = up.Add(time.Duration(i) * time.Second)
		}
		span := int64(1 + i%3)
		data = append(data, fullFieldReceipt{first: seq + 1, last: seq + span, events: span, captured: captured.UnixNano(), received: received.UnixNano(), monotonic: int64(i) * int64(30*time.Second), session: "fixture", boot: "run", source: "source"})
		seq += span
	}
	report, err := fieldBackfill(data, down, up)
	if err != nil || report.recovered != 3 || report.fresh != 1 || report.replay != 5*time.Second {
		t.Fatal("control rejected")
	}
	for _, mutate := range []func([]fullFieldReceipt){
		func(r []fullFieldReceipt) { r[3] = r[2] },
		func(r []fullFieldReceipt) { r[4].first++ },
		func(r []fullFieldReceipt) { r[4].events++ },
		func(r []fullFieldReceipt) { r[3].gap = true },
		func(r []fullFieldReceipt) { r[3].eventGap = true },
		func(r []fullFieldReceipt) { r[2].session = "other" },
		func(r []fullFieldReceipt) { r[3].source = "other" },
		func(r []fullFieldReceipt) { r[5].boot = "new" },
		func(r []fullFieldReceipt) { r[3].received = r[3].captured },
		func(r []fullFieldReceipt) { r[7].received += int64(8 * time.Second) },
		func(r []fullFieldReceipt) { r[0].received -= int64(10 * time.Second) },
		func(r []fullFieldReceipt) { r[6].monotonic = r[5].monotonic },
	} {
		broken := append([]fullFieldReceipt(nil), data...)
		mutate(broken)
		if _, err := fieldBackfill(broken, down, up); err == nil {
			t.Error("accepted invalid receipt history")
		}
	}
}
