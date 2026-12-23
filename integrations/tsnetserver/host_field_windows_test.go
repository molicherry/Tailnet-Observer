//go:build integration && observer_host_field && ts_omit_logtail

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

// Only the verified, single test target is dialled. The field transcript and
// derived test credentials stay in memory. No actual peer list is collected.
func TestHostFieldWindows(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 85*time.Second)
	defer cancel()
	if checkEnvironment() != nil {
		t.Fatal("unexpected environment")
	}
	host, id, ok := strings.Cut(os.Getenv("OBSERVER_HOST_FIELD_TARGET"), "|")
	dst, err := netip.ParseAddr(host)
	if !ok || err != nil || !dst.Is4() || !validFieldIP(dst) || !ingest.ValidID(id) {
		t.Fatal("missing confirmed field host")
	}
	lc := &local.Client{UseSocketOnly: true}
	src, err := installedNode(ctx, lc, false)
	if err != nil || src.id == id || src.ip == dst {
		t.Fatal("local Tailscale identity or interface unavailable")
	}
	ap := netip.AddrPortFrom(dst, fieldPort)
	dial := pinnedDialer{self: verifier{client: lc, ns: protocol.NamespaceBinding{ServerNodeID: src.id, TailnetID: src.tailnet, Channel: protocol.TransportModeSchemeATailnetHTTP}, serverIP: src.ip},
		target: ap, wantID: id, open: openPinned}
	var conn net.Conn
	for attempt := 0; attempt < 24; attempt++ {
		conn, err = dial.DialContext(ctx, "tcp4", ap.String())
		if err == nil {
			break
		}
		if errors.Is(err, sdk.ErrPeerVerificationFailed) || errors.Is(err, errPinnedRoute) {
			t.Fatal("server identity or route rejected")
		}
		select {
		case <-ctx.Done():
			t.Fatal("field connection timeout")
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		t.Fatal("test listener unavailable")
	}
	defer func() {
		if conn.Close() != nil {
			t.Error("closing field connection")
		}
	}()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		t.Fatal("field deadline")
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, maxFieldLine), maxFieldLine)
	write := func(line string) bool { _, e := fmt.Fprintln(conn, line); return e == nil }
	read := func(line string) bool { return sc.Scan() && sc.Text() == line }
	req, finish, e := servicePairing.start(src, "")
	if e != nil || !write(req) || !read("Paste this full response line on Windows") || !sc.Scan() {
		t.Fatal("host pairing response unavailable")
	}
	p, err := finishServicePair(sc.Text(), finish)
	if err != nil || p.src != src || p.dst.id != id || p.dst.ip != dst || !read("Paste the Windows save receipt (TOP1OK.)") {
		t.Fatal("host pairing not verified")
	}
	policy, err := livePolicy(lc, p.ns, src.ip, dst)
	if err != nil || policy.VerifyTailnetPeer(ctx, dst, id) != nil {
		t.Fatal("paired peer not verified")
	}
	if !write("TOP1OK."+serviceProof(p, "client")) || !read("HOST-READY") {
		t.Fatal("host not ready after private receipt")
	}
	t.Log("paired host verified on existing interface")
	checkFieldWeb(t, ctx, policy)
	node, e := lite.ParseStatus([]byte(fmt.Sprintf(`{"BackendState":"Running","Self":{"ID":%q,"TailscaleIPs":[%q],"HostName":"synthetic"}}`, src.id, src.ip.String())), src.tailnet)
	if e != nil {
		t.Fatal("synthetic snapshot unavailable")
	}
	restart := func(ctx context.Context) error {
		if ctx.Err() != nil || !write("RESTART") || !read("HOST-RESTORED") {
			return errHost
		}
		return nil
	}
	if err := checkSnapshot(ctx, policy, p.ns, p.agentID, p.writer, p.reader, restart, node); err != nil {
		t.Fatal(err)
	}
	t.Log("upload, reader isolation, replay, restart and persisted snapshot verified")
	if !write("ROLLBACK") || !read("HOST-RECOVERED") {
		t.Fatal("unconfirmed recovery")
	}
	items, ok := readCheckNodes(ctx, policy, p.reader, http.StatusOK)
	if !ok || len(items) != 1 || items[0].AgentID != p.agentID || items[0].Snapshot == nil || items[0].NodeID != src.id {
		t.Fatal("recovered host data missing")
	}
	checkFieldWeb(t, ctx, policy)
	if !write("FINISH") || !read("DONE") {
		t.Fatal("cleanup not acknowledged")
	}
	t.Log("recovered reader, dashboard and listener shutdown verified")
}

func checkFieldWeb(t *testing.T, ctx context.Context, policy sdk.DialPolicyConfig) {
	t.Helper()
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		t.Fatal("pinned dashboard client")
	}
	defer client.CloseIdleConnections()
	for _, path := range []string{"/", "/api/web/v1/topology"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, client.BaseURL.JoinPath(path).String(), nil)
		if err != nil {
			t.Fatal("dashboard request")
		}
		req.Header.Set("X-Observer-Web", "1")
		res, err := client.HTTPClient.Do(req)
		if err != nil {
			t.Fatal("dashboard unavailable")
		}
		body, e := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if res.Body.Close() != nil || e != nil || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("dashboard safety headers")
		}
		if path == "/" {
			if res.StatusCode != 200 || !bytes.Contains(body, []byte("<title>Tailnet Observer</title>")) {
				t.Fatal("dashboard missing")
			}
		} else if res.StatusCode != 401 || strings.TrimSpace(string(body)) != "login required" {
			t.Fatal("unauthenticated topology access")
		}
	}
}
