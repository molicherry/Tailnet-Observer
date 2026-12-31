//go:build (linux && (amd64 || arm64)) || windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var errLocal = errors.New("the expected local daemon or its read-only API is unavailable")

// RoundTrip never follows a redirect. The dial target is always the verified
// service process over the platform's fixed private endpoint. No environment proxies.
func readLocal(ctx context.Context, rt http.RoundTripper, path string, target any) error {
	switch path {
	case "status?peers=false", "prefs", "observer/full":
	default:
		return errLocal
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/"+path, nil)
	if err != nil {
		return errLocal
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return errLocal
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, protocol.MaxUncompressedBatchBytes+1))
	defer clear(data)
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != http.StatusOK ||
		len(data) > protocol.MaxUncompressedBatchBytes || ctx.Err() != nil || json.Unmarshal(data, target) != nil {
		return errLocal
	}
	return nil
}
