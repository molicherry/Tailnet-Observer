//go:build !linux

package derpipc

import (
	"context"
	"net"
)

func Call(context.Context, string, any, any) error   { return ErrDenied }
func dial(context.Context, string) (net.Conn, error) { return nil, ErrDenied }
func listen(string, uint32, func(context.Context, net.Conn) error) (net.Listener, func(context.Context, net.Conn) error, error) {
	return nil, nil, ErrDenied
}
func Listen(string, uint32, Handler) (net.Listener, func(context.Context, net.Conn) error, error) {
	return nil, nil, ErrDenied
}
