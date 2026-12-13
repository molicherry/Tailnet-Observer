//go:build !linux

package main

import (
	"context"
	"crypto/tls"
)

func fieldCertificate(ctx context.Context, domain string) (*tls.Config, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errFieldCertificate
}
