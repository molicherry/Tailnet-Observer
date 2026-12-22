// Package trialapi binds the Windows setup and recovery reads to the
// named pipe of a specific, independently authenticated service instance.
package trialapi

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"
)

const localWindowsPipe = `\\.\pipe\ProtectedPrefix\Administrators\Tailscale\tailscaled`

// Transport never falls back to network sockets or system proxy settings.
func Transport(owner windowsfull.Installation, denied error) *http.Transport {
	if denied == nil {
		denied = errors.New("Windows trial endpoint unavailable")
	}
	return &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if ctx.Err() != nil || owner == (windowsfull.Installation{}) || network != "tcp" || addr != "local-tailscaled.sock:80" {
				return nil, denied
			}
			// Match the pinned upstream identification level, then bind the
			// accepted handle to the service before emitting any HTTP bytes.
			conn, err := winio.DialPipeAccessImpLevel(ctx, localWindowsPipe, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
			if err != nil {
				return nil, denied
			}
			handle, ok := conn.(interface{ Fd() uintptr })
			if !ok || !owner.OwnsPipe(ctx, windows.Handle(handle.Fd())) {
				return nil, errors.Join(denied, conn.Close())
			}
			return conn, nil
		},
	}
}
