package derpservice

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
)

// A probe exercises two application identities on one authorized source.
// It is not evidence of a route change or a two-site performance gain.
type ProbeResult = relayprobe.Result

func (e *Endpoint) Probe(ctx context.Context, target netip.AddrPort) (ProbeResult, error) {
	return ProbePair(ctx, func(ctx context.Context) (net.Conn, error) {
		return e.connect(ctx, target, "")
	})
}

// ProbePair is also used by field tests with platform-specific pinned dialers.
// Only fresh random payloads are sent. No input bytes are accepted.
func ProbePair(parent context.Context, dial func(context.Context) (net.Conn, error)) (out ProbeResult, err error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	pair, n, err := relayprobe.Open(ctx, dial)
	if err != nil {
		return ProbeResult{Sessions: n}, err
	}
	defer func() { err = errors.Join(err, pair.Close()) }()
	return pair.Round(ctx)
}
