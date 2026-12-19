// Package embedded binds the private Observer writer to one already-running
// Mihomo Tailscale outbound. It cannot construct or start a VPN.
package embedded

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

type Frame = full.Frame
type Change = full.Change
type DialCounts = full.DialCounts

const Revision = ingest.EmbeddedRevision

// Adapter is supplied by the owner. Status returns a disposable local
// response. Only the passive allowlist reaches persistence.
type Adapter interface {
	Verify(context.Context, string, netip.Addr, string) error
	Dial(context.Context, string, string) (net.Conn, error)
	Status(context.Context) ([]byte, error)
	Capture(context.Context) (Frame, error)
}

type Config struct {
	Server, ServerNodeID, ServerTailnetIP string
	Self, StateDir                        string
	Token                                 protocol.SecretString
}

type boundDialer struct {
	host Adapter
	g    ingest.EmbeddedGrant
}

func (d boundDialer) check(ctx context.Context, ip netip.Addr, id string) error {
	if ctx.Err() != nil || ip.String() != d.g.Address || id != d.g.Namespace.ServerNodeID ||
		d.host.Verify(ctx, d.g.Namespace.LocalNodeID, ip, id) != nil {
		return sdk.ErrPeerVerificationFailed
	}
	return nil
}

func (d boundDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	dst, err := netip.ParseAddrPort(addr)
	if err != nil || network != "tcp" || dst.Port() == 0 || dst.Addr().String() != d.g.Address {
		return nil, sdk.ErrPeerVerificationFailed
	}
	conn, err := d.host.Dial(ctx, "tcp", addr)
	if err != nil || conn == nil {
		if conn != nil && conn.Close() != nil {
			return nil, errors.New("failed to close outbound")
		}
		return nil, errors.New("embedded private connection unavailable")
	}
	if conn.RemoteAddr() == nil || conn.RemoteAddr().String() != addr || d.check(ctx, dst.Addr(), d.g.Namespace.ServerNodeID) != nil {
		if conn.Close() != nil {
			return nil, errors.New("rejected outbound failed to close")
		}
		return nil, sdk.ErrPeerVerificationFailed
	}
	return conn, nil
}

func privatePolicy(host Adapter, g ingest.EmbeddedGrant) sdk.DialPolicyConfig {
	// The preflight does not carry bearer credentials.
	g.Bearer.Clear()
	d := boundDialer{host: host, g: g}
	ns := g.Namespace
	base := sdk.DialPolicyConfig{TransportMode: ns.Channel, ServerBaseURL: ns.ServerURL, ServerTailnetIP: g.Address, ExpectedServerNodeID: ns.ServerNodeID,
		AllowTailnetHTTP: ns.Channel == protocol.TransportModeSchemeATailnetHTTP, TailnetDialer: d, VerifyTailnetPeer: d.check, Timeout: 10 * time.Second}
	return withChallenge(base, g)
}

func withChallenge(base sdk.DialPolicyConfig, g ingest.EmbeddedGrant) sdk.DialPolicyConfig {
	policy := base
	policy.VerifyTailnetPeer = func(ctx context.Context, ip netip.Addr, id string) error {
		if g.Address != ip.String() || g.Namespace.ServerNodeID != id || base.VerifyTailnetPeer == nil || base.VerifyTailnetPeer(ctx, ip, id) != nil ||
			!verify(ctx, base, g.Namespace) {
			return sdk.ErrPeerVerificationFailed
		}
		return base.VerifyTailnetPeer(ctx, ip, id)
	}
	return policy
}

func verify(ctx context.Context, base sdk.DialPolicyConfig, ns protocol.NamespaceBinding) bool {
	client, err := sdk.NewVerifiedHTTPClient(base)
	if err != nil {
		return false
	}
	defer client.CloseIdleConnections()
	var nonce [32]byte
	rand.Read(nonce[:])
	value := hex.EncodeToString(nonce[:])
	body, err := json.Marshal(map[string]string{"value": value})
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.BaseURL.JoinPath("api/v1/collectors/embedded/verify").String(), bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.HTTPClient.Do(req)
	if err != nil {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 513))
	if errors.Join(err, res.Body.Close()) != nil || len(raw) > 512 || res.StatusCode != http.StatusOK || ctx.Err() != nil {
		return false
	}
	expected := ingest.ProofForMode(ns, ns.LocalNodeID, value, protocol.AgentModeEmbedded)
	want, err := json.Marshal(map[string]string{"proof": expected})
	return err == nil && bytes.Equal(bytes.TrimSpace(raw), want)
}

var active sync.Map

// EvalSymlinks also restores the on-disk case of ordinary Windows paths.
// Compare each component by file identity before using the canonical name.
// A textual case match alone cannot authorize a redirect or another tree.
func sameWindowsDirectory(dir, real string) bool {
	if runtime.GOOS != "windows" || !strings.EqualFold(dir, real) {
		return false
	}
	for {
		a, err := os.Lstat(dir)
		if err != nil || a.Mode().Type() != os.ModeDir {
			return false
		}
		b, err := os.Lstat(real)
		if err != nil || b.Mode().Type() != os.ModeDir || !os.SameFile(a, b) {
			return false
		}
		parent, canonical := filepath.Dir(dir), filepath.Dir(real)
		if parent == dir || canonical == real {
			return parent == dir && canonical == real
		}
		dir, real = parent, canonical
	}
}

func queue(dir, agent string) (string, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !ingest.EmbeddedCollector(agent) {
		return "", ingest.ErrEmbeddedBinding
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || (real != dir && !sameWindowsDirectory(dir, real)) {
		return "", ingest.ErrEmbeddedBinding
	}
	root := filepath.Join(real, "observer-private")
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", ingest.ErrEmbeddedBinding
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return "", ingest.ErrEmbeddedBinding
	}
	path := filepath.Join(root, agent+".sqlite")
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		info, err := os.Lstat(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return "", ingest.ErrEmbeddedBinding
		}
	}
	return path, nil
}

// Run owns only its queue and HTTP clients. The original outbound owns its
// LocalAPI, network stack and shutdown. Never expose raw adapter errors.
func Run(ctx context.Context, c Config, a Adapter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil {
		return ingest.ErrEmbeddedBinding
	}
	g, err := ingest.BindEmbedded(c.Token, c.Server, c.ServerNodeID, c.ServerTailnetIP, c.Self)
	c.Token.Clear()
	if err != nil {
		return err
	}
	defer g.Bearer.Clear()
	if _, busy := active.LoadOrStore(g.Agent, struct{}{}); busy {
		return ingest.ErrEmbeddedBinding
	}
	defer active.Delete(g.Agent)
	path, err := queue(c.StateDir, g.Agent)
	if err != nil {
		return err
	}
	cfg := lite.ContinuousConfig{QueuePath: path, Namespace: g.Namespace, AgentID: g.Agent, Token: g.Bearer,
		Policy: privatePolicy(a, g), ReadCore: a.Capture, Collect: func(ctx context.Context) (protocol.NodeSnapshot, error) {
			raw, err := a.Status(ctx)
			defer clear(raw)
			if err != nil {
				return protocol.NodeSnapshot{}, ingest.ErrEmbeddedBinding
			}
			return lite.ParseStatus(raw, g.Namespace.TailnetID)
		}}
	return lite.RunContinuous(ctx, cfg)
}
