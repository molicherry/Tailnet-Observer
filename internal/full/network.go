package full

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Only clients explicitly reading their own local environment request this
// projection. Neither Frame nor the reporting protocol has a network field.
const (
	NetworkHeader   = "X-Observer-Network"
	NetworkFormat   = "cached-1"
	NetworkLifetime = 15 * time.Minute
)

type CachedNetwork struct {
	At       time.Time `json:"at"`
	UDP4     string    `json:"udp4"`
	UDP6     string    `json:"udp6"`
	Regions4 int       `json:"regions4"`
	Regions6 int       `json:"regions6"`
	Mapping  string    `json:"mapping"`
	UPnP     string    `json:"upnp"`
	PMP      string    `json:"pmp"`
	PCP      string    `json:"pcp"`
}

func (v *CachedNetwork) ValidAt(now time.Time) bool {
	if v == nil || v.At.Location() != time.UTC || v.At.IsZero() || v.At.After(now) || now.Sub(v.At) >= NetworkLifetime {
		return false
	}
	validFamily := func(code string, n int) bool {
		return n == 0 && (code == "unknown" || code == "no-reply") || code == "reply" && n > 0 && n <= 65535
	}
	mapping := v.Mapping == "unknown" || v.Regions4 > 0 && (v.Mapping == "varies" || v.Mapping == "unchanged")
	found := func(code string) bool { return code == "unknown" || code == "detected" || code == "unseen" }
	return validFamily(v.UDP4, v.Regions4) && validFamily(v.UDP6, v.Regions6) && mapping && found(v.UPnP) && found(v.PMP) && found(v.PCP)
}

func cachedNetwork(raw json.RawMessage, now time.Time) *CachedNetwork {
	if len(raw) == 0 || len(raw) > 512 {
		return nil
	}
	var v CachedNetwork
	if json.Unmarshal(raw, &v) != nil || !v.ValidAt(now) {
		return nil
	}
	// A single pinned Go encoding. Extra fields, duplicate keys and omitted
	// zero-valued counts cannot silently create a different summary.
	wire, err := json.Marshal(v)
	if err != nil || !bytes.Equal(wire, raw) {
		return nil
	}
	return &v
}

// ReadLocalOverview uses one local request. A legacy daemon or an unusable
// report still leaves a validated connection frame, without any retry.
func ReadLocalOverview(ctx context.Context, request func(*http.Request) (*http.Response, error), node, platform string) (Frame, *CachedNetwork, error) {
	if platform != "linux" && platform != "windows" {
		return Frame{}, nil, ErrCore
	}
	data, err := readLocalCore(ctx, request, "observer/full", true)
	if err != nil {
		return Frame{}, nil, err
	}
	defer clear(data)
	var result struct {
		Frame
		Network json.RawMessage
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || ctx.Err() != nil || !result.ValidOn(node, platform) {
		return Frame{}, nil, ErrCore
	}
	return result.Frame, cachedNetwork(result.Network, time.Now()), nil
}
