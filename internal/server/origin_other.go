//go:build !linux

package server

import (
	"context"
	"net"
)

func listenOrigin(context.Context, OriginEndpoint) (net.Listener, error) { return nil, ErrOrigin }
