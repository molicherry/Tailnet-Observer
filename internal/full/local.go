package full

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// A fixed read-only LocalAPI on the installed core. No arbitrary URL,
// control writes, external HTTP fallback or local daemon response in errors.
func ReadLocalCore(ctx context.Context, request func(*http.Request) (*http.Response, error), kind string) ([]byte, error) {
	return readLocalCore(ctx, request, kind, false)
}

func readLocalCore(ctx context.Context, request func(*http.Request) (*http.Response, error), kind string, network bool) ([]byte, error) {
	if ctx.Err() != nil || request == nil || kind != "status" && kind != "observer/full" {
		return nil, ErrCore
	}
	addr := "http://local-tailscaled.sock/localapi/v0/" + kind
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, ErrCore
	}
	if kind == "observer/full" {
		req.Header.Set(PassiveHeader, "1")
		req.Header.Set(protocol.RelaysHeader, "1")
		if network {
			req.Header.Set(NetworkHeader, NetworkFormat)
		}
	}
	res, err := request(req)
	if err != nil || res == nil || res.Body == nil {
		return nil, ErrCore
	}
	data, readErr := io.ReadAll(io.LimitReader(res.Body, protocol.MaxUncompressedBatchBytes+1))
	if res.Body.Close() != nil || readErr != nil || res.StatusCode != http.StatusOK || res.Request == nil || res.Request.URL == nil ||
		res.Request.URL.String() != addr || len(data) > protocol.MaxUncompressedBatchBytes || ctx.Err() != nil {
		clear(data)
		return nil, ErrCore
	}
	return data, nil
}

func ReadLocalFrame(ctx context.Context, request func(*http.Request) (*http.Response, error), node, platform string) (Frame, error) {
	data, err := ReadLocalCore(ctx, request, "observer/full")
	if err != nil {
		return Frame{}, err
	}
	defer clear(data)
	var f Frame
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || !f.ValidOn(node, platform) {
		return Frame{}, ErrCore
	}
	return f, nil
}
